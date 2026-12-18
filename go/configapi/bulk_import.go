package configapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/julienschmidt/httprouter"
)

// perlTrue is the Perl truth of a JSON value
func perlTrue(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case string:
		return v != "" && v != "0"
	case bool:
		return v
	}

	s, kind := toInput(v)
	if kind == inputMultiple {
		return true
	}

	return perlNumber(s) != 0
}

// bulkImport is POST on collection/bulk_import. With async, the import runs
// in the background and its result is in the status of the returned task.
func (res *Resource) bulkImport(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
	body, _ := readBody(r)
	v, err := decodeJSON(body)
	data, ok := v.(map[string]any)
	if err != nil || !ok {
		render(w, http.StatusBadRequest, map[string]any{"message": errorBadRequest})
		return
	}

	if !perlTrue(data["async"]) {
		results, err := res.doBulkImport(r.Context(), data)
		if err != nil {
			res.renderOpenError(w, r, err)
			return
		}

		render(w, http.StatusOK, map[string]any{"items": results})
		res.audit(r, http.StatusOK, "bulk_import", "", body)
		return
	}

	tasks := res.Tasks
	if tasks == nil {
		tasks = defaultTaskStatus
	}

	taskID := newTaskID()
	// the request context ends with the response
	ctx := context.WithoutCancel(r.Context())
	go func() {
		logger := log.LoggerWContext(ctx)
		// A panic here would take down the whole api-frontend: fail the
		// task instead
		defer func() {
			if r := recover(); r != nil {
				logger.Error(fmt.Sprintf("Bulk import %s panicked: %v\n%s", taskID, r, debug.Stack()))
				failPanickedTask(ctx, tasks, taskID)
			}
		}()

		if err := tasks.Start(ctx, taskID); err != nil {
			logger.Error("Unable to start the task " + taskID + ": " + err.Error())
		}

		results, err := res.doBulkImport(ctx, data)
		if err != nil {
			logger.Error("Bulk import " + taskID + ": " + err.Error())
			err = tasks.Failed(ctx, taskID, map[string]any{"message": res.openErrorMessage(err)})
		} else {
			err = tasks.Completed(ctx, taskID, map[string]any{"items": results})
		}

		if err != nil {
			logger.Error("Unable to update the task " + taskID + ": " + err.Error())
		}
	}()

	render(w, http.StatusAccepted, map[string]any{"task_id": taskID})
	res.audit(r, http.StatusAccepted, "bulk_import", "", body)
}

// doBulkImport is do_bulk_import. The commit is done when an item was
// processed, its error is not returned. The error is the one of the store
// open.
func (res *Resource) doBulkImport(ctx context.Context, data map[string]any) ([]map[string]any, error) {
	items, _ := data["items"].([]any)
	if len(items) == 0 {
		return []map[string]any{}, nil
	}

	ss, err := res.Store.Open(ctx, true)
	if err != nil {
		return nil, err
	}
	defer ss.Close()

	stopOnError := perlTrue(data["stopOnFirstError"])
	results := make([]map[string]any, len(items))
	changed := false
	i := 0
	for ; i < len(items); i++ {
		result := res.importItem(ctx, ss, data, importItemOf(items[i]))
		results[i] = result
		if stopOnError && result["status"] == http.StatusUnprocessableEntity {
			i++
			break
		}

		changed = true
	}

	for ; i < len(items); i++ {
		item := importItemOf(items[i])
		result := map[string]any{"item": item, "status": http.StatusFailedDependency, "message": "Skipped"}
		if errs := res.importErrors(ctx, ss, item, nil); errs != nil {
			for k, v := range errs {
				result[k] = v
			}
		}

		results[i] = result
	}

	if changed {
		if err := ss.Commit(ctx); err != nil {
			log.LoggerWContext(ctx).Error("Unable to commit the bulk import: " + err.Error())
		}
	}

	return results, nil
}

func importItemOf(v any) map[string]any {
	if item, ok := v.(map[string]any); ok {
		return item
	}

	return map[string]any{}
}

