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
	"os"
	"path/filepath"
	"reflect"
	"sync"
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

// pluginsDir is uiplugins.PluginsConfDir for a test: a temporary directory,
// the same for the whole test
func pluginsDir(t *testing.T) string {
	t.Helper()
	if dir, found := testDirs.Load(t); found {
		return dir.(string)
	}
	dir := t.TempDir()
	saved := uiplugins.PluginsConfDir
	uiplugins.PluginsConfDir = dir
	testDirs.Store(t, dir)
	t.Cleanup(func() {
		uiplugins.PluginsConfDir = saved
		testDirs.Delete(t)
	})
	return dir
}

var testDirs sync.Map

// installPlugin writes the folder of a plugin: where its service is reached
// and its manifest
func installPlugin(t *testing.T, name, manifest string, server *httptest.Server) {
	t.Helper()
	dir := filepath.Join(pluginsDir(t), name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	host, port := "127.0.0.1", "1"
	if server != nil {
		host, port, _ = net.SplitHostPort(server.Listener.Addr().String())
	}
	for file, content := range map[string]string{
		uiplugins.DescriptorFileName: "host=" + host + "\nport=" + port + "\n",
		uiplugins.ManifestFileName:   manifest,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

// the plugin acme, installed: its service echoes every request
func testPlugin(t *testing.T, seen *[]pluginRequest) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*seen = append(*seen, pluginRequest{r.Method, r.URL.Path, r.URL.RawQuery, string(b), r.Header.Clone()})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Plugin", "acme")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(server.Close)
	installPlugin(t, "acme", pluginManifest, server)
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
	dir := pluginsDir(t)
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

	// no plugin: an empty list, the UI works without plugins
	if items := get(); len(items) != 0 {
		t.Errorf("expected no plugin, got %+v", items)
	}
	testPlugin(t, &seen)
	if items := get(); len(items) != 1 || items[0].ID != "acme" {
		t.Errorf("expected the acme plugin, got %+v", items)
	}
	// an admin without its menu.can does not get its manifest
	role = "NONE"
	if items := get(); len(items) != 0 {
		t.Errorf("expected no plugin without read syslog, got %+v", items)
	}
	role = "syslog reader"

	// its folder is removed: gone at once
	if err := os.RemoveAll(filepath.Join(dir, "acme")); err != nil {
		t.Fatal(err)
	}
	if items := get(); len(items) != 0 {
		t.Errorf("expected no plugin, got %+v", items)
	}
}

func TestPluginProxyLookup(t *testing.T) {
	seen := []pluginRequest{}
	testPlugin(t, &seen)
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
	for target, code := range map[string]int{"/api/v1/plugin/acme/items": 201, "/api/v1/plugin/unknown/items": 404, "/api/v1/plugin/ac_me/items": 404} {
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

func TestSQLDBAccess(t *testing.T) {
	saved := sqlDBFromConfig
	defer func() { sqlDBFromConfig = saved }()
	sqlDBFromConfig = func(ctx context.Context, _ ...string) (*sql.DB, error) {
		return nil, errors.New("no database in this test")
	}
	database := locationlogHandler(t, &locationlogDriver{switchIPs: map[string]string{"00:11:22:33:44:55": "10.1.2.3"}}).db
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
			h.sqlDB(context.Background())
		}()
	}
	wg.Wait()
	if got := h.switchIPsForMacs(context.Background(), []string{"00:11:22:33:44:55"}); got["00:11:22:33:44:55"] != "10.1.2.3" {
		t.Errorf("unexpected switch IPs %v", got)
	}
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
	pluginsDir(t)
	router := testRouter()
	savedCore := pluginCoreActions
	pluginCoreActions = func(context.Context) map[string]bool {
		return map[string]bool{"SYSLOG_READ": true, "SYSLOG_CREATE": true, "SYSLOG_UPDATE": true, "SYSTEM_READ": true}
	}
	t.Cleanup(func() { pluginCoreActions = savedCore })
	forget := func() {
		pluginActionsLock.Lock()
		pluginActionsExpire, pluginActionsKnown, pluginActionsKept = time.Time{}, false, nil
		pluginActionsLock.Unlock()
	}
	forget()
	t.Cleanup(forget)
	get := func() []pluginAction {
		t.Helper()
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

	// no plugin
	if got := get(); len(got) != 0 {
		t.Errorf("without plugins: %+v", got)
	}
	// a plugin that ships no action has none (only core actions: SYSLOG_*)
	seen := []pluginRequest{}
	testPlugin(t, &seen)
	if got := get(); len(got) != 0 {
		t.Errorf("only core actions: %+v", got)
	}

	// kept for a few seconds: a plugin installed meanwhile shows after it
	installPlugin(t, "gadgets", widgetsManifest("gadgets", `{"read": {}}`, `"read"`), nil)
	if got := get(); len(got) != 0 {
		t.Errorf("within the time the actions are kept: %+v", got)
	}
	forget()
	installPlugin(t, "gadgets", widgetsManifest("gadgets", `{"read": {"grantedBy": ["read system"]}, "manage": {}}`, `{"some": ["read", "read widgets"]}`), nil)
	installPlugin(t, "widgets", widgetsManifest("widgets", `{"manage": {}}`, `"manage"`), nil)
	// a plugin whose manifest is refused ships none
	installPlugin(t, "broken", `{"manifestVersion": 1, "id": "broken", "actions": {"read": {}}}`, nil)
	want := []pluginAction{
		{Action: "PLUGIN_GADGETS_MANAGE", Plugins: []string{"gadgets"}},
		{Action: "PLUGIN_GADGETS_READ", Plugins: []string{"gadgets"}},
		{Action: "PLUGIN_WIDGETS_MANAGE", Plugins: []string{"widgets"}},
	}
	if got := get(); !reflect.DeepEqual(got, want) {
		t.Errorf("plugin actions: got %+v, want %+v", got, want)
	}

	// an admin with the role ALL holds them
	h := &APIHandler{}
	if got, want := h.allPluginActions(context.Background()), []string{"PLUGIN_GADGETS_MANAGE", "PLUGIN_GADGETS_READ", "PLUGIN_WIDGETS_MANAGE"}; !reflect.DeepEqual(got, want) {
		t.Errorf("allPluginActions: got %v, want %v", got, want)
	}
}

// GET /api/v1/plugins: each plugin with the verbs of its actions the admin
// holds, from an admin role or from a PacketFence action that grants them. A
// folder with a "_" in its name is not a plugin: its actions would be named
// as the ones of the plugin with a "-" there
func TestPluginsOwnActions(t *testing.T) {
	const actions = `{"read": {"grantedBy": ["read system"]}, "manage": {}}`
	installPlugin(t, "kit-a", widgetsManifest("kit-a", actions, `"read"`), nil)
	installPlugin(t, "kit_a", widgetsManifest("kit_a", actions, `"read"`), nil)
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

// while one request reads the actions of the plugins again, the others are
// not held: they get the previous ones
func TestPluginActionsRefreshDoesNotBlock(t *testing.T) {
	pluginsDir(t)
	installPlugin(t, "widgets", widgetsManifest("widgets", `{"manage": {}}`, `"manage"`), nil)
	savedCore := pluginCoreActions
	reset := func() {
		pluginActionsLock.Lock()
		pluginActionsExpire, pluginActionsKnown, pluginActionsKept, pluginActionsRefreshing = time.Time{}, false, nil, false
		pluginActionsLock.Unlock()
	}
	reset()
	defer func() { pluginCoreActions = savedCore; reset() }()
	slow, entered := make(chan struct{}), make(chan struct{}, 1)
	pluginCoreActions = func(context.Context) map[string]bool { return map[string]bool{} }
	if got := computePluginActions(context.Background()); len(got) != 1 {
		t.Fatalf("first read: %v", got)
	}
	// the actions are over, and reading them again hangs
	pluginActionsLock.Lock()
	pluginActionsExpire = time.Time{}
	pluginActionsLock.Unlock()
	pluginCoreActions = func(context.Context) map[string]bool {
		entered <- struct{}{}
		<-slow
		return map[string]bool{}
	}
	done := make(chan int, 1)
	go func() { done <- len(computePluginActions(context.Background())) }()
	<-entered
	answered := make(chan int, 1)
	go func() { answered <- len(computePluginActions(context.Background())) }()
	select {
	case n := <-answered:
		if n != 1 {
			t.Errorf("during a refresh: %d actions, want the previous one", n)
		}
	case <-time.After(2 * time.Second):
		t.Error("a request was held by the refresh of another one")
	}
	close(slow)
	if n := <-done; n != 1 {
		t.Errorf("the refresh: %d actions", n)
	}
}
