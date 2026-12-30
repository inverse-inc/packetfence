// Package configapi serves the unified API config endpoints of the config
// files in Go, a port of pf::UnifiedApi::Controller::Config on top of
// configstore. The responses are the ones of the Perl controller.
package configapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/admin_api_audit_log"
	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/julienschmidt/httprouter"
	"gorm.io/gorm"
)

const (
	errorBadRequest = "Bad Request. One of the submitted parameters has an invalid format"
	errorDuplicate  = "An attempt to add a duplicate entry was stopped. Entry already exists and should be modified instead of created"
	maskedValue     = "************************"
)

// AuditFunc records an audit log entry of a write request
type AuditFunc func(ctx context.Context, l *admin_api_audit_log.AdminApiAuditLog)

// Resource is a config collection and its items, the routes of
// setup_api_v1_std_config_routes
type Resource struct {
	// Name is the controller name in the audit actions: api.v1.Config.<Name>.<action>
	Name string
	// Collection is the collection path, /api/v1/config/<things>
	Collection string
	// Item is the item path without the id, /api/v1/config/<thing>
	Item  string
	Store *configstore.Store
	// Schema validates and formats the items
	Schema *Schema
	// Types replaces Schema when each type of item has its schema
	Types *TypedSchemas
	// Audit records the successful writes, nothing when nil
	Audit AuditFunc
	// Hooks change the standard actions, BaseHooks when nil
	Hooks Hooks
	// Tasks records the status of the async bulk imports, the pfqueue redis
	// when nil
	Tasks TaskStatus
}

// GormAuditor records the audit entries in the admin_api_audit_log table,
// db is the handle the API plugin (re)connects in the background
func GormAuditor(db **gorm.DB) AuditFunc {
	return func(ctx context.Context, l *admin_api_audit_log.AdminApiAuditLog) {
		if db == nil || *db == nil {
			log.LoggerWContext(ctx).Warn("No database to record the admin API audit log of " + l.Action)
			return
		}

		tx := *db
		if l.ObjectId == "" {
			// NULL as in Perl for the collection actions, not ''
			tx = tx.Omit("ObjectId")
		}

		if err := admin_api_audit_log.Add(tx, l); err != nil {
			log.LoggerWContext(ctx).Error("Unable to record the admin API audit log: " + err.Error())
		}
	}
}

// AddToRouter adds the routes, the requests on the other paths of the
// collection are left to the Perl API
func (res *Resource) AddToRouter(router *httprouter.Router) {
	c := res.Collection
	item := res.Item + "/:id"
	router.GET(c, res.list)
	router.POST(c, res.create)
	router.OPTIONS(c, res.options)
	router.POST(c+"/search", res.search)
	router.PATCH(c+"/sort_items", res.sortItems)
	router.PATCH(c+"/bulk_update", res.bulkUpdate)
	router.POST(c+"/bulk_delete", res.bulkDelete)
	router.POST(c+"/bulk_import", res.bulkImport)
	router.GET(item, withItemID(res.get))
	router.PATCH(item, withItemID(res.update))
	router.PUT(item, withItemID(res.replace))
	router.DELETE(item, withItemID(res.remove))
	router.OPTIONS(item, withItemID(res.resourceOptions))
}

// withItemID gives the id of the route to the handler context (ItemID)
func withItemID(h httprouter.Handle) httprouter.Handle {
	return func(w http.ResponseWriter, r *http.Request, ps httprouter.Params) {
		h(w, r.WithContext(context.WithValue(r.Context(), itemIDKey{}, ps.ByName("id"))), ps)
	}
}

// Responses

