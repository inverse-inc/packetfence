package configapi

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/julienschmidt/httprouter"
	"gorm.io/gorm"
)

// The filter engines (pf::ConfigStore::FilterEngine and the forms of
// pfappserver::Form::Config::FilterEngines): the condition of a rule is an
// object in the API and a string in the file (pf::condition_parser), its
// lists of actions and answers are ordered params (action.0, action.1, ...).

// orderedArray is an entry of ordered_arrays: the list of the API (items)
// and the params of the file (<item>.<index>)
type orderedArray struct {
	items, item string
}

// filterEngineLists are the _fields_expanded of pf::ConfigStore::FilterEngine
var filterEngineLists = []string{"scopes"}

var (
	expandFilterEngineLists  = expandLists(filterEngineLists...)
	flattenFilterEngineLists = flattenLists(filterEngineLists...)
)

// filterEngineStore is the store of a filter engine: cleanupAfterRead,
// cleanupBeforeCommit and _update_section of pf::ConfigStore::FilterEngine
func filterEngineStore(store *configstore.Store, arrays []orderedArray) *configstore.Store {
	store.CleanupAfterRead = func(id string, item map[string]any) {
		for _, a := range arrays {
			expandOrderedArray(item, a)
		}

		expandFilterEngineLists(id, item)
		expandCondition(item, "condition")
	}
	store.CleanupBeforeCommit = func(id string, item map[string]any) {
		for _, a := range arrays {
			flattenToOrderedArray(item, a)
		}

		flattenCondition(item, "condition")
		flattenFilterEngineLists(id, item)
	}
	store.UpdateSection = func(ss *configstore.Session, section string, values configstore.Item) error {
		// the params of the ordered arrays are replaced
		for _, p := range ss.Params(section) {
			for _, a := range arrays {
				if strings.HasPrefix(p, a.item+".") {
					if err := ss.DeleteParam(section, p); err != nil {
						return err
					}

					break
				}
			}
		}

		return ss.WriteSection(section, values)
	}

	return store
}

// expandOrderedArray is pf::util::expand_ordered_array: the <item>.<index>
// params, in the natural order of their index, are the list items
func expandOrderedArray(item map[string]any, a orderedArray) {
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(a.item) + `\.(\d+)$`)
	type entry struct {
		key   string
		index string
	}

	var keys []entry
	for k := range item {
		if m := re.FindStringSubmatch(k); m != nil {
			keys = append(keys, entry{k, m[1]})
		}
	}

	sortNatural(keys, func(e entry) string { return e.key })
	values := make([]any, 0, len(keys))
	for _, k := range keys {
		values = append(values, item[k.key])
		delete(item, k.key)
	}

	item[a.items] = values
}

// sortNatural sorts the entries by their key in the natural order of nsort
// (Sort::Naturally): the numbers in the keys compare as numbers
func sortNatural[T any](entries []T, key func(T) string) {
	for i := 1; i < len(entries); i++ {
		for j := i; j > 0 && naturalLess(key(entries[j]), key(entries[j-1])); j-- {
			entries[j], entries[j-1] = entries[j-1], entries[j]
		}
	}
}

var naturalChunkRe = regexp.MustCompile(`\d+|\D+`)

func naturalLess(a, b string) bool {
	ca, cb := naturalChunkRe.FindAllString(a, -1), naturalChunkRe.FindAllString(b, -1)
	for i := 0; i < len(ca) && i < len(cb); i++ {
		if ca[i] == cb[i] {
			continue
		}

		na, errA := strconv.ParseUint(ca[i], 10, 64)
		nb, errB := strconv.ParseUint(cb[i], 10, 64)
		if errA == nil && errB == nil {
			return na < nb
		}

		return strings.ToLower(ca[i]) < strings.ToLower(cb[i])
	}

	return len(ca) < len(cb)
}

// flattenToOrderedArray is flatten_to_ordered_array: the list items are the
// <item>.<index> params
func flattenToOrderedArray(item map[string]any, a orderedArray) {
	values, _ := item[a.items].([]any)
	if list, ok := item[a.items].([]string); ok {
		for _, v := range list {
			values = append(values, v)
		}
	}

	delete(item, a.items)
	for i, v := range values {
		item[a.item+"."+strconv.Itoa(i)] = v
	}
}

// expandCondition is expandCondition of pf::ConfigStore: the condition
// string is the condition object, with the op of its top (top_op, the and
// or or of a single condition) or a top level op
func expandCondition(item map[string]any, key string) {
	s, ok := item[key].(string)
	if !ok {
		return
	}

	ast, _ := ParseConditionString(s)
	condition, err := ASTToObject(ast)
	if err != nil {
		// Perl dies
		log.LoggerWContext(context.Background()).Error("Unable to read the condition '" + s + "': " + err.Error())
		return
	}

	topOp, _ := item["top_op"].(string)
	delete(item, "top_op")
	if topOp != "" && topOp != "0" {
		if topOp == "not_and" || topOp == "not_or" {
			if condition["op"] == "not" {
				condition["op"] = topOp
			}
		} else {
			condition = map[string]any{"op": topOp, "values": []any{condition}}
		}
	} else if condition != nil {
		condition = TopLevelCondition(condition)
	}

	item[key] = condition
}

