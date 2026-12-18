package configapi

import (
	"context"
	"encoding/json"
	"github.com/inverse-inc/packetfence/go/configstore"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTasks records the task status updates
type fakeTasks struct {
	mu     sync.Mutex
	events []string
	result any
	done   chan struct{}
}

func newFakeTasks() *fakeTasks { return &fakeTasks{done: make(chan struct{})} }

func (f *fakeTasks) add(e string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
}

func (f *fakeTasks) Start(ctx context.Context, id string) error {
	f.add("start " + id)
	return nil
}

func (f *fakeTasks) Completed(ctx context.Context, id string, result any) error {
	f.add("completed " + id)
	f.result = result
	close(f.done)
	return nil
}

func (f *fakeTasks) Failed(ctx context.Context, id string, err any) error {
	f.add("failed " + id)
	f.result = err
	close(f.done)
	return nil
}

func TestBulkImportEmpty(t *testing.T) {
	env := newTestEnv(t, fdConf)
	before := env.file()
	code, out, _ := env.do("POST", fdCollection+"/bulk_import", `{"items":[]}`)
	if code != 200 {
		t.Fatalf("status %d", code)
	}

	assertJSON(t, out, `{"items":[],"status":200}`)
	if env.file() != before || env.syncer.calls != 0 {
		t.Errorf("an empty import committed")
	}

	code, out, _ = env.do("POST", fdCollection+"/bulk_import", `{`)
	if code != 400 {
		t.Errorf("bad JSON %d", code)
	}

	assertJSON(t, out, `{"message":"Bad Request. One of the submitted parameters has an invalid format","status":400}`)
}

func TestBulkImport(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("POST", fdCollection+"/bulk_import", `{"items":[
		{"id":"00-00-00-00-00-AA","pvid":5,"trunkPort":true},
		{"id":"11:22:33:44:55:66","pvid":" 9 ","ip":null,"unknown":"x"},
		{"pvid":1},
		{"id":"00:00:00:00:00:07","pvid":"x"}
	]}`)
	if code != 200 {
		t.Fatalf("status %d %v", code, out)
	}

	assertJSON(t, out, `{"items":[
		{"item":{"id":"00-00-00-00-00-AA","pvid":5,"trunkPort":true},"status":200,"isNew":true},
		{"item":{"id":"11:22:33:44:55:66","pvid":" 9 ","ip":null,"unknown":"x"},"status":200,"isNew":false},
		{"field":"id","message":"Field id missing","status":422},
		{"item":{"id":"00:00:00:00:00:07","pvid":"x"},"status":422,"message":"Unable to validate",
		 "errors":[{"field":"pvid","message":"Value must be an integer Value must be a positive integer"}]}
	],"status":200}`)

	// the id is used as sent (not cleaned) as in Perl, the values are the
	// validated ones of the keys in the item (Perl writes them as sent)
	f := env.file()
	for _, want := range []string{
		"[11:22:33:44:55:66]\npvid=9\n",
		"[00-00-00-00-00-AA]\npvid=5\ntrunkPort=1\n",
	} {
		if !strings.Contains(f, want) {
			t.Errorf("file does not contain %q:\n%s", want, f)
		}
	}

	if strings.Contains(f, "00:00:00:00:00:07") || strings.Contains(f, "ip=1.2.3.4") || strings.Contains(f, "unknown") {
		t.Errorf("unexpected file:\n%s", f)
	}

	if env.syncer.calls != 1 {
		t.Errorf("syncer called %d times", env.syncer.calls)
	}

	if len(env.audits) != 1 || env.audits[0].Action != "api.v1.Config.FloatingDevices.bulk_import" || env.audits[0].ObjectId != "" {
		t.Errorf("audits %+v", env.audits)
	}
}

func TestBulkImportStopOnFirstError(t *testing.T) {
	env := newTestEnv(t, fdConf)
	_, out, _ := env.do("POST", fdCollection+"/bulk_import", `{"stopOnFirstError":true,"items":[
		{"id":"00:00:00:00:00:01","pvid":1},
		{"id":"00:00:00:00:00:02","pvid":"x"},
		{"id":"00:00:00:00:00:03"},
		{"id":"00:00:00:00:00:04","pvid":4}
	]}`)

	// the skipped items carry their validation errors, which replace "Skipped"
	assertJSON(t, out, `{"items":[
		{"item":{"id":"00:00:00:00:00:01","pvid":1},"status":200,"isNew":true},
		{"item":{"id":"00:00:00:00:00:02","pvid":"x"},"status":422,"message":"Unable to validate",
		 "errors":[{"field":"pvid","message":"Value must be an integer Value must be a positive integer"}]},
		{"item":{"id":"00:00:00:00:00:03"},"status":424,"message":"Unable to validate",
		 "errors":[{"field":"pvid","message":"Native VLAN field is required"}]},
		{"item":{"id":"00:00:00:00:00:04","pvid":4},"status":424,"message":"Skipped"}
	],"status":200}`)

	f := env.file()
	if !strings.Contains(f, "[00:00:00:00:00:01]") || strings.Contains(f, "00:00:00:00:00:04") {
		t.Errorf("unexpected file:\n%s", f)
	}

	// stopped on the first item: nothing is committed
	env2 := newTestEnv(t, fdConf)
	env2.do("POST", fdCollection+"/bulk_import", `{"stopOnFirstError":1,"items":[{"id":"00:00:00:00:00:02","pvid":"x"},{"id":"00:00:00:00:00:04","pvid":4}]}`)
	if env2.syncer.calls != 0 {
		t.Errorf("committed after stopping on the first item")
	}
}

func TestBulkImportIgnore(t *testing.T) {
	env := newTestEnv(t, fdConf)
	before := env.file()
	_, out, _ := env.do("POST", fdCollection+"/bulk_import", `{"ignoreUpdateIfExists":true,"ignoreInsertIfNotExists":true,"items":[
		{"id":"11:22:33:44:55:66","pvid":9},
		{"id":"00:00:00:00:00:01","pvid":1}
	]}`)
	assertJSON(t, out, `{"items":[
		{"item":{"id":"11:22:33:44:55:66","pvid":9},"status":409,"message":"Skip already exists","isNew":false},
		{"item":{"id":"00:00:00:00:00:01","pvid":1},"status":404,"message":"Skip does not exists","isNew":true}
	],"status":200}`)

	if env.file() != before {
		t.Errorf("file changed:\n%s", env.file())
	}

	// Perl quirk kept: the processed items are committed even when skipped
	if env.syncer.calls != 1 {
		t.Errorf("syncer called %d times", env.syncer.calls)
	}
}

func TestBulkImportAsync(t *testing.T) {
	env := newTestEnv(t, fdConf)
	tasks := newFakeTasks()
	env.res.Tasks = tasks
	code, out, _ := env.do("POST", fdCollection+"/bulk_import", `{"async":true,"items":[{"id":"00:00:00:00:00:01","pvid":1}]}`)
	if code != 202 {
		t.Fatalf("status %d %v", code, out)
	}

	taskID, _ := out["task_id"].(string)
	if !strings.HasPrefix(taskID, "ApiTask:") || out["status"] != float64(202) {
		t.Fatalf("response %v", out)
	}

	select {
	case <-tasks.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the task did not complete")
	}

	tasks.mu.Lock()
	defer tasks.mu.Unlock()
	if len(tasks.events) != 2 || tasks.events[0] != "start "+taskID || tasks.events[1] != "completed "+taskID {
		t.Errorf("events %v", tasks.events)
	}

	// the result as stored, in JSON
	stored, _ := json.Marshal(tasks.result)
	assertJSON(t, decode(t, string(stored)), `{"items":[{"item":{"id":"00:00:00:00:00:01","pvid":1},"status":200,"isNew":true}]}`)
	if !strings.Contains(env.file(), "[00:00:00:00:00:01]\npvid=1\n") {
		t.Errorf("not imported:\n%s", env.file())
	}

	if len(env.audits) != 1 || env.audits[0].Status != 202 {
		t.Errorf("audits %+v", env.audits)
	}
}

func TestBulkImportAsyncLockTimeout(t *testing.T) {
	env := newTestEnv(t, fdConf)
	tasks := newFakeTasks()
	env.res.Tasks = tasks
	ss, err := env.res.Store.Open(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()

	code, _, _ := env.do("POST", fdCollection+"/bulk_import", `{"async":true,"items":[{"id":"00:00:00:00:00:01","pvid":1}]}`)
	if code != 202 {
		t.Fatalf("status %d", code)
	}

	select {
	case <-tasks.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the task did not finish")
	}

	tasks.mu.Lock()
	defer tasks.mu.Unlock()
	if len(tasks.events) != 2 || !strings.HasPrefix(tasks.events[1], "failed ") {
		t.Errorf("events %v", tasks.events)
	}
}

// panicSyncer panics in the commit, as pfconfigdriver does when pfconfig
// cannot be reached
type panicSyncer struct{}

func (panicSyncer) Sync(ctx context.Context, s *configstore.Store) error {
	panic("Can't connect to pfconfig socket")
}

// A panic in an async import does not crash the process: the task fails
func TestBulkImportAsyncPanic(t *testing.T) {
	env := newTestEnv(t, fdConf)
	tasks := newFakeTasks()
	env.res.Tasks = tasks
	env.res.Store.Syncer = panicSyncer{}
	code, out, _ := env.do("POST", fdCollection+"/bulk_import", `{"async":true,"items":[{"id":"00:00:00:00:00:01","pvid":1}]}`)
	if code != 202 {
		t.Fatalf("status %d %v", code, out)
	}

	select {
	case <-tasks.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the task did not finish")
	}

	tasks.mu.Lock()
	defer tasks.mu.Unlock()
	taskID, _ := out["task_id"].(string)
	if len(tasks.events) != 2 || tasks.events[1] != "failed "+taskID {
		t.Errorf("events %v", tasks.events)
	}

	stored, _ := json.Marshal(tasks.result)
	assertJSON(t, decode(t, string(stored)), `{"message":"Unable to import the items"}`)
}

// panicTasks panics on every update, as RedisTaskStatus can when pfconfig
// cannot be reached
type panicTasks struct{ failed chan struct{} }

func (p *panicTasks) Start(ctx context.Context, id string) error { panic("start") }

func (p *panicTasks) Completed(ctx context.Context, id string, result any) error {
	panic("completed")
}

func (p *panicTasks) Failed(ctx context.Context, id string, err any) error {
	close(p.failed)
	panic("failed")
}

// A panic of the task status itself does not crash the process either
func TestBulkImportAsyncTaskStatusPanic(t *testing.T) {
	env := newTestEnv(t, fdConf)
	tasks := &panicTasks{failed: make(chan struct{})}
	env.res.Tasks = tasks
	code, _, _ := env.do("POST", fdCollection+"/bulk_import", `{"async":true,"items":[{"id":"00:00:00:00:00:01","pvid":1}]}`)
	if code != 202 {
		t.Fatalf("status %d", code)
	}

	select {
	case <-tasks.failed:
	case <-time.After(5 * time.Second):
		t.Fatal("the failure was not recorded")
	}

	// the recover of Failed's panic runs after it: give it the time to
	time.Sleep(100 * time.Millisecond)
}
