package configapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/inverse-inc/packetfence/go/admin_api_audit_log"
	"github.com/inverse-inc/packetfence/go/configstore"
	"github.com/julienschmidt/httprouter"
)

const (
	fdCollection = "/api/v1/config/floating_devices"
	fdResource   = "/api/v1/config/floating_device/"
)

const fdConf = `[11:22:33:44:55:66]
ip=1.2.3.4
pvid=1

[aa:bb:cc:dd:ee:ff]
pvid=2
trunkPort=yes
taggedVlan=2,3
`

type fakeSyncer struct {
	calls int
	err   error
}

func (f *fakeSyncer) Sync(ctx context.Context, s *configstore.Store) error {
	f.calls++
	return f.err
}

type testEnv struct {
	t      *testing.T
	res    *Resource
	router *httprouter.Router
	syncer *fakeSyncer
	audits []*admin_api_audit_log.AdminApiAuditLog
}

func newTestEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "floating_network_device.conf")
	if content != "" {
		if err := os.WriteFile(file, []byte(content), 0664); err != nil {
			t.Fatal(err)
		}
	}

	env := &testEnv{t: t, syncer: &fakeSyncer{}}
	env.res = NewFloatingDevices(nil)
	env.res.Store.File = file
	env.res.Store.LockDir = dir
	env.res.Store.LockTimeout = 200 * time.Millisecond
	env.res.Store.ConfigVersionFile = filepath.Join(dir, "config_version")
	env.res.Store.Syncer = env.syncer
	env.res.Audit = func(ctx context.Context, l *admin_api_audit_log.AdminApiAuditLog) {
		env.audits = append(env.audits, l)
	}

	env.router = httprouter.New()
	env.res.AddToRouter(env.router)
	return env
}

func (e *testEnv) do(method, path, body string) (int, map[string]any, http.Header) {
	e.t.Helper()
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}

	r.Header.Set("X-PacketFence-Username", "admin")
	w := httptest.NewRecorder()
	e.router.ServeHTTP(w, r)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("%s %s: invalid JSON %q: %s", method, path, w.Body.String(), err)
	}

	return w.Code, out, w.Header()
}

func (e *testEnv) file() string {
	e.t.Helper()
	b, err := os.ReadFile(e.res.Store.File)
	if err != nil {
		e.t.Fatal(err)
	}

	return string(b)
}

func decode(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}

	return v
}

func assertJSON(t *testing.T, got any, want string) {
	t.Helper()
	if w := decode(t, want); !reflect.DeepEqual(got, w) {
		g, _ := json.Marshal(got)
		t.Errorf("got  %s\nwant %s", g, want)
	}
}

func TestBulkImportIsNotRouted(t *testing.T) {
	env := newTestEnv(t, fdConf)
	if h, _, _ := env.router.Lookup("POST", fdCollection+"/bulk_import"); h != nil {
		t.Errorf("bulk_import must fall through to the Perl API")
	}
}

func TestList(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("GET", fdCollection, "")
	if code != 200 {
		t.Fatalf("status %d", code)
	}

	assertJSON(t, out, `{
		"items": [
			{"id":"11:22:33:44:55:66","ip":"1.2.3.4","pvid":1,"trunkPort":null,"taggedVlan":null,"not_deletable":false,"not_sortable":false},
			{"id":"aa:bb:cc:dd:ee:ff","ip":null,"pvid":2,"trunkPort":"yes","taggedVlan":"2,3","not_deletable":false,"not_sortable":false}
		],
		"prevCursor": 0,
		"total_count": 2,
		"status": 200
	}`)

	_, out, _ = env.do("GET", fdCollection+"?limit=1&cursor=0&fields=id,pvid&sort=id+DESC", "")
	assertJSON(t, out, `{"items":[{"id":"aa:bb:cc:dd:ee:ff","pvid":2}],"prevCursor":0,"nextCursor":1,"total_count":2,"status":200}`)

	_, out, _ = env.do("GET", fdCollection+"?raw=1&limit=1", "")
	assertJSON(t, out, `{"items":[{"id":"11:22:33:44:55:66","ip":"1.2.3.4","pvid":"1"}],"prevCursor":0,"nextCursor":1,"total_count":2,"status":200}`)
}