// render writes a JSON response, with the status in the body as
// pf::UnifiedApi::before_render_cb does
func render(w http.ResponseWriter, status int, body map[string]any) {
	if _, ok := body["status"]; !ok {
		body["status"] = status
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func renderError(w http.ResponseWriter, status int, message string, errs any) {
	if errs == nil {
		errs = []any{}
	}

	render(w, status, map[string]any{"message": message, "errors": errs})
}

func renderValidationErrors(w http.ResponseWriter, errs []FieldError) {
	render(w, http.StatusUnprocessableEntity, map[string]any{"message": "Unable to validate", "errors": errs})
}

// open opens the store, rendering the error. Writes wait for the lock as
// pf::UnifiedApi::Controller::RestRoute::lock_config_store, a timeout is a
// 503 as in pf::UnifiedApi::around_action_cb.
func (res *Resource) open(w http.ResponseWriter, r *http.Request, write bool) *configstore.Session {
	ss, err := res.Store.Open(r.Context(), write)
	if err != nil {
		res.renderOpenError(w, r, err)
		return nil
	}

	return ss
}

// openItem opens the store and checks the item exists, the "resource" under
// route of the Perl API
func (res *Resource) openItem(w http.ResponseWriter, r *http.Request, write bool, id string) *configstore.Session {
	ss := res.open(w, r, write)
	if ss == nil {
		return nil
	}

	if !ss.Exists(id) {
		ss.Close()
		renderError(w, http.StatusNotFound, fmt.Sprintf("Item (%s) not found", id), nil)
		return nil
	}

	return ss
}

// commit commits, rendering the error
func (res *Resource) commit(w http.ResponseWriter, r *http.Request, ss *configstore.Session) bool {
	if err := ss.Commit(r.Context()); err != nil {
		renderError(w, http.StatusInternalServerError, err.Error(), nil)
		return false
	}

	return true
}

// Request bodies

func readBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}

	return io.ReadAll(r.Body)
}

func decodeJSON(body []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}

	if d.More() {
		return nil, errors.New("garbage after JSON object")
	}

	return v, nil
}

// getJSON is get_json: the body must be a JSON object
func getJSON(w http.ResponseWriter, body []byte) (map[string]any, bool) {
	v, err := decodeJSON(body)
	if err == nil {
		if m, ok := v.(map[string]any); ok {
			return m, true
		}

		err = errors.New("a JSON object is expected")
	}

	renderError(w, http.StatusBadRequest, "Bad Request : "+err.Error(), nil)
	return nil, false
}

// Audit

func (res *Resource) action(name string) string {
	return "api.v1.Config." + res.Name + "." + name
}

// maskRequest is make_audit_record_request: the fields to mask are masked in
// the request and its items
func maskRequest(body []byte, fields []string) string {
	v, err := decodeJSON(body)
	if err != nil {
		return ""
	}

	mask := func(v any) {
		if m, ok := v.(map[string]any); ok {
			for _, f := range fields {
				if _, ok := m[f]; ok {
					m[f] = maskedValue
				}
			}
		}
	}

	if m, ok := v.(map[string]any); ok {
		if items, ok := m["items"].([]any); ok {
			for _, i := range items {
				mask(i)
			}
		}
	}

	mask(v)
	out, _ := json.Marshal(v)
	return string(out)
}

// audit records a successful write, pf::UnifiedApi::Controller::audit_request
func (res *Resource) audit(r *http.Request, status int, action, objectID string, body []byte) {
	if res.Audit == nil || status < 200 || status > 299 {
		return
	}

	res.Audit(r.Context(), &admin_api_audit_log.AdminApiAuditLog{
		UserName: r.Header.Get("X-PacketFence-Username"),
		Method:   r.Method,
		Request:  maskRequest(body, res.hooks().FieldsToMask()),
		Status:   int16(status),
		Action:   res.action(action),
		Url:      r.URL.Path,
		ObjectId: objectID,
	})
}

// Items

// cleanupItem is cleanup_item: the formatted item with not_deletable,
// not_sortable and the id, nil when the item has no schema
func (res *Resource) cleanupItem(ctx context.Context, ss *configstore.Session, item configstore.Item) map[string]any {
	if item == nil {
		return nil
	}

	schema, msg := res.schemaFor(ctx, ss, item)
	if msg != "" {
		return nil
	}

	id, _ := item["id"].(string)
	out := schema.Format(item)
	out["not_deletable"] = ss.InImport(id)
	out["not_sortable"] = ss.IsDefault(id) || ss.InImport(id)
	out["id"] = id
	return out
}

// placeholders are the default values, without the null ones
// (standardPlaceholder)
func (res *Resource) placeholders(ctx context.Context, ss *configstore.Session) map[string]any {
	defaults := ss.ReadDefaults()
	if defaults == nil {
		return nil
	}

	defaults["id"] = res.Store.DefaultSection
	return cleanupPlaceholder(res.cleanupItem(ctx, ss, defaults))
}

