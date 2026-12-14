package configapi

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/inverse-inc/packetfence/go/configstore"
)

// testHooks records the calls of the hooks, the funcs change their results
type testHooks struct {
	BaseHooks
	calls []string

	canDelete     func(id string) (int, string)
	itemShown     func(item configstore.Item) bool
	fieldsToMask  []string
	forGet        func(item configstore.Item) configstore.Item
	forCreate     func(item configstore.Item) configstore.Item
	forValidate   func(item configstore.Item) configstore.Item
	forReplace    func(item configstore.Item) configstore.Item
	forUpdate     func(old, value, patch configstore.Item)
	forBulkUpdate func(old, value, item configstore.Item)
	lastOld       configstore.Item
}

func (h *testHooks) record(format string, args ...any) {
	h.calls = append(h.calls, fmt.Sprintf(format, args...))
}

func (h *testHooks) CanDelete(ctx context.Context, ss *configstore.Session, id string) (int, string) {
	h.record("CanDelete %s", id)
	if h.canDelete != nil {
		return h.canDelete(id)
	}

	return h.BaseHooks.CanDelete(ctx, ss, id)
}

func (h *testHooks) ItemShown(item configstore.Item) bool {
	if h.itemShown != nil {
		return h.itemShown(item)
	}

	return true
}

func (h *testHooks) FieldsToMask() []string {
	if h.fieldsToMask != nil {
		return h.fieldsToMask
	}

	return h.BaseHooks.FieldsToMask()
}

func (h *testHooks) CleanupItemForGet(item configstore.Item) configstore.Item {
	if h.forGet != nil {
		return h.forGet(item)
	}

	return item
}

func (h *testHooks) CleanupItemForCreate(item configstore.Item) configstore.Item {
	if h.forCreate != nil {
		return h.forCreate(item)
	}

	return item
}

func (h *testHooks) CleanupItemForValidate(item configstore.Item) configstore.Item {
	if h.forValidate != nil {
		return h.forValidate(item)
	}

	return item
}

func (h *testHooks) CleanupItemForReplace(item configstore.Item) configstore.Item {
	if h.forReplace != nil {
		return h.forReplace(item)
	}

	return item
}

func (h *testHooks) CleanupItemForUpdate(old, value, patch configstore.Item) {
	if h.forUpdate != nil {
		h.forUpdate(old, value, patch)
	}
}

func (h *testHooks) CleanupItemForBulkUpdate(old, value, item configstore.Item) {
	if h.forBulkUpdate != nil {
		h.forBulkUpdate(old, value, item)
	}
}

func (h *testHooks) PreRemove(ctx context.Context, id string, old configstore.Item) {
	h.record("PreRemove %s pvid=%v", id, old["pvid"])
}

func (h *testHooks) PostCreate(ctx context.Context, id string, old configstore.Item) {
	h.record("PostCreate %s old=%v", id, old != nil)
}

func (h *testHooks) PostUpdate(ctx context.Context, id string, old configstore.Item) {
	h.lastOld = old
	h.record("PostUpdate %s old=%v", id, old != nil)
}

func (h *testHooks) PostRemove(ctx context.Context, id string, old configstore.Item) {
	h.record("PostRemove %s pvid=%v", id, old["pvid"])
}

func newHooksEnv(t *testing.T) (*testEnv, *testHooks) {
	env := newTestEnv(t, fdConf)
	h := &testHooks{}
	env.res.Hooks = h
	return env, h
}

func TestBaseHooksIsAHooks(t *testing.T) {
	var _ Hooks = BaseHooks{}
	if got := (BaseHooks{}).FieldsToMask(); !reflect.DeepEqual(got, []string{"password"}) {
		t.Errorf("default FieldsToMask %v", got)
	}
}

func TestHooksPostActions(t *testing.T) {
	env, h := newHooksEnv(t)
	env.do("POST", fdCollection, `{"id":"00:00:00:00:00:01","pvid":1}`)
	env.do("POST", fdCollection, `{"id":"00:00:00:00:00:02"}`) // invalid: no hook
	env.do("PATCH", fdResource+"11:22:33:44:55:66", `{"pvid":5}`)
	if h.lastOld["pvid"] != int64(1) || h.lastOld["not_sortable"] != false {
		t.Errorf("PostUpdate old item is the formatted stored item: %v", h.lastOld)
	}

	env.do("PUT", fdResource+"11:22:33:44:55:66", `{"pvid":6}`)
	env.do("DELETE", fdResource+"11:22:33:44:55:66", "")
	// bulk actions call no post hooks, as in Perl
	env.do("PATCH", fdCollection+"/bulk_update", `{"items":[{"id":"aa:bb:cc:dd:ee:ff","pvid":3}]}`)
	env.do("POST", fdCollection+"/bulk_delete", `{"items":["aa:bb:cc:dd:ee:ff"]}`)

	want := []string{
		"PostCreate 00:00:00:00:00:01 old=false",
		"PostUpdate 11:22:33:44:55:66 old=true",
		"PostUpdate 11:22:33:44:55:66 old=false",
		"CanDelete 11:22:33:44:55:66",
		"PreRemove 11:22:33:44:55:66 pvid=6",
		"PostRemove 11:22:33:44:55:66 pvid=6",
	}
	if !reflect.DeepEqual(h.calls, want) {
		t.Errorf("calls\n%s\nwant\n%s", strings.Join(h.calls, "\n"), strings.Join(want, "\n"))
	}
}