func TestListMissingFile(t *testing.T) {
	env := newTestEnv(t, "")
	code, out, _ := env.do("GET", fdCollection, "")
	if code != 200 {
		t.Fatalf("status %d", code)
	}

	assertJSON(t, out, `{"items":[],"prevCursor":0,"total_count":0,"status":200}`)
}

func TestSearch(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("POST", fdCollection+"/search", `{"query":{"op":"equals","field":"trunkPort","value":"yes"},"fields":["id"]}`)
	if code != 200 {
		t.Fatalf("status %d %v", code, out)
	}

	assertJSON(t, out, `{"items":[{"id":"aa:bb:cc:dd:ee:ff"}],"prevCursor":0,"total_count":2,"status":200}`)

	code, out, _ = env.do("POST", fdCollection+"/search", `{"sort":["pvid DESC"],"limit":1}`)
	if code != 200 || out["nextCursor"] != float64(1) {
		t.Errorf("sorted search %d %v", code, out)
	}

	if items := out["items"].([]any); items[0].(map[string]any)["id"] != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("sorted search items %v", items)
	}

	code, out, _ = env.do("POST", fdCollection+"/search", `{`)
	if code != 400 || out["message"] != "Bad Request. One of the submitted parameters has an invalid format" {
		t.Errorf("bad JSON %d %v", code, out)
	}

	code, out, _ = env.do("POST", fdCollection+"/search", `{"query":{"op":"bogus","field":"id","value":"x"}}`)
	if code != 422 || out["message"] != "bogus is an invalid op" {
		t.Errorf("bad op %d %v", code, out)
	}
}

func TestGet(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("GET", fdResource+"aa:bb:cc:dd:ee:ff", "")
	if code != 200 {
		t.Fatalf("status %d", code)
	}

	assertJSON(t, out, `{"item":{"id":"aa:bb:cc:dd:ee:ff","ip":null,"pvid":2,"trunkPort":"yes","taggedVlan":"2,3","not_deletable":false,"not_sortable":false},"status":200}`)

	code, out, _ = env.do("GET", fdResource+"00:00:00:00:00:00", "")
	assertJSON(t, out, `{"message":"Item (00:00:00:00:00:00) not found","errors":[],"status":404}`)
	if code != 404 {
		t.Errorf("status %d", code)
	}

	if len(env.audits) != 0 {
		t.Errorf("reads are not audited")
	}
}

func TestCreate(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, hdr := env.do("POST", fdCollection, `{"id":"00-11-22-33-44-AA","ip":" 10.0.0.1 ","pvid":10,"password":"secret"}`)
	if code != 201 {
		t.Fatalf("status %d %v", code, out)
	}

	assertJSON(t, out, `{"id":"00:11:22:33:44:aa","message":"'00:11:22:33:44:aa' created","status":201}`)
	if got := hdr.Get("Location"); got != fdCollection+"/00:11:22:33:44:aa" {
		t.Errorf("Location %q", got)
	}

	// a checkbox missing from the request is written as 0
	if !strings.Contains(env.file(), "[00:11:22:33:44:aa]\nip=10.0.0.1\npvid=10\ntrunkPort=0\n") {
		t.Errorf("unexpected file:\n%s", env.file())
	}

	if env.syncer.calls != 1 {
		t.Errorf("syncer called %d times", env.syncer.calls)
	}

	if len(env.audits) != 1 {
		t.Fatalf("%d audit records", len(env.audits))
	}

	a := env.audits[0]
	if a.Action != "api.v1.Config.FloatingDevices.create" || a.ObjectId != "00:11:22:33:44:aa" ||
		a.UserName != "admin" || a.Method != "POST" || a.Status != 201 || a.Url != fdCollection {
		t.Errorf("audit record %+v", a)
	}

	var req map[string]any
	json.Unmarshal([]byte(a.Request), &req)
	if req["password"] != "************************" || req["pvid"] != float64(10) {
		t.Errorf("audit request %s", a.Request)
	}

	code, out, _ = env.do("POST", fdCollection, `{"id":"aa:bb:cc:dd:ee:ff","pvid":3}`)
	if code != 409 || out["message"] != "An attempt to add a duplicate entry was stopped. Entry already exists and should be modified instead of created" {
		t.Errorf("duplicate %d %v", code, out)
	}

	// the duplicate check is on the cleaned id
	code, _, _ = env.do("POST", fdCollection, `{"id":"AA:BB:CC:DD:EE:FF","pvid":3}`)
	if code != 409 {
		t.Errorf("duplicate with another MAC format %d", code)
	}

	if len(env.audits) != 1 {
		t.Errorf("errors are not audited")
	}
}

