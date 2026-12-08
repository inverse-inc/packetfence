package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inverse-inc/packetfence/go/uiplugins"
	"github.com/julienschmidt/httprouter"
)

const pluginManifest = `{
  "manifestVersion": 1,
  "id": "acme",
  "title": {"en": "Acme"},
  "menu": {"area": "configuration", "can": "read syslog"},
  "template": "collection",
  "collection": {"columns": [{"key": "id", "label": {"en": "Id"}}]},
  "api": {
    "list": "items",
    "search": "items/search",
    "item": "items/{id}",
    "create": {"path": "items", "can": "create syslog"},
    "update": {"path": "items/{id}", "can": "update syslog"}
  },
  "form": {"fields": [{"namespace": "id", "component": "BaseFormGroupInput"}]}
}`

type pluginRequest struct {
	Method, Path, Query, Body string
	Header                    http.Header
}

// a plugin service: its manifest, and every other request echoed
func testPlugin(t *testing.T, seen *[]pluginRequest) uiplugins.Registration {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == uiplugins.ManifestPath {
			w.Write([]byte(pluginManifest))
			return
		}
		b, _ := io.ReadAll(r.Body)
		*seen = append(*seen, pluginRequest{r.Method, r.URL.Path, r.URL.RawQuery, string(b), r.Header.Clone()})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Plugin", "acme")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(server.Close)
	host, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	return uiplugins.Registration{Name: "acme", Host: host, Port: p}
}

func withRegistrations(t *testing.T, list func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error)) {
	saved := listPluginRegistrations
	listPluginRegistrations = list
	pluginRegistrations.reset()
	t.Cleanup(func() {
		listPluginRegistrations = saved
		pluginRegistrations.reset()
	})
}

func testRouter() *httprouter.Router {
	h := &APIHandler{}
	router := httprouter.New()
	// the routes of buildHandler: a conflict between them panics here
	h.pluginRoutes(router)
	return router
}

func TestPlugins(t *testing.T) {
	seen := []pluginRequest{}
	acme := testPlugin(t, &seen)
	router := testRouter()
	saved := pluginAdminActions
	defer func() { pluginAdminActions = saved }()
	// the admin role "syslog reader" has the action SYSLOG_READ
	pluginAdminActions = func(ctx context.Context, roles []string) map[string]bool {
		if len(roles) == 1 && roles[0] == "syslog reader" {
			return map[string]bool{"SYSLOG_READ": true}
		}
		return map[string]bool{}
	}
	role := "syslog reader"

	get := func() []uiplugins.Plugin {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/plugins", nil)
		r.Header.Set("X-PacketFence-Admin-Roles", role)
		router.ServeHTTP(w, r)
		body := struct {
			Items  []uiplugins.Plugin `json:"items"`
			Status int                `json:"status"`
		}{}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("invalid answer %q: %s", w.Body.String(), err)
		}
		if body.Status != 200 || body.Items == nil {
			t.Fatalf("unexpected answer %q", w.Body.String())
		}
		return body.Items
	}

	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return map[string]uiplugins.Registration{"acme": acme}, nil
	})
	if items := get(); len(items) != 1 || items[0].ID != "acme" {
		t.Errorf("expected the acme plugin, got %+v", items)
	}
	// an admin without its menu.can does not get its manifest
	role = "NONE"
	if items := get(); len(items) != 0 {
		t.Errorf("expected no plugin without read syslog, got %+v", items)
	}
	role = "syslog reader"

	// database unavailable: an empty list, the UI works without plugins
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return nil, errors.New("database unavailable")
	})
	if items := get(); len(items) != 0 {
		t.Errorf("expected no plugin, got %+v", items)
	}
}