// inheritedPlaceholders are the values an item inherits, without the null
// ones (resourceInheritedValues)
func (res *Resource) inheritedPlaceholders(ctx context.Context, ss *configstore.Session, id string) map[string]any {
	inherited := ss.ReadInherited(id)
	if inherited == nil {
		return nil
	}

	inherited["id"] = id
	return cleanupPlaceholder(res.cleanupItem(ctx, ss, inherited))
}

// cleanupPlaceholder is _cleanup_placeholder: the null values and the empty
// lists are removed
func cleanupPlaceholder(p map[string]any) map[string]any {
	for k, v := range p {
		switch l := v.(type) {
		case nil:
			delete(p, k)
		case []string:
			if len(l) == 0 {
				delete(p, k)
			}
		case []any:
			if len(l) == 0 {
				delete(p, k)
			}
		}
	}

	return p
}

// Search

// toInt is the Perl "+ 0" of a parameter
func toInt(v any) int {
	switch v := v.(type) {
	case json.Number:
		return int(perlNumber(v.String()))
	case string:
		return int(perlNumber(v))
	case float64:
		return int(v)
	case bool:
		if v {
			return 1
		}
	}

	return 0
}

func toStrings(v any) []string {
	switch v := v.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, s := range v {
			str, _ := toInput(s)
			out = append(out, str)
		}

		return out
	case nil:
		return nil
	default:
		s, _ := toInput(v)
		return []string{s}
	}
}

// expandCSV is pf::util::expand_csv
func expandCSV(values []string) []string {
	var out []string
	for _, v := range values {
		for _, s := range strings.Split(v, ",") {
			out = append(out, strings.TrimSpace(s))
		}
	}

	return out
}

var enabledValues = map[string]bool{"y": true, "yes": true, "true": true, "enable": true, "enabled": true, "1": true}

// isEnabled is pf::util::isenabled
func isEnabled(s string) bool {
	return enabledValues[strings.ToLower(strings.TrimSpace(s))]
}

func (res *Resource) handleSearch(ctx context.Context, w http.ResponseWriter, ss *configstore.Session, info configstore.SearchInfo, fields []string, raw bool) {
	result, err := ss.Search(info)
	if err != nil {
		renderError(w, http.StatusUnprocessableEntity, err.Error(), nil)
		return
	}

	hooks := res.hooks()
	items := make([]map[string]any, 0, len(result.Items))
	var formatted []map[string]any
	if raw {
		formatted = result.Items
	} else {
		for _, item := range hooks.ExtraItems() {
			formatted = append(formatted, item)
		}

		for _, i := range result.Items {
			// nil when the item has no schema, as in Perl
			item := res.cleanupItem(ctx, ss, i)
			if item != nil {
				hooks.CleanupItemForList(item)
			}

			if hooks.ItemShown(item) {
				formatted = append(formatted, item)
			}
		}
	}

	for _, item := range formatted {
		if len(fields) > 0 {
			projected := make(map[string]any, len(fields))
			for _, f := range fields {
				projected[f] = item[f]
			}

			item = projected
		}

		items = append(items, item)
	}

	body := map[string]any{
		"items":       items,
		"prevCursor":  result.PrevCursor,
		"total_count": result.TotalCount,
	}

	if result.NextCursor != nil {
		body["nextCursor"] = *result.NextCursor
	}

	render(w, http.StatusOK, body)
}

// list is GET on the collection, build_list_search_info
func (res *Resource) list(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
	q := r.URL.Query()
	info := configstore.SearchInfo{Limit: 25}
	if _, ok := q["limit"]; ok {
		info.Limit = toInt(q.Get("limit"))
	}

	if _, ok := q["cursor"]; ok {
		info.Cursor = toInt(q.Get("cursor"))
	}

	info.Sort = configstore.NormalizeSort(expandCSV(q["sort"]))
	fields := expandCSV(q["fields"])
	ss := res.open(w, r, false)
	if ss == nil {
		return
	}
	defer ss.Close()

	res.handleSearch(r.Context(), w, ss, info, fields, isEnabled(q.Get("raw")))
}

