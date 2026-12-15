package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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

// GET /api/v1/plugins/<name>/bundle.js: the code of the package, to the
// admins who satisfy menu.can, only when it matches its sha256
func TestPluginBundle(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(bundleManifest))
	}))
	defer server.Close()
	host, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	seen := []pluginRequest{}
	acme := testPlugin(t, &seen) // a manifest plugin: no bundle
	withRegistrations(t, func(context.Context, *sql.DB) (map[string]uiplugins.Registration, error) {
		return map[string]uiplugins.Registration{"kit": {Name: "kit", Host: host, Port: p}, "acme": acme}, nil
	})
	saved := pluginAdminActions
	defer func() { pluginAdminActions = saved }()
	pluginAdminActions = func(ctx context.Context, roles []string) map[string]bool {
		if len(roles) == 1 && roles[0] == "reader" {
			return map[string]bool{"PLUGIN_KIT_READ": true}
		}
		return map[string]bool{}
	}

	dir := t.TempDir()
	savedDir := uiplugins.PluginsConfDir
	uiplugins.PluginsConfDir = dir
	defer func() { uiplugins.PluginsConfDir = savedDir }()
	code := []byte(`export default { hostApi: 1, mount () {} }`)
	sum := sha256.Sum256(code)
	os.MkdirAll(filepath.Join(dir, "kit"), 0755)
	os.WriteFile(filepath.Join(dir, "kit", uiplugins.BundleFileName), code, 0644)
	os.WriteFile(filepath.Join(dir, "kit", uiplugins.DescriptorFileName), []byte("[bundle]\nsha256="+hex.EncodeToString(sum[:])+"\n"), 0644)

	router := testRouter()
	get := func(name, role string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/plugins/"+name+"/bundle.js", nil)
		r.Header.Set("X-PacketFence-Admin-Roles", role)
		router.ServeHTTP(w, r)
		return w
	}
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
	os.WriteFile(filepath.Join(dir, "kit", uiplugins.BundleFileName), append(code, []byte("alert(1)")...), 0644)
	if w := get("kit", "reader"); w.Code != http.StatusNotFound {
		t.Errorf("a changed bundle is served: %d", w.Code)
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