func TestPluginProxyLookup(t *testing.T) {
	seen := []pluginRequest{}
	acme := testPlugin(t, &seen)
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return map[string]uiplugins.Registration{"acme": acme}, nil
	})
	saved := pluginAdminActions
	defer func() { pluginAdminActions = saved }()
	// the admin role "syslog reader" has the action SYSLOG_READ
	pluginAdminActions = func(ctx context.Context, roles []string) map[string]bool {
		if len(roles) == 1 && roles[0] == "syslog reader" {
			return map[string]bool{"SYSLOG_READ": true}
		}
		return map[string]bool{}
	}
	router := testRouter()
	for target, code := range map[string]int{"/api/v1/plugin/acme/items": 201, "/api/v1/plugin/unknown/items": 404} {
		r := httptest.NewRequest("GET", target, nil)
		r.Header.Set("X-PacketFence-Admin-Roles", "syslog reader")
		w := httptest.NewRecorder()
		// like ServeHTTP: application/json by default
		w.Header().Set("Content-Type", "application/json")
		router.ServeHTTP(w, r)
		if w.Code != code {
			t.Errorf("%s: expected %d, got %d %s", target, code, w.Code, w.Body.String())
		}
		if ct := w.Header().Values("Content-Type"); len(ct) != 1 {
			t.Errorf("%s: Content-Type %v", target, ct)
		}
	}
	if len(seen) != 1 || seen[0].Path != "/items" || seen[0].Header.Get(uiplugins.ActionsHeader) != "SYSLOG_READ" {
		t.Errorf("unexpected requests to the plugin %+v", seen)
	}
}

// the registrations are read by one query at a time, outside the lock, and a
// failed read is not retried before the TTL (a hung database does not stall
// the requests one after the other)
func TestPluginRegistrationsCache(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	failing := atomic.Bool{}
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		calls.Add(1)
		<-release
		if failing.Load() {
			return nil, errors.New("database unavailable")
		}
		return map[string]uiplugins.Registration{"acme": {Name: "acme", Host: "127.0.0.1", Port: 1}}, nil
	})
	noDB := func(context.Context) *sql.DB { return nil }

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r, err := pluginRegistrations.get(context.Background(), noDB); err != nil || len(r) != 1 {
				t.Errorf("unexpected registrations %v %v", r, err)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if c := calls.Load(); c != 1 {
		t.Errorf("concurrent requests ran %d queries, expected 1", c)
	}

	// a failed read: the previous registrations, and no new query until the TTL
	failing.Store(true)
	pluginRegistrations.lock.Lock()
	pluginRegistrations.expires = time.Now().Add(-time.Second)
	pluginRegistrations.lock.Unlock()
	for i := 0; i < 5; i++ {
		start := time.Now()
		r, err := pluginRegistrations.get(context.Background(), noDB)
		if err != nil || len(r) != 1 {
			t.Errorf("expected the previous registrations, got %v %v", r, err)
		}
		if d := time.Since(start); d > 100*time.Millisecond {
			t.Errorf("a cached failure waited %s", d)
		}
	}
	if c := calls.Load(); c != 2 {
		t.Errorf("a failed read was retried before the TTL: %d queries", c)
	}

	// no previous registrations: the error is cached too
	pluginRegistrations.reset()
	for i := 0; i < 5; i++ {
		if _, err := pluginRegistrations.get(context.Background(), noDB); err == nil {
			t.Error("expected the error")
		}
	}
	if c := calls.Load(); c != 3 {
		t.Errorf("a failed read without previous registrations was retried before the TTL: %d queries", c)
	}

	// a canceled request does not cancel the shared query
	pluginRegistrations.reset()
	failing.Store(false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, err := pluginRegistrations.get(ctx, noDB); err != nil || len(r) != 1 {
		t.Errorf("a canceled request canceled the query: %v %v", r, err)
	}
}

// the SQL handle is read by the node handlers while the plugins may open it
// again: every access goes through the guarded accessors (go test -race)
func TestSQLDBAccess(t *testing.T) {
	database := locationlogHandler(t, &locationlogDriver{switchIPs: map[string]string{"00:11:22:33:44:55": "10.1.2.3"}}).sqlDB()
	h := &APIHandler{}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			h.setSQLDB(database)
		}()
		go func() {
			defer wg.Done()
			// no MAC: reads the handle, no query (the test driver is not
			// safe for concurrent queries)
			h.switchIPsForMacs(context.Background(), nil)
			h.sqlDB()
		}()
	}
	wg.Wait()
	if got := h.switchIPsForMacs(context.Background(), []string{"00:11:22:33:44:55"}); got["00:11:22:33:44:55"] != "10.1.2.3" {
		t.Errorf("unexpected switch IPs %v", got)
	}
}

