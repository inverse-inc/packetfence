package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inverse-inc/packetfence/go/api-frontend/aaa"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/inverse-inc/packetfence/go/uiplugins"
)

const bundleManifest = `{
  "manifestVersion": 1,
  "id": "kit",
  "title": {"en": "Kit"},
  "actions": {"read": {}},
  "menu": {"area": "status", "can": "read"},
  "template": "bundle",
  "bundle": {"hostApi": 1, "mounts": ["page"], "routes": [{"path": "/*", "can": "read"}]}
}`

// GET /api/v1/plugins/<name>/bundle.js: the code of the folder of the plugin,
// to the admins who satisfy menu.can
func TestPluginBundle(t *testing.T) {
	seen := []pluginRequest{}
	testPlugin(t, &seen) // a manifest plugin: no bundle
	installPlugin(t, "kit", bundleManifest, nil)
	saved := pluginAdminActions
	defer func() { pluginAdminActions = saved }()
	pluginAdminActions = func(ctx context.Context, roles []string) map[string]bool {
		if len(roles) == 1 && roles[0] == "reader" {
			return map[string]bool{"PLUGIN_KIT_READ": true}
		}
		return map[string]bool{}
	}
	dir := pluginsDir(t)
	code := []byte(`export default { hostApi: 1, mount () {} }`)

	router := testRouter()
	get := func(name, role string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/plugins/"+name+"/bundle.js", nil)
		r.Header.Set("X-PacketFence-Admin-Roles", role)
		router.ServeHTTP(w, r)
		return w
	}
	// its manifest says "bundle" and there is no code: not a plugin
	if w := get("kit", "reader"); w.Code != http.StatusNotFound {
		t.Errorf("no bundle.js: %d", w.Code)
	}
	os.WriteFile(filepath.Join(dir, "kit", uiplugins.BundleFileName), code, 0644)
	if w := get("kit", "reader"); w.Code != 200 || w.Body.String() != string(code) ||
		w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("bundle: %d %v %q", w.Code, w.Header(), w.Body)
	}
	if w := get("kit", "NONE"); w.Code != http.StatusForbidden {
		t.Errorf("bundle without menu.can: %d", w.Code)
	}
	if w := get("acme", "reader"); w.Code != http.StatusNotFound {
		t.Errorf("a manifest plugin has no bundle: %d", w.Code)
	}
	if w := get("other", "reader"); w.Code != http.StatusNotFound {
		t.Errorf("an unknown plugin: %d", w.Code)
	}
	// the code is the file as it is now
	changed := append(code, []byte("\n// changed")...)
	os.WriteFile(filepath.Join(dir, "kit", uiplugins.BundleFileName), changed, 0644)
	if w := get("kit", "reader"); w.Code != 200 || w.Body.String() != string(changed) {
		t.Errorf("a changed bundle: %d %q", w.Code, w.Body)
	}
}

// DELETE /api/v1/plugins/<name>/data: erases what a plugin stored, by name,
// installed or not
func TestPluginPurge(t *testing.T) {
	pluginsDir(t)
	router := testRouter()
	saved, savedDB := purgePluginData, pluginPurgeDB
	defer func() { purgePluginData, pluginPurgeDB = saved, savedDB }()
	pluginPurgeDB = func(*APIHandler, context.Context) *sql.DB { return &sql.DB{} }
	purged := []string{}
	complete := false
	purgePluginData = func(ctx context.Context, database *sql.DB, name string) (map[string]int64, bool, error) {
		purged = append(purged, name)
		return map[string]int64{"plugin_data": 3, "plugin_search": 1, "plugin_file": 0}, complete, nil
	}
	del := func(name string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/v1/plugins/"+name+"/data", nil))
		return w
	}
	// not everything in one call: said so, the call is made again
	if w := del("kit"); w.Code != 200 || !strings.Contains(w.Body.String(), `"plugin_data":3`) || !strings.Contains(w.Body.String(), `"complete":false`) {
		t.Errorf("purge, first call: %d %s", w.Code, w.Body)
	}
	complete = true
	if w := del("kit"); w.Code != 200 || !strings.Contains(w.Body.String(), `"complete":true`) {
		t.Errorf("purge, last call: %d %s", w.Code, w.Body)
	}
	for _, name := range []string{"Kit", "ki_t", "regular", "k%20t"} {
		if w := del(name); w.Code != http.StatusNotFound {
			t.Errorf("purge of %q: %d", name, w.Code)
		}
	}
	if len(purged) != 2 || purged[0] != "kit" {
		t.Errorf("purged %v", purged)
	}
	purgePluginData = func(context.Context, *sql.DB, string) (map[string]int64, bool, error) {
		return nil, false, errors.New("Error 1290: read-only at 10.0.0.1")
	}
	if w := del("kit"); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "10.0.0.1") {
		t.Errorf("failed purge: %d %s", w.Code, w.Body)
	}
	pluginPurgeDB = func(*APIHandler, context.Context) *sql.DB { return nil }
	if w := del("kit"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("no database: %d", w.Code)
	}
}