// importErrors is import_item_check_for_errors: the item merged in the stored
// one is validated
func (res *Resource) importErrors(ctx context.Context, ss *configstore.Session, item, old map[string]any) map[string]any {
	_, errs := res.importValidate(ctx, ss, item, old)
	return errs
}

// importValidate validates the item merged in the stored one: the values, or
// the result of the errors
func (res *Resource) importValidate(ctx context.Context, ss *configstore.Session, item, old map[string]any) (configstore.Item, map[string]any) {
	merged := configstore.Item{}
	for k, v := range old {
		merged[k] = v
	}

	for k, v := range item {
		merged[k] = v
	}

	value, errs, msg := res.validate(ctx, ss, merged)
	if msg != "" {
		return nil, map[string]any{"message": msg}
	}

	if errs != nil {
		return nil, map[string]any{"message": "Unable to validate", "errors": errs}
	}

	return value, nil
}

// importItem is import_item. The id is used as sent, as in Perl. The values
// written are the validated ones of the keys of the item: Perl writes the
// item as sent, a Duration object as HASH(0x...).
func (res *Resource) importItem(ctx context.Context, ss *configstore.Session, request, item map[string]any) map[string]any {
	idVal, ok := item["id"]
	if !ok || idVal == nil {
		return map[string]any{"field": "id", "message": "Field id missing", "status": http.StatusUnprocessableEntity}
	}

	id, kind := toInput(idVal)
	if kind == inputMultiple {
		id = fmt.Sprint(idVal)
	}

	old := ss.Read(id, "id")
	validated, errs := res.importValidate(ctx, ss, item, old)
	if errs != nil {
		errs["item"] = item
		errs["status"] = http.StatusUnprocessableEntity
		return errs
	}

	exists := old != nil
	if exists && perlTrue(request["ignoreUpdateIfExists"]) {
		return map[string]any{"item": item, "status": http.StatusConflict, "message": "Skip already exists", "isNew": false}
	}

	if !exists && perlTrue(request["ignoreInsertIfNotExists"]) {
		return map[string]any{"item": item, "status": http.StatusNotFound, "message": "Skip does not exists", "isNew": true}
	}

	value := configstore.Item{}
	for k := range item {
		if v, ok := validated[k]; ok && k != "id" {
			value[k] = v
		}
	}

	var err error
	if exists {
		err = ss.Update(id, value)
	} else {
		err = ss.Create(id, value)
	}

	if err != nil {
		return map[string]any{"item": item, "status": http.StatusUnprocessableEntity, "message": err.Error()}
	}

	return map[string]any{"item": item, "status": http.StatusOK, "isNew": !exists}
}

// renderOpenError renders an error of Store.Open
func (res *Resource) renderOpenError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, configstore.ErrLockTimeout) {
		w.Header().Set("Retry-After", "5")
		render(w, http.StatusServiceUnavailable, map[string]any{"message": res.openErrorMessage(err)})
		return
	}

	log.LoggerWContext(r.Context()).Error(err.Error())
	renderError(w, http.StatusInternalServerError, err.Error(), nil)
}

// failPanickedTask marks a task failed after a panic, recovering a panic
// of the task status itself
func failPanickedTask(ctx context.Context, tasks TaskStatus, taskID string) {
	logger := log.LoggerWContext(ctx)
	defer func() {
		if r := recover(); r != nil {
			logger.Error(fmt.Sprintf("Unable to update the task %s: %v", taskID, r))
		}
	}()

	if err := tasks.Failed(ctx, taskID, map[string]any{"message": "Unable to import the items"}); err != nil {
		logger.Error("Unable to update the task " + taskID + ": " + err.Error())
	}
}

func (res *Resource) openErrorMessage(err error) string {
	if errors.Is(err, configstore.ErrLockTimeout) {
		return fmt.Sprintf("The configuration file %s is being modified by another request, please try again", res.Store.File)
	}

	return err.Error()
}