// flattenCondition is flattenCondition of pf::ConfigStore: the condition
// object is its string, the op of a top with a single condition is kept in
// top_op (undef, deleted, without a top)
func flattenCondition(item map[string]any, key string) {
	condition, ok := item[key].(map[string]any)
	if !ok {
		return
	}

	op, _ := condition["op"].(string)
	if condTopLevelOps[op] {
		if values, _ := condition["values"].([]any); len(values) == 1 {
			item["top_op"] = op
		}
	} else {
		item["top_op"] = nil
	}

	item[key] = ObjectToStr(condition)
}

// filterEngineNodeCategories are the names of the node roles of the
// database, by name (nodecategory_view_all). Tests replace it.
var filterEngineNodeCategories = func(ctx context.Context, db **gorm.DB) []string {
	if db == nil || *db == nil {
		return nil
	}

	var names []string
	if err := (*db).WithContext(ctx).Table("node_category").Order("name").Pluck("name", &names).Error; err != nil {
		log.LoggerWContext(ctx).Error("Unable to read the node roles: " + err.Error())
		return nil
	}

	return names
}

// filterEngineRadiusAttributes are the radius_attributes of the
// radius_configuration of pf.conf. Tests replace it.
var filterEngineRadiusAttributes = func(ctx context.Context) []string {
	var cfg pfconfigdriver.PfConfRadiusConfiguration
	if err := pfconfigdriver.FetchDecodeSocket(ctx, &cfg); err != nil {
		log.LoggerWContext(ctx).Error("Unable to read the radius_configuration of pf.conf: " + err.Error())
		return nil
	}

	return cfg.RadiusAttributes
}

// filterEngineRadiusRequestForms are the forms whose conditions have the
// radius_request.<attribute> fields of the radius_attributes of pf.conf
var filterEngineRadiusRequestForms = map[string]bool{"RADIUSFilter": true, "SwitchFilter": true, "VlanFilter": true}

// filterEngineFieldOptions is options_field of a filter engine form: the
// fields of its conditions (filterEngineFieldNames), the node roles of the
// database the values of node_info.category, then the radius_request fields
// of pf.conf
func filterEngineFieldOptions(form string, db **gorm.DB) func() []Option {
	return func() []Option {
		names := filterEngineFieldNames[form]
		options := make([]Option, 0, len(names))
		for _, o := range names {
			if o.Value == "node_info.category" {
				values := []any{}
				for _, name := range filterEngineNodeCategories(context.Background(), db) {
					values = append(values, map[string]any{"text": name, "value": name})
				}

				o.Extra = map[string]any{"siblings": map[string]any{"value": map[string]any{"allowed_values": values}}}
			}

			options = append(options, o)
		}

		if filterEngineRadiusRequestForms[form] {
			for _, a := range filterEngineRadiusAttributes(context.Background()) {
				options = append(options, Option{Value: "radius_request." + a, Label: "radius_request." + a})
			}
		}

		return options
	}
}

// filterEngineScopes are the options of the scopes of a filter engine
// (scopes of its form)
func filterEngineScopes(scopes ...string) func() []Option {
	options := make([]Option, 0, len(scopes))
	for _, s := range scopes {
		options = append(options, Option{Value: s, Label: s})
	}

	return StaticOptions(options...)
}

// filterEngines are the filter engines of
// pf::UnifiedApi::Controller::Config::FilterEngines::engines
var filterEngines = []map[string]any{
	{"collection": "vlan_filters", "resource": "vlan_filter", "name": "VLAN Filters"},
	{"collection": "dhcp_filters", "resource": "dhcp_filter", "name": "DHCP Filters"},
	{"collection": "dns_filters", "resource": "dns_filter", "name": "DNS Filters"},
	{"collection": "radius_filters", "resource": "radius_filter", "name": "RADIUS Filters"},
	{"collection": "switch_filters", "resource": "switch_filter", "name": "Switch Filters"},
	{"collection": "provisioning_filters", "resource": "provisioning_filter", "name": "Provisioning Filters"},
}

// AddFilterEnginesToRouter adds GET /api/v1/config/filter_engines, the list
// of the filter engines (pf::UnifiedApi::Controller::Config::FilterEngines)
func AddFilterEnginesToRouter(router *httprouter.Router) {
	router.GET("/api/v1/config/filter_engines", func(w http.ResponseWriter, r *http.Request, _ httprouter.Params) {
		render(w, http.StatusOK, map[string]any{"items": filterEngines})
	})
}