// the read-only state of the database is asked at most every pluginReadOnlyTTL
func TestPluginReadOnlyCache(t *testing.T) {
	saved := databaseReadOnly
	defer func() { databaseReadOnly = saved }()
	calls := 0
	databaseReadOnly = func(context.Context, *sql.DB) bool {
		calls++
		return true
	}
	c := &pluginReadOnlyCache{}
	db := func(context.Context) *sql.DB { return nil }
	for i := 0; i < 3; i++ {
		if !c.get(context.Background(), db) {
			t.Fatal("not read-only")
		}
	}
	if calls != 1 {
		t.Errorf("asked %d times, want 1", calls)
	}
	// expired: the known state is answered at once while one query, not
	// under the lock, refreshes it
	release := make(chan struct{})
	refreshed := make(chan struct{})
	databaseReadOnly = func(context.Context, *sql.DB) bool {
		<-release
		defer close(refreshed)
		return false
	}
	c.lock.Lock()
	c.expires = time.Now().Add(-time.Second)
	c.lock.Unlock()
	answered := make(chan bool)
	go func() { answered <- c.get(context.Background(), db) }()
	select {
	case readOnly := <-answered:
		if !readOnly {
			t.Error("not the known state while refreshing")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waited for the query")
	}
	close(release)
	<-refreshed
	for i := 0; i < 100 && c.get(context.Background(), db); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if c.get(context.Background(), db) {
		t.Error("not refreshed")
	}
	// no database handle: not read-only (the call fails on its own)
	if saved(context.Background(), nil) {
		t.Error("no database is read-only")
	}
}

// The session of an open WebSocket is checked again with the actions its
// roles give now: with the current configuration, not the one the request
// that opened it carries
func TestPluginSessionActions(t *testing.T) {
	backend := aaa.NewMemTokenBackend(time.Minute, time.Minute, []string{})
	backend.StoreTokenInfo("token", &aaa.TokenInfo{Username: "bob", AdminRoles: map[string]bool{"Kit readers": true}})
	aaa.SetSessionBackend(backend)
	saved := pluginSessionRoleActions
	defer func() { pluginSessionRoleActions = saved }()
	var seen context.Context
	pluginSessionRoleActions = func(session *aaa.TokenInfo, ctx context.Context) map[string]bool {
		seen = ctx
		return map[string]bool{"PLUGIN_KIT_READ": session.AdminRoles["Kit readers"]}
	}
	// what configstore sets on a request: the configuration at that time
	opened := pfconfigdriver.NewContext(context.Background())
	// the configuration changes while the WebSocket is open
	type changed struct{}
	pfconfigdriver.AddStruct(context.Background(), "TestPluginSessionActions", &changed{})
	if pfconfigdriver.GetConfigFromContext(opened, "TestPluginSessionActions") != nil {
		t.Fatal("the context of the request sees the configuration change")
	}
	actions, ok := pluginSessionActions(opened, "token", "bob")
	if !ok || !actions["PLUGIN_KIT_READ"] {
		t.Errorf("the actions of the session: %v %v", actions, ok)
	}
	if seen == nil || pfconfigdriver.GetConfigFromContext(seen, "TestPluginSessionActions") == nil {
		t.Error("the actions are computed with the configuration of the request that opened the WebSocket")
	}
	if _, ok := pluginSessionActions(opened, "token", "alice"); ok {
		t.Error("the session of another admin")
	}
	if _, ok := pluginSessionActions(opened, "another", "bob"); ok {
		t.Error("a session that is over")
	}
}
