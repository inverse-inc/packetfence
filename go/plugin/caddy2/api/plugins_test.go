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
	router.GET("/api/v1/plugins", h.plugins)
	router.GET("/api/v1/plugins/admin_roles", h.pluginsAdminRoles)
	for _, method := range uiplugins.ProxyMethods {
		router.Handle(method, "/api/v1/plugin/:name/*path", h.pluginProxy)
	}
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

// pluginsAdminRoles aggregates roles from every installed plugin manifest's
// Can expressions, deduped. Platform operators grant these to admins via
// the admin-role editor, which merges with pf::constants::admin_roles.
func TestPluginsAdminRoles(t *testing.T) {
	seen := []pluginRequest{}
	acme := testPlugin(t, &seen)
	router := testRouter()
	saved := pluginAdminActions
	defer func() { pluginAdminActions = saved }()
	// The caller holds ADMIN_ROLES_READ; everything else denied.
	pluginAdminActions = func(ctx context.Context, roles []string) map[string]bool {
		if len(roles) == 1 && roles[0] == "role editor" {
			return map[string]bool{"ADMIN_ROLES_READ": true}
		}
		return map[string]bool{}
	}
	get := func(role string) (int, []pluginAdminRole) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/plugins/admin_roles", nil)
		if role != "" {
			r.Header.Set("X-PacketFence-Admin-Roles", role)
		}
		router.ServeHTTP(w, r)
		var body struct {
			Items  []pluginAdminRole `json:"items"`
			Status int               `json:"status"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body.Items
	}

	// No ADMIN_ROLES_READ → 403
	if code, _ := get(""); code != http.StatusForbidden {
		t.Errorf("unauth: want 403, got %d", code)
	}

	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return map[string]uiplugins.Registration{"acme": acme}, nil
	})
	// Happy path: acme plugin declares SYSLOG_READ + SYSLOG_CREATE +
	// SYSLOG_UPDATE via menu.can + api.can. Response shows source=acme
	// for each.
	code, items := get("role editor")
	if code != http.StatusOK {
		t.Fatalf("happy: want 200, got %d", code)
	}
	wantRoles := map[string]bool{"SYSLOG_READ": true, "SYSLOG_CREATE": true, "SYSLOG_UPDATE": true}
	gotRoles := map[string]bool{}
	for _, item := range items {
		if item.Source != "acme" {
			t.Errorf("source: want acme, got %q (role %q)", item.Source, item.Role)
		}
		gotRoles[item.Role] = true
	}
	for role := range wantRoles {
		if !gotRoles[role] {
			t.Errorf("missing role %q in items %+v", role, items)
		}
	}

	// Registrations load failure: items empty, 200 (admin UI must work).
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return nil, errors.New("database unavailable")
	})
	code, items = get("role editor")
	if code != http.StatusOK || len(items) != 0 {
		t.Errorf("db-fail: want 200 + empty, got %d + %+v", code, items)
	}

	// Empty registration set → items=[] not nil.
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return map[string]uiplugins.Registration{}, nil
	})
	code, items = get("role editor")
	if code != http.StatusOK {
		t.Errorf("empty: want 200, got %d", code)
	}
	if items == nil {
		t.Error("empty set should return non-nil items slice")
	}
}