// search is POST on collection/search, build_search_info
func (res *Resource) search(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
	body, _ := readBody(r)
	v, err := decodeJSON(body)
	data, ok := v.(map[string]any)
	if err != nil || !ok {
		render(w, http.StatusBadRequest, map[string]any{"message": errorBadRequest})
		return
	}

	info := configstore.SearchInfo{
		Query:  data["query"],
		Sort:   configstore.NormalizeSort(toStrings(data["sort"])),
		Cursor: toInt(data["cursor"]),
		Limit:  toInt(data["limit"]),
	}

	raw := false
	if s, kind := toInput(data["raw"]); kind == inputScalar {
		raw = s != "0" && s != ""
	}

	ss := res.open(w, r, false)
	if ss == nil {
		return
	}
	defer ss.Close()

	res.handleSearch(r.Context(), w, ss, info, toStrings(data["fields"]), raw)
}

// get is GET on an item
func (res *Resource) get(w http.ResponseWriter, r *http.Request, ps httprouter.Params) {
	id := ps.ByName("id")
	ss := res.openItem(w, r, false, id)
	if ss == nil {
		return
	}
	defer ss.Close()

	item := res.cleanupItem(r.Context(), ss, ss.Read(id, "id"))
	if item == nil {
		renderError(w, http.StatusInternalServerError, "Unknown error getting item", nil)
		return
	}

	render(w, http.StatusOK, map[string]any{"item": res.hooks().CleanupItemForGet(item)})
}