func TestCreateErrors(t *testing.T) {
	env := newTestEnv(t, fdConf)
	before := env.file()
	for _, tt := range []struct {
		name string
		body string
		code int
		want string
	}{
		{"bad JSON", `{`, 400, ""},
		{"missing id", `{}`, 422, `{"message":"Unable to validate","errors":[{"message":"id field is required","field":"id"}],"status":422}`},
		{"empty id", `{"id":"","pvid":1}`, 422, `{"message":"Unable to validate","errors":[{"message":"id field is required","field":"id"}],"status":422}`},
		{"invalid values", `{"id":"zz","ip":"1.2.3","pvid":"-1"}`, 422,
			`{"message":"Unable to validate","errors":[
				{"field":"id","message":"Value must be a MAC address"},
				{"field":"ip","message":"Value must be an IPv4 address"},
				{"field":"pvid","message":"Value must be a positive integer"}
			],"status":422}`},
		// the "isn't numeric" warning of the >= 0 check is an error too
		{"not an integer", `{"id":"00:00:00:00:00:01","pvid":"abc"}`, 422,
			`{"message":"Unable to validate","errors":[{"field":"pvid","message":"Value must be an integer Value must be a positive integer"}],"status":422}`},
		{"decimal", `{"id":"00:00:00:00:00:01","pvid":"1.5"}`, 422,
			`{"message":"Unable to validate","errors":[{"field":"pvid","message":"Value must be an integer"}],"status":422}`},
		{"missing pvid", `{"id":"00:00:00:00:00:01"}`, 422,
			`{"message":"Unable to validate","errors":[{"field":"pvid","message":"Native VLAN field is required"}],"status":422}`},
		{"blank pvid", `{"id":"00:00:00:00:00:01","pvid":"  "}`, 422,
			`{"message":"Unable to validate","errors":[{"field":"pvid","message":"Native VLAN field is required"}],"status":422}`},
		{"trunk without vlans", `{"id":"00:00:00:00:00:01","pvid":1,"trunkPort":"yes","taggedVlan":"2,a"}`, 422,
			`{"message":"Unable to validate","errors":[{"field":"taggedVlan","message":"Please specify the VLANs to be tagged on the port."}],"status":422}`},
		{"trunk with no taggedVlan", `{"id":"00:00:00:00:00:01","pvid":1,"trunkPort":"yes"}`, 422,
			`{"message":"Unable to validate","errors":[{"field":"taggedVlan","message":"Please specify the VLANs to be tagged on the port."}],"status":422}`},
		{"multiple values", `{"id":"00:00:00:00:00:01","pvid":1,"ip":["1.2.3.4"]}`, 422,
			`{"message":"Unable to validate","errors":[{"field":"ip","message":"Field must contain a single value"}],"status":422}`},
		{"zero MAC", `{"id":"00:00:00:00:00:00","pvid":1}`, 422,
			`{"message":"Unable to validate","errors":[{"field":"id","message":"Value must be a MAC address"}],"status":422}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			code, out, _ := env.do("POST", fdCollection, tt.body)
			if code != tt.code {
				t.Errorf("status %d, want %d: %v", code, tt.code, out)
			}

			if tt.want != "" {
				assertJSON(t, out, tt.want)
			}
		})
	}

	if env.file() != before || env.syncer.calls != 0 || len(env.audits) != 0 {
		t.Errorf("a failed create changed something")
	}
}

func TestUpdate(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("PATCH", fdResource+"11:22:33:44:55:66", `{"pvid":"20","trunkPort":"yes","taggedVlan":"5"}`)
	if code != 200 {
		t.Fatalf("status %d %v", code, out)
	}

	assertJSON(t, out, `{"id":"11:22:33:44:55:66","message":"Settings updated","status":200}`)
	if !strings.Contains(env.file(), "[11:22:33:44:55:66]\nip=1.2.3.4\npvid=20\ntaggedVlan=5\ntrunkPort=yes\n") {
		t.Errorf("unexpected file:\n%s", env.file())
	}

	if len(env.audits) != 1 || env.audits[0].Action != "api.v1.Config.FloatingDevices.resource.update" || env.audits[0].ObjectId != "11:22:33:44:55:66" {
		t.Errorf("audit %+v", env.audits)
	}

	// null deletes a value
	code, _, _ = env.do("PATCH", fdResource+"11:22:33:44:55:66", `{"ip":null}`)
	if code != 200 || strings.Contains(env.file(), "ip=") {
		t.Errorf("null ip: %d\n%s", code, env.file())
	}

	code, out, _ = env.do("PATCH", fdResource+"11:22:33:44:55:66", `{"pvid":"x"}`)
	if code != 422 {
		t.Errorf("invalid patch %d %v", code, out)
	}

	code, _, _ = env.do("PATCH", fdResource+"00:00:00:00:00:00", `{"pvid":1}`)
	if code != 404 {
		t.Errorf("unknown id %d", code)
	}

	code, _, _ = env.do("PATCH", fdResource+"11:22:33:44:55:66", `[`)
	if code != 400 {
		t.Errorf("bad JSON %d", code)
	}
}

func TestReplace(t *testing.T) {
	env := newTestEnv(t, fdConf)
	// keys missing from the request are kept, the checkbox is reset
	code, out, _ := env.do("PUT", fdResource+"aa:bb:cc:dd:ee:ff", `{"pvid":7,"ip":"5.5.5.5"}`)
	if code != 200 {
		t.Fatalf("status %d %v", code, out)
	}

	assertJSON(t, out, `{"message":"Settings replaced","status":200}`)
	if !strings.Contains(env.file(), "[aa:bb:cc:dd:ee:ff]\npvid=7\ntrunkPort=0\ntaggedVlan=2,3\nip=5.5.5.5\n") {
		t.Errorf("unexpected file:\n%s", env.file())
	}

	if len(env.audits) != 1 || env.audits[0].Action != "api.v1.Config.FloatingDevices.resource.replace" {
		t.Errorf("audit %+v", env.audits)
	}

	code, _, _ = env.do("PUT", fdResource+"aa:bb:cc:dd:ee:ff", `{"ip":"5.5.5.5"}`)
	if code != 422 {
		t.Errorf("missing required pvid %d", code)
	}
}

func TestRemove(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("DELETE", fdResource+"11:22:33:44:55:66", "")
	if code != 200 {
		t.Fatalf("status %d %v", code, out)
	}

	assertJSON(t, out, `{"message":"Deleted 11:22:33:44:55:66 successfully","status":200}`)
	if strings.Contains(env.file(), "11:22:33:44:55:66") {
		t.Errorf("not removed:\n%s", env.file())
	}

	if len(env.audits) != 1 || env.audits[0].Action != "api.v1.Config.FloatingDevices.resource.remove" {
		t.Errorf("audit %+v", env.audits)
	}

	code, _, _ = env.do("DELETE", fdResource+"11:22:33:44:55:66", "")
	if code != 404 {
		t.Errorf("second delete %d", code)
	}
}

func TestSortItems(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("PATCH", fdCollection+"/sort_items", `{"items":["aa:bb:cc:dd:ee:ff","11:22:33:44:55:66"]}`)
	if code != 200 {
		t.Fatalf("status %d %v", code, out)
	}

	assertJSON(t, out, `{"status":200}`)
	f := env.file()
	if strings.Index(f, "aa:bb:cc:dd:ee:ff") > strings.Index(f, "11:22:33:44:55:66") {
		t.Errorf("not sorted:\n%s", f)
	}

	if len(env.audits) != 1 || env.audits[0].Action != "api.v1.Config.FloatingDevices.sort_items" || env.audits[0].ObjectId != "" {
		t.Errorf("audit %+v", env.audits)
	}

	code, out, _ = env.do("PATCH", fdCollection+"/sort_items", `{"items":["nope"]}`)
	if code != 422 || out["message"] != "Items cannot be resorted in the configuration" {
		t.Errorf("unknown item %d %v", code, out)
	}
}

func TestBulkUpdate(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("PATCH", fdCollection+"/bulk_update", `{"items":[
		{"id":"11:22:33:44:55:66","pvid":30},
		{"pvid":1},
		{"id":"nope","pvid":1},
		{"id":"aa:bb:cc:dd:ee:ff","pvid":"bad"}
	]}`)
	if code != 200 {
		t.Fatalf("status %d %v", code, out)
	}

	assertJSON(t, out, `{"items":[
		{"index":0,"id":"11:22:33:44:55:66","status":200},
		{"index":1,"id":null,"status":422,"message":"no id given"},
		{"index":2,"id":"nope","status":422,"message":"'nope' is not found"},
		{"index":3,"id":"aa:bb:cc:dd:ee:ff","status":422,"message":"Unable to validate","errors":[{"field":"pvid","message":"Value must be an integer Value must be a positive integer"}]}
	],"status":200}`)

	if !strings.Contains(env.file(), "[11:22:33:44:55:66]\nip=1.2.3.4\npvid=30\ntrunkPort=0\n") {
		t.Errorf("unexpected file:\n%s", env.file())
	}

	if env.syncer.calls != 1 || len(env.audits) != 1 || env.audits[0].Action != "api.v1.Config.FloatingDevices.bulk_update" {
		t.Errorf("syncer %d audits %+v", env.syncer.calls, env.audits)
	}

	// nothing changed: no commit
	code, _, _ = env.do("PATCH", fdCollection+"/bulk_update", `{"items":[{"id":"11:22:33:44:55:66","pvid":30}]}`)
	if code != 200 || env.syncer.calls != 1 {
		t.Errorf("unchanged item committed: %d %d", code, env.syncer.calls)
	}
}

func TestBulkDelete(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("POST", fdCollection+"/bulk_delete", `{"items":["11:22:33:44:55:66","nope"]}`)
	if code != 200 {
		t.Fatalf("status %d %v", code, out)
	}

	assertJSON(t, out, `{"items":[
		{"index":0,"id":"11:22:33:44:55:66","status":200},
		{"index":1,"id":"nope","status":422,"message":"'nope' is not found"}
	],"status":200}`)

	if strings.Contains(env.file(), "11:22:33:44:55:66") || env.syncer.calls != 1 {
		t.Errorf("not deleted:\n%s", env.file())
	}
}

// the meta of t/unittest/UnifiedApi/Controller/Config/OPTIONS.t
const fdOptionsMeta = `{
	"id": {"default":null,"placeholder":null,"required":true,"type":"string","implied":null,
		"pattern":{"message":"Mac Address","regex":"[0-9A-Fa-f][0-9A-Fa-f](:[0-9A-Fa-f][0-9A-Fa-f]){5}"}},
	"ip": {"default":null,"placeholder":null,"required":false,"type":"string","implied":null},
	"pvid": {"default":null,"min_value":0,"placeholder":null,"required":true,"type":"integer","implied":null},
	"taggedVlan": {"default":null,"placeholder":null,"required":false,"implied":null,"type":"string"},
	"trunkPort": {"default":null,"placeholder":null,"required":false,"implied":null,"type":"string"}
}`

func TestOptions(t *testing.T) {
	env := newTestEnv(t, fdConf)
	code, out, _ := env.do("OPTIONS", fdCollection, "")
	if code != 200 {
		t.Fatalf("status %d", code)
	}

	assertJSON(t, out, `{"meta":`+fdOptionsMeta+`,"status":200}`)

	code, out, _ = env.do("OPTIONS", fdResource+"aa:bb:cc:dd:ee:ff", "")
	if code != 200 {
		t.Fatalf("status %d", code)
	}

	meta := decode(t, fdOptionsMeta).(map[string]any)
	delete(meta, "id")
	want, _ := json.Marshal(map[string]any{"meta": meta, "status": 200})
	assertJSON(t, out, string(want))

	code, _, _ = env.do("OPTIONS", fdResource+"00:00:00:00:00:00", "")
	if code != 404 {
		t.Errorf("unknown id %d", code)
	}
}

func TestLockTimeout(t *testing.T) {
	env := newTestEnv(t, fdConf)
	ss, err := env.res.Store.Open(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()

	code, out, hdr := env.do("POST", fdCollection, `{"id":"00:00:00:00:00:01","pvid":1}`)
	if code != 503 || hdr.Get("Retry-After") != "5" {
		t.Errorf("status %d Retry-After %q", code, hdr.Get("Retry-After"))
	}

	want := "The configuration file " + env.res.Store.File + " is being modified by another request, please try again"
	if out["message"] != want {
		t.Errorf("message %v", out["message"])
	}

	// reads do not wait for the lock
	if code, _, _ := env.do("GET", fdCollection, ""); code != 200 {
		t.Errorf("list while locked %d", code)
	}
}

func TestCommitError(t *testing.T) {
	env := newTestEnv(t, fdConf)
	env.syncer.err = errors.New("Could not synchronize cluster (boom).")
	code, out, _ := env.do("DELETE", fdResource+"11:22:33:44:55:66", "")
	if code != 500 || out["message"] != "Could not synchronize cluster (boom)." {
		t.Errorf("status %d %v", code, out)
	}

	if len(env.audits) != 0 {
		t.Errorf("errors are not audited")
	}
}

func TestMACHelpers(t *testing.T) {
	for in, want := range map[string]string{
		"00-11-22-33-44-AA": "00:11:22:33:44:aa",
		"0011.2233.44aa":    "00:11:22:33:44:aa",
		"001122 3344aa":     "00:11:22:33:44:aa",
		"00112233445":       "0",
		"zz:zz:zz:zz:zz:zz": "0",
	} {
		if got := cleanMAC(in); got != want {
			t.Errorf("cleanMAC(%q) = %q, want %q", in, got, want)
		}
	}

	for in, want := range map[string]bool{
		"00:11:22:33:44:aa": true,
		"00-11-22-33-44-AA": true,
		"00:00:00:00:00:00": false,
		"ff:ff:ff:ff:ff:ff": false,
		"1.2.3.4":           false,
		"00:11:22:33:44":    false,
		"001122 3344aa":     false,
	} {
		if got := validMAC(in); got != want {
			t.Errorf("validMAC(%q) = %v, want %v", in, got, want)
		}
	}

	_ = bytes.NewReader
}