func TestHookCanDelete(t *testing.T) {
	env, h := newHooksEnv(t)
	h.canDelete = func(id string) (int, string) { return 422, "Used by a switch" }
	before := env.file()
	code, out, _ := env.do("DELETE", fdResource+"11:22:33:44:55:66", "")
	if code != 422 {
		t.Errorf("status %d", code)
	}

	assertJSON(t, out, `{"message":"Used by a switch","errors":[],"status":422}`)
	if env.file() != before || len(env.audits) != 0 {
		t.Errorf("a refused delete changed something")
	}
}

func TestHookItemShown(t *testing.T) {
	env, h := newHooksEnv(t)
	h.itemShown = func(item configstore.Item) bool { return item["id"] != "11:22:33:44:55:66" }
	// as in Perl, the items are hidden after the search: total_count is unchanged
	_, out, _ := env.do("GET", fdCollection+"?fields=id", "")
	assertJSON(t, out, `{"items":[{"id":"aa:bb:cc:dd:ee:ff"}],"prevCursor":0,"total_count":2,"status":200}`)

	_, out, _ = env.do("POST", fdCollection+"/search", `{"fields":["id"]}`)
	assertJSON(t, out, `{"items":[{"id":"aa:bb:cc:dd:ee:ff"}],"prevCursor":0,"total_count":2,"status":200}`)

	// raw items are not filtered
	_, out, _ = env.do("GET", fdCollection+"?raw=1&fields=id", "")
	if len(out["items"].([]any)) != 2 {
		t.Errorf("raw items filtered: %v", out)
	}
}

func TestHookFieldsToMask(t *testing.T) {
	env, h := newHooksEnv(t)
	h.fieldsToMask = []string{"password", "secret"}
	env.do("PATCH", fdCollection+"/bulk_update", `{"items":[{"id":"aa:bb:cc:dd:ee:ff","pvid":3,"secret":"s"}],"secret":"t"}`)
	if len(env.audits) != 1 {
		t.Fatalf("%d audits", len(env.audits))
	}

	var req map[string]any
	json.Unmarshal([]byte(env.audits[0].Request), &req)
	if req["secret"] != maskedValue || req["items"].([]any)[0].(map[string]any)["secret"] != maskedValue {
		t.Errorf("not masked: %s", env.audits[0].Request)
	}
}

func TestHookCleanupItemForGet(t *testing.T) {
	env, h := newHooksEnv(t)
	h.forGet = func(item configstore.Item) configstore.Item {
		item["extra"] = "x"
		return item
	}

	_, out, _ := env.do("GET", fdResource+"11:22:33:44:55:66", "")
	if out["item"].(map[string]any)["extra"] != "x" {
		t.Errorf("hook not applied: %v", out)
	}

	// only on GET of an item
	_, out, _ = env.do("GET", fdCollection, "")
	if _, ok := out["items"].([]any)[0].(map[string]any)["extra"]; ok {
		t.Errorf("hook applied on the list")
	}
}

func TestHookCleanupItemForCreateAndValidate(t *testing.T) {
	env, h := newHooksEnv(t)
	h.forCreate = func(item configstore.Item) configstore.Item {
		if _, ok := item["pvid"]; !ok {
			item["pvid"] = "99"
		}

		return item
	}

	validated := 0
	h.forValidate = func(item configstore.Item) configstore.Item {
		validated++
		return item
	}

	code, out, _ := env.do("POST", fdCollection, `{"id":"00:00:00:00:00:01"}`)
	if code != 201 || !strings.Contains(env.file(), "[00:00:00:00:00:01]\npvid=99\n") {
		t.Errorf("create %d %v\n%s", code, out, env.file())
	}

	env.do("PATCH", fdResource+"11:22:33:44:55:66", `{"pvid":5}`)
	env.do("PUT", fdResource+"11:22:33:44:55:66", `{"pvid":6}`)
	env.do("PATCH", fdCollection+"/bulk_update", `{"items":[{"id":"aa:bb:cc:dd:ee:ff","pvid":3}]}`)
	env.do("POST", fdCollection+"/bulk_import", `{"items":[{"id":"00:00:00:00:00:02","pvid":3}]}`)
	// create, update, replace, bulk_update, bulk_import
	if validated != 5 {
		t.Errorf("CleanupItemForValidate called %d times", validated)
	}
}

func TestHookCleanupItemForUpdateAndReplace(t *testing.T) {
	env, h := newHooksEnv(t)
	h.forUpdate = func(old, value, patch configstore.Item) {
		if old["pvid"] != int64(1) || patch["pvid"] != json.Number("5") {
			t.Errorf("old %v patch %v", old, patch)
		}

		value["taggedVlan"] = "7"
	}

	h.forReplace = func(item configstore.Item) configstore.Item {
		item["ip"] = "9.9.9.9"
		return item
	}

	h.forBulkUpdate = func(old, value, item configstore.Item) {
		value["taggedVlan"] = "8"
	}

	env.do("PATCH", fdResource+"11:22:33:44:55:66", `{"pvid":5}`)
	if !strings.Contains(env.file(), "taggedVlan=7") {
		t.Errorf("CleanupItemForUpdate not applied:\n%s", env.file())
	}

	env.do("PUT", fdResource+"aa:bb:cc:dd:ee:ff", `{"pvid":6}`)
	if !strings.Contains(env.file(), "ip=9.9.9.9") {
		t.Errorf("CleanupItemForReplace not applied:\n%s", env.file())
	}

	env.do("PATCH", fdCollection+"/bulk_update", `{"items":[{"id":"aa:bb:cc:dd:ee:ff","pvid":3}]}`)
	if !strings.Contains(env.file(), "taggedVlan=8") {
		t.Errorf("CleanupItemForBulkUpdate not applied:\n%s", env.file())
	}
}