// create is POST on the collection
func (res *Resource) create(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
	body, _ := readBody(r)
	item, ok := getJSON(w, body)
	if !ok {
		return
	}

	res.hooks().GetJSON(r.Context(), item)
	if s, kind := toInput(item["id"]); kind == inputMultiple || s == "" {
		renderValidationErrors(w, []FieldError{{Field: "id", Message: "id field is required"}})
		return
	}

	ss := res.open(w, r, true)
	if ss == nil {
		return
	}
	defer ss.Close()

	hooks := res.hooks()
	reqID, _ := toInput(item["id"])
	old := ss.Read(reqID, "id")
	value, errs, msg, schema := res.validateWithSchema(r.Context(), ss, hooks.CleanupItemForCreate(item))
	if errs != nil || msg != "" {
		renderInvalid(w, errs, msg)
		return
	}

	// additional_create_out, before the store cleans the value up
	response := schema.pathValues(value)

	// the cleaned id, the MAC address format of the schema, or the id of the
	// request when the form has no id field
	id, hasID := value["id"].(string)
	if !hasID {
		id = reqID
	}
	delete(value, "id")
	if ss.Exists(id) {
		renderError(w, http.StatusConflict, errorDuplicate, nil)
		return
	}

	if err := ss.Create(id, value); err != nil {
		renderError(w, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	if !res.commit(w, r, ss) {
		return
	}

	hooks.PostCreate(r.Context(), id, old)
	w.Header().Set("Location", res.Collection+"/"+id)
	response["id"], response["message"] = id, fmt.Sprintf("'%s' created", id)
	render(w, http.StatusCreated, response)
	res.audit(r, http.StatusCreated, "create", id, body)
}

// update is PATCH on an item: the request is merged in the stored item
func (res *Resource) update(w http.ResponseWriter, r *http.Request, ps httprouter.Params) {
	id := ps.ByName("id")
	ss := res.openItem(w, r, true, id)
	if ss == nil {
		return
	}
	defer ss.Close()

	body, _ := readBody(r)
	patch, ok := getJSON(w, body)
	if !ok {
		return
	}

	res.hooks().GetJSON(r.Context(), patch)

	// nil when the stored item has no schema (Perl dies)
	old := res.cleanupItem(r.Context(), ss, ss.Read(id, "id"))
	merged := make(configstore.Item, len(old)+len(patch))
	for k, v := range old {
		merged[k] = v
	}

	for k, v := range patch {
		merged[k] = v
	}

	merged["id"] = id
	delete(merged, "not_deletable")
	value, errs, msg, schema := res.validateWithSchema(r.Context(), ss, merged)
	if errs != nil || msg != "" {
		renderInvalid(w, errs, msg)
		return
	}

	// update_response, before the store cleans the value up
	response := schema.pathValues(value)
	hooks := res.hooks()
	hooks.CleanupItemForUpdate(old, value, patch)
	delete(value, "id")
	if err := ss.Update(id, value); err != nil {
		renderError(w, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	if !res.commit(w, r, ss) {
		return
	}

	hooks.PostUpdate(r.Context(), id, old)
	response["message"], response["id"] = "Settings updated", id
	render(w, http.StatusOK, response)
	res.audit(r, http.StatusOK, "resource.update", id, body)
}

// replace is PUT on an item
func (res *Resource) replace(w http.ResponseWriter, r *http.Request, ps httprouter.Params) {
	id := ps.ByName("id")
	ss := res.openItem(w, r, true, id)
	if ss == nil {
		return
	}
	defer ss.Close()

	body, _ := readBody(r)
	item, ok := getJSON(w, body)
	if !ok {
		return
	}

	hooks := res.hooks()
	hooks.GetJSON(r.Context(), item)
	item["id"] = id
	value, errs, msg := res.validate(r.Context(), ss, hooks.CleanupItemForReplace(item))
	if errs != nil || msg != "" {
		renderInvalid(w, errs, msg)
		return
	}

	delete(value, "id")
	if err := ss.Update(id, value); err != nil {
		renderError(w, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	if !res.commit(w, r, ss) {
		return
	}

	hooks.PostUpdate(r.Context(), id, nil)
	render(w, http.StatusOK, map[string]any{"message": "Settings replaced"})
	res.audit(r, http.StatusOK, "resource.replace", id, body)
}

// remove is DELETE on an item
func (res *Resource) remove(w http.ResponseWriter, r *http.Request, ps httprouter.Params) {
	id := ps.ByName("id")
	ss := res.openItem(w, r, true, id)
	if ss == nil {
		return
	}
	defer ss.Close()

	hooks := res.hooks()
	if status, message := hooks.CanDelete(r.Context(), ss, id); status >= 400 { // is_error
		renderError(w, status, message, nil)
		return
	}

	body, _ := readBody(r)
	old := ss.Read(id, "id")
	hooks.PreRemove(r.Context(), id, old)
	if err := ss.Remove(id); err != nil {
		renderError(w, http.StatusUnprocessableEntity, fmt.Sprintf("Unable to delete %s - %s", id, err), nil)
		return
	}

	if !res.commit(w, r, ss) {
		return
	}

	hooks.PostRemove(r.Context(), id, old)
	render(w, http.StatusOK, map[string]any{"message": fmt.Sprintf("Deleted %s successfully", id)})
	res.audit(r, http.StatusOK, "resource.remove", id, body)
}

// sortItems is PATCH on collection/sort_items
func (res *Resource) sortItems(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
	body, _ := readBody(r)
	data, ok := getJSON(w, body)
	if !ok {
		return
	}

	ss := res.open(w, r, true)
	if ss == nil {
		return
	}
	defer ss.Close()

	if err := ss.Sort(toStrings(data["items"])); err != nil {
		renderError(w, http.StatusUnprocessableEntity, "Items cannot be resorted in the configuration", nil)
		return
	}

	if !res.commit(w, r, ss) {
		return
	}

	render(w, http.StatusOK, map[string]any{})
	res.audit(r, http.StatusOK, "sort_items", "", body)
}

// bulkCallback acts on an existing item, it returns the status of the item
// and whether the file is unchanged
type bulkCallback func(ss *configstore.Session, id string, item map[string]any, result map[string]any) (int, bool)

// bulkAction is bulk_action: the commit is done only when an item changed,
// its error is not returned
func (res *Resource) bulkAction(w http.ResponseWriter, r *http.Request, items []any, action string, body []byte, cb bulkCallback) {
	ss := res.open(w, r, true)
	if ss == nil {
		return
	}
	defer ss.Close()

	results := make([]map[string]any, 0, len(items))
	success, unchanged := 0, 0
	for i, raw := range items {
		item, _ := raw.(map[string]any)
		if item == nil {
			item = map[string]any{}
		}

		idVal := item["id"]
		delete(item, "id")
		result := map[string]any{"index": i, "id": idVal, "status": 200}
		results = append(results, result)
		id, kind := toInput(idVal)
		if idVal == nil {
			result["status"] = 422
			result["message"] = "no id given"
			continue
		}

		if kind != inputScalar || !ss.Exists(id) {
			result["status"] = 422
			result["message"] = fmt.Sprintf("'%s' is not found", id)
			continue
		}

		status, same := cb(ss, id, item, result)
		if status >= 200 && status <= 299 {
			success++
			if same {
				unchanged++
			}
		}

		result["status"] = status
	}

	if success > unchanged {
		if err := ss.Commit(r.Context()); err != nil {
			log.LoggerWContext(r.Context()).Error("Unable to commit the bulk " + action + ": " + err.Error())
		}
	}

	render(w, http.StatusOK, map[string]any{"items": results})
	res.audit(r, http.StatusOK, action, "", body)
}

// bulkUpdate is PATCH on collection/bulk_update: each item is merged in the
// stored raw item
func (res *Resource) bulkUpdate(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
	body, _ := readBody(r)
	data, ok := getJSON(w, body)
	if !ok {
		return
	}

	items, _ := data["items"].([]any)
	res.bulkAction(w, r, items, "bulk_update", body, func(ss *configstore.Session, id string, item map[string]any, result map[string]any) (int, bool) {
		old := ss.Read(id, "id")
		merged := configstore.Item{}
		for k, v := range old {
			merged[k] = v
		}

		for k, v := range item {
			merged[k] = v
		}

		merged["id"] = id
		value, errs, msg := res.validate(r.Context(), ss, merged)
		if msg != "" {
			result["message"] = msg
			return http.StatusUnprocessableEntity, false
		}

		if errs != nil {
			result["message"] = "Unable to validate"
			result["errors"] = errs
			return http.StatusUnprocessableEntity, false
		}

		res.hooks().CleanupItemForBulkUpdate(old, value, merged)
		delete(value, "id")
		before := ss.ReadRaw(id, "")
		if err := ss.Update(id, value); err != nil {
			result["message"] = "unable to update"
			return http.StatusUnprocessableEntity, false
		}

		return http.StatusOK, reflect.DeepEqual(before, ss.ReadRaw(id, ""))
	})
}

// bulkDelete is POST on collection/bulk_delete
func (res *Resource) bulkDelete(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
	body, _ := readBody(r)
	data, ok := getJSON(w, body)
	if !ok {
		return
	}

	ids, _ := data["items"].([]any)
	items := make([]any, 0, len(ids))
	for _, id := range ids {
		items = append(items, map[string]any{"id": id})
	}

	res.bulkAction(w, r, items, "bulk_delete", body, func(ss *configstore.Session, id string, item map[string]any, result map[string]any) (int, bool) {
		if err := ss.Remove(id); err != nil {
			result["message"] = "unable to delete"
			return http.StatusUnprocessableEntity, false
		}

		return http.StatusOK, false
	})
}

// options is OPTIONS on the collection
func (res *Resource) options(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
	ss := res.open(w, r, false)
	if ss == nil {
		return
	}
	defer ss.Close()

	ctx := r.Context()
	if res.Types != nil {
		// options of Subtype: the meta of the type in the query
		item := configstore.Item{}
		if q := r.URL.Query(); q.Has(res.Types.Field) {
			item[res.Types.Field] = q.Get(res.Types.Field)
		}

		schema, msg := res.schemaFor(ctx, ss, item)
		if msg != "" {
			render(w, http.StatusOK, res.Types.optionsWithNoType())
			return
		}

		render(w, http.StatusOK, map[string]any{"meta": schema.Meta(res.placeholders(ctx, ss), false)})
		return
	}

	schema, msg := res.schemaFor(ctx, ss, nil)
	if msg != "" {
		renderError(w, http.StatusUnprocessableEntity, msg, nil)
		return
	}

	render(w, http.StatusOK, map[string]any{"meta": schema.Meta(res.placeholders(ctx, ss), false)})
}

// resourceOptions is OPTIONS on an item, without the id
func (res *Resource) resourceOptions(w http.ResponseWriter, r *http.Request, ps httprouter.Params) {
	id := ps.ByName("id")
	ss := res.openItem(w, r, false, id)
	if ss == nil {
		return
	}
	defer ss.Close()

	// the schema of the formatted item, nil when it has none: as in Perl,
	// its type is then not known
	ctx := r.Context()
	schema, msg := res.schemaFor(ctx, ss, res.cleanupItem(ctx, ss, ss.Read(id, "id")))
	if msg != "" {
		renderError(w, http.StatusUnprocessableEntity, msg, nil)
		return
	}

	render(w, http.StatusOK, map[string]any{"meta": schema.Meta(res.inheritedPlaceholders(ctx, ss, id), true)})
}