// a plugin service that only serves a manifest
func testManifestPlugin(t *testing.T, name, manifest string) uiplugins.Registration {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == uiplugins.ManifestPath {
			w.Write([]byte(manifest))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	host, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	return uiplugins.Registration{Name: name, Host: host, Port: p}
}

func widgetsManifest(id, actions, menuCan string) string {
	return `{
  "manifestVersion": 1,
  "id": "` + id + `",
  "title": {"en": "Widgets"},
  "actions": ` + actions + `,
  "menu": {"area": "configuration", "can": ` + menuCan + `},
  "template": "collection",
  "collection": {"columns": [{"key": "id", "label": {"en": "Id"}}]},
  "api": {
    "list": "items",
    "search": "items/search",
    "item": "items/{id}",
    "update": {"path": "items/{id}", "can": "manage"}
  },
  "form": {"fields": [{"namespace": "id", "component": "BaseFormGroupInput"}]}
}`
}

// GET /api/v1/config/admin_roles/plugin_actions: the actions the plugins
// ship, each with its plugin
func TestPluginActions(t *testing.T) {
	seen := []pluginRequest{}
	acme := testPlugin(t, &seen) // only core actions: SYSLOG_*
	gadgets := testManifestPlugin(t, "gadgets", widgetsManifest("gadgets", `{"read": {"grantedBy": ["read system"]}, "manage": {}}`, `{"some": ["read", "read widgets"]}`))
	widgets := testManifestPlugin(t, "widgets", widgetsManifest("widgets", `{"manage": {}}`, `"manage"`))
	router := testRouter()
	savedCore := pluginCoreActions
	pluginCoreActions = func(context.Context) map[string]bool {
		return map[string]bool{"SYSLOG_READ": true, "SYSLOG_CREATE": true, "SYSLOG_UPDATE": true, "SYSTEM_READ": true}
	}
	pluginActions.reset()
	t.Cleanup(func() {
		pluginCoreActions = savedCore
		pluginActions.reset()
	})
	get := func() []pluginAction {
		t.Helper()
		// what a previous step cached is over
		pluginActions.lock.Lock()
		pluginActions.expires = time.Time{}
		pluginActions.lock.Unlock()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/config/admin_roles/plugin_actions", nil))
		var body struct {
			Items  []pluginAction `json:"items"`
			Status int            `json:"status"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("invalid answer %q: %s", w.Body, err)
		}
		if w.Code != http.StatusOK || body.Status != http.StatusOK || body.Items == nil {
			t.Fatalf("unexpected answer %d %q", w.Code, w.Body)
		}
		return body.Items
	}

	// the registrations cannot be read and there is no previous answer
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return nil, errors.New("database unavailable")
	})
	if got := get(); len(got) != 0 {
		t.Errorf("without registrations: %+v", got)
	}
	// they stay unknown: the next request computes them again, and the one
	// of an admin with the role ALL waits for it
	known := func() bool {
		pluginActions.lock.Lock()
		defer pluginActions.lock.Unlock()
		return pluginActions.known
	}
	if known() {
		t.Error("the plugin actions are known after a failed first read")
	}

	// a plugin that ships no action has none
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return map[string]uiplugins.Registration{"acme": acme}, nil
	})
	if got := get(); len(got) != 0 {
		t.Errorf("only core actions: %+v", got)
	}

	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return map[string]uiplugins.Registration{"acme": acme, "widgets": widgets, "gadgets": gadgets}, nil
	})
	want := []pluginAction{
		{Action: "PLUGIN_GADGETS_MANAGE", Plugins: []string{"gadgets"}},
		{Action: "PLUGIN_GADGETS_READ", Plugins: []string{"gadgets"}},
		{Action: "PLUGIN_WIDGETS_MANAGE", Plugins: []string{"widgets"}},
	}
	if got := get(); !reflect.DeepEqual(got, want) {
		t.Errorf("plugin actions: got %+v, want %+v", got, want)
	}

	// the registrations cannot be read anymore: the previous answer is kept
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return nil, errors.New("database unavailable")
	})
	if got := get(); !reflect.DeepEqual(got, want) {
		t.Errorf("after a failed read: got %+v, want %+v", got, want)
	}
	if !known() {
		t.Error("the plugin actions are no longer known after a failed read")
	}

	// an admin with the role ALL holds them, without waiting once known
	h := &APIHandler{}
	if got, want := h.allPluginActions(context.Background()), []string{"PLUGIN_GADGETS_MANAGE", "PLUGIN_GADGETS_READ", "PLUGIN_WIDGETS_MANAGE"}; !reflect.DeepEqual(got, want) {
		t.Errorf("allPluginActions: got %v, want %v", got, want)
	}
}

// GET /api/v1/plugins: each plugin with the verbs of its actions the admin
// holds, from an admin role or from a PacketFence action that grants them;
// of two plugins whose actions would be named the same, one is served
func TestPluginsOwnActions(t *testing.T) {
	const actions = `{"read": {"grantedBy": ["read system"]}, "manage": {}}`
	kitA := testManifestPlugin(t, "kit-a", widgetsManifest("kit-a", actions, `"read"`))
	kitB := testManifestPlugin(t, "kit_a", widgetsManifest("kit_a", actions, `"read"`))
	router := testRouter()
	saved := pluginAdminActions
	defer func() { pluginAdminActions = saved }()
	pluginAdminActions = func(ctx context.Context, roles []string) map[string]bool {
		held := map[string]bool{}
		for _, role := range roles {
			held[role] = true // the role of the test is the action it holds
		}
		return held
	}
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return map[string]uiplugins.Registration{"kit-a": kitA, "kit_a": kitB}, nil
	})
	get := func(roles string) []listedPlugin {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/plugins", nil)
		r.Header.Set("X-PacketFence-Admin-Roles", roles)
		router.ServeHTTP(w, r)
		body := struct {
			Items []listedPlugin `json:"items"`
		}{}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Items == nil {
			t.Fatalf("invalid answer %q: %v", w.Body, err)
		}
		return body.Items
	}
	for roles, want := range map[string][]string{
		"SYSTEM_READ":                             {"read"},
		"PLUGIN_KIT_A_READ":                       {"read"},
		"SYSTEM_READ,PLUGIN_KIT_A_MANAGE":         {"manage", "read"},
		"PLUGIN_KIT_A_READ,PLUGIN_GADGETS_MANAGE": {"read"},
	} {
		items := get(roles)
		if len(items) != 1 || items[0].ID != "kit-a" || !reflect.DeepEqual(items[0].Actions, want) {
			t.Errorf("%s: got %+v, want kit-a with %v", roles, items, want)
		}
	}
	// without its menu.can: not listed
	for _, roles := range []string{"NONE", "PLUGIN_KIT_A_MANAGE", "SYSTEM_UPDATE", "PLUGIN_KIT_READ"} {
		if items := get(roles); len(items) != 0 {
			t.Errorf("%s: got %+v, want no plugin", roles, items)
		}
	}
	// kit_a is not served at all: its proxy does not exist
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/plugin/kit_a/items", nil)
	r.Header.Set("X-PacketFence-Admin-Roles", "SYSTEM_READ")
	router.ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Errorf("kit_a: %d %s, want 404", w.Code, w.Body)
	}
}
