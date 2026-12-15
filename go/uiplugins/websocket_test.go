package uiplugins

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// a bundle plugin service accepting WebSockets on /echo when its manifest
// declares bundle.websockets: it echoes the messages, after the headers it got
func webSocketPlugin(t *testing.T, id string, webSockets bool, seen *[]http.Header, lock *sync.Mutex) *httptest.Server {
	manifest := strings.Replace(bundleManifest, `"id": "kit"`, `"id": "`+id+`"`, 1)
	if webSockets {
		manifest = strings.Replace(manifest, `"timeout": 2,`, `"timeout": 1, "websockets": true,`, 1)
	}
	// a WebSocket is a GET: the route of its path says which own action it needs
	// and what its messages may do: /term/* takes every method, it writes
	manifest = strings.Replace(manifest, `"routes": [`, `"routes": [{"methods": ["GET"], "path": "/admin/*", "can": "write"}, {"path": "/term/*", "can": "read"},`, 1)
	if !strings.Contains(manifest, `"/admin/*"`) || webSockets != strings.Contains(manifest, `"websockets": true`) {
		t.Fatalf("the manifest of the test was not changed: %s", manifest)
	}
	upgrader := websocket.Upgrader{}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == ManifestPath {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(manifest))
			return
		}
		lock.Lock()
		*seen = append(*seen, r.Header.Clone())
		lock.Unlock()
		if r.URL.Path == "/page" {
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<script>alert(1)</script>"))
			return
		}
		if r.URL.Path == "/hang" {
			// no answer to the request that opens the WebSocket
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return
		}
		conn, err := upgrader.Upgrade(w, r, http.Header{"Set-Cookie": {"token=attacker"}, "X-Plugin": {"1"}})
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			kind, message, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := conn.WriteMessage(kind, append([]byte("echo "), message...)); err != nil {
				return
			}
		}
	}))
}

func TestWebSocketProxy(t *testing.T) {
	withBundles(t, "kit", "kat")
	withSystemInitKey(t, "test init key")
	seen := []http.Header{}
	var lock sync.Mutex
	kit := webSocketPlugin(t, "kit", true, &seen, &lock)
	defer kit.Close()
	kat := webSocketPlugin(t, "kat", false, &seen, &lock)
	defer kat.Close()
	f := NewFetcher(nil)
	pf := httptest.NewServer(http.HandlerFunc(router(f, map[string]Registration{
		"kit": registrationOf(t, "kit", kit),
		"kat": registrationOf(t, "kat", kat),
	})))
	defer pf.Close()
	wsURL := "ws" + strings.TrimPrefix(pf.URL, "http")
	dial := func(path, origin, actions string) (*websocket.Conn, *http.Response, error) {
		h := http.Header{}
		if origin != "" {
			h.Set("Origin", origin)
		}
		h.Set("Cookie", "token=admin-token")
		// api-aaa passes the token of the cookie as Authorization
		h.Set("Authorization", "Bearer admin-token")
		h.Set("X-PacketFence-Username", "admin")
		h.Set("X-Test-Actions", actions)
		return websocket.DefaultDialer.Dial(wsURL+path, h)
	}

	conn, resp, err := dial("/api/v1/plugin/kit/echo?tail=10", pf.URL, "PLUGIN_KIT_READ")
	if err != nil {
		t.Fatalf("WebSocket refused: %s %v", err, resp)
	}
	if resp.Header.Get("Set-Cookie") != "" || resp.Header.Get("X-Plugin") != "" {
		t.Errorf("headers of the plugin passed: %v", resp.Header)
	}
	// longer than bundle.timeout: a WebSocket has none
	time.Sleep(1500 * time.Millisecond)
	if err := conn.WriteMessage(websocket.TextMessage, []byte("ls")); err != nil {
		t.Fatal(err)
	}
	if _, message, err := conn.ReadMessage(); err != nil || string(message) != "echo ls" {
		t.Errorf("echo: %q %v", message, err)
	}
	conn.Close()
	lock.Lock()
	got := seen[len(seen)-1]
	lock.Unlock()
	if got.Get("Cookie") != "" || got.Get("Authorization") != "" || got.Get(AdminTokenHeader) != "" || got.Get(UsernameHeader) != "admin" || got.Get(SignatureHeader) == "" || got.Get(ActionsHeader) != "PLUGIN_KIT_READ" {
		t.Errorf("headers the plugin got: %v", got)
	}

	for _, c := range []struct {
		name, path, origin, actions string
		status                      int
	}{
		{"no Origin", "/api/v1/plugin/kit/echo", "", "PLUGIN_KIT_READ", http.StatusForbidden},
		{"another origin", "/api/v1/plugin/kit/echo", "https://evil.example", "PLUGIN_KIT_READ", http.StatusForbidden},
		{"the host over another scheme", "/api/v1/plugin/kit/echo", "https" + strings.TrimPrefix(pf.URL, "http"), "PLUGIN_KIT_READ", http.StatusForbidden},
		{"the plugin does not answer", "/api/v1/plugin/kit/hang", pf.URL, "PLUGIN_KIT_READ", http.StatusBadGateway},
		{"no own action", "/api/v1/plugin/kit/echo", pf.URL, "", http.StatusForbidden},
		{"a route needing another own action", "/api/v1/plugin/kit/admin/echo", pf.URL, "PLUGIN_KIT_READ", http.StatusForbidden},
		{"no bundle.websockets", "/api/v1/plugin/kat/echo", pf.URL, "PLUGIN_KIT_READ", http.StatusBadRequest},
		{"not upgraded", "/api/v1/plugin/kit/page", pf.URL, "PLUGIN_KIT_READ", http.StatusOK},
	} {
		conn, resp, err := dial(c.path, c.origin, c.actions)
		if err == nil {
			conn.Close()
			t.Errorf("%s: WebSocket accepted", c.name)
			continue
		}
		if resp == nil || resp.StatusCode != c.status {
			t.Errorf("%s: %v, want %d", c.name, resp, c.status)
			continue
		}
		// a page the plugin answers instead is never rendered on the origin
		if c.status == http.StatusOK && resp.Header.Get("Content-Disposition") != "attachment" {
			t.Errorf("%s: answered as %v", c.name, resp.Header)
		}
	}
}

func TestWebSocketManifest(t *testing.T) {
	m, err := ParseManifest([]byte(strings.Replace(bundleManifest, `"timeout": 2,`, `"timeout": 2, "websockets": true,`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(DefaultCatalog, "kit"); err != nil || !m.Bundle.WebSockets {
		t.Errorf("bundle.websockets: %v %+v", err, m.Bundle)
	}
}

// SameOrigin: the scheme and the host the admin reached PacketFence with,
// not a host a header of the client names
func TestSameOrigin(t *testing.T) {
	for _, c := range []struct {
		name, origin  string
		header        http.Header
		tls, expected bool
	}{
		{"the origin", "http://pf.example:1443", nil, false, true},
		{"the origin, in another case", "HTTP://PF.example:1443", nil, false, true},
		{"over TLS", "https://pf.example:1443", nil, true, true},
		{"behind a proxy that ends TLS", "https://pf.example:1443", http.Header{"X-Forwarded-Proto": {"https"}}, false, true},
		{"a page loaded without TLS", "http://pf.example:1443", nil, true, false},
		{"a page loaded without TLS, behind a proxy", "http://pf.example:1443", http.Header{"X-Forwarded-Proto": {"https"}}, false, false},
		{"TLS that was not", "https://pf.example:1443", nil, false, false},
		{"another port", "http://pf.example", nil, false, false},
		{"another host", "http://evil.example:1443", nil, false, false},
		{"a host the client names", "http://evil.example", http.Header{"X-Forwarded-Host": {"evil.example"}}, false, false},
		{"no origin", "", nil, false, false},
		{"null", "null", nil, false, false},
	} {
		r := httptest.NewRequest("GET", "http://pf.example:1443/api/v1/plugin/kit/echo", nil)
		for name, values := range c.header {
			r.Header[name] = values
		}
		if c.origin != "" {
			r.Header.Set("Origin", c.origin)
		}
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		if got := SameOrigin(r); got != c.expected {
			t.Errorf("%s: SameOrigin %v, want %v", c.name, got, c.expected)
		}
	}
}

// An open WebSocket does not outlive what it was opened with: the session of
// the admin, the can of its route, a database that can be written, its
// longest duration. And there are only so many of them.
func TestWebSocketLimits(t *testing.T) {
	withBundles(t, "kit")
	withSystemInitKey(t, "test init key")
	seen := []http.Header{}
	var lock sync.Mutex
	kit := webSocketPlugin(t, "kit", true, &seen, &lock)
	defer kit.Close()
	// what api-aaa and the database would say, changed by the test
	var state sync.Mutex
	session, actions, readOnly := true, "PLUGIN_KIT_READ", false
	set := func(change func()) {
		state.Lock()
		defer state.Unlock()
		change()
	}
	f := NewFetcher(nil)
	recheck := 50 * time.Millisecond
	limit := func(limits WebSocketLimits) {
		limits.Recheck = recheck
		f.lock.Lock()
		f.WebSockets = limits
		f.lock.Unlock()
	}
	limit(WebSocketLimits{})
	registration := registrationOf(t, "kit", kit)
	pf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, _ := ProxyPath(r, "kit")
		current := func(context.Context) (map[string]bool, bool) {
			state.Lock()
			defer state.Unlock()
			return actionsOf(actions), session
		}
		held, _ := current(nil)
		identity := Identity{Username: r.Header.Get("X-Test-Username"), Actions: held, Recheck: current}
		f.Proxy(w, r, registration, path, identity, func(context.Context) bool {
			state.Lock()
			defer state.Unlock()
			return readOnly
		})
	}))
	defer pf.Close()
	dial := func(path, username string) (*websocket.Conn, *http.Response, error) {
		return websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(pf.URL, "http")+"/api/v1/plugin/kit"+path,
			http.Header{"Origin": {pf.URL}, "X-Test-Username": {username}})
	}
	open := func(path string) *websocket.Conn {
		t.Helper()
		conn, resp, err := dial(path, "admin")
		if err != nil {
			t.Fatalf("WebSocket on %s refused: %s %v", path, err, resp)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	// is the WebSocket still open after a few checks, or closed by then
	alive := func(conn *websocket.Conn) bool {
		t.Helper()
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		if err := conn.WriteMessage(websocket.TextMessage, []byte("ping")); err != nil {
			return false
		}
		_, message, err := conn.ReadMessage()
		return err == nil && string(message) == "echo ping"
	}
	closed := func(conn *websocket.Conn) bool {
		t.Helper()
		conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, _, err := conn.ReadMessage()
		var timeout net.Error
		return err != nil && !(errors.As(err, &timeout) && timeout.Timeout())
	}
	// every WebSocket is closed and counted out
	none := func() {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			f.lock.Lock()
			count, byAdmin := f.webSockets, len(f.webSocketsOf)
			f.lock.Unlock()
			if count == 0 && byAdmin == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%d WebSockets still counted (%d admins)", count, byAdmin)
			}
		}
	}

	// checked again and again: it stays open as long as nothing changes
	conn := open("/echo")
	time.Sleep(4 * recheck)
	if !alive(conn) {
		t.Fatal("the WebSocket was closed while its session goes on")
	}
	// the session is over (a logout, an expired token)
	set(func() { session = false })
	if !closed(conn) {
		t.Error("the WebSocket outlives its session")
	}
	set(func() { session = true })
	none()

	// the admin role lost the action of the route
	conn = open("/echo")
	set(func() { actions = "" })
	if !closed(conn) {
		t.Error("the WebSocket outlives the action of its route")
	}
	set(func() { actions = "PLUGIN_KIT_READ" })
	none()

	// the database becomes read-only: a route that takes writes is closed,
	// and not opened; one for GET only stays
	reads, writes := open("/echo"), open("/term/1")
	set(func() { readOnly = true })
	if !closed(writes) {
		t.Error("the WebSocket of a route that takes writes stays open on a read-only database")
	}
	if !alive(reads) {
		t.Error("the WebSocket of a GET route was closed on a read-only database")
	}
	if conn, resp, err := dial("/term/1", "admin"); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		if err == nil {
			conn.Close()
		}
		t.Errorf("a WebSocket on a route that takes writes, read-only database: %v %v, want 403", resp, err)
	}
	// the same route by another reading of its path: the router of the
	// plugin may give it to the handler of /term/*
	for _, path := range []string{"/TERM/1", "/term;x/1", "/term%5C1", "/term"} {
		if conn, resp, err := dial(path, "admin"); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			if err == nil {
				conn.Close()
			}
			t.Errorf("a WebSocket on %s, read-only database: %v %v, want 403", path, resp, err)
		}
	}
	set(func() { readOnly = false })
	reads.Close()
	none()

	// nobody is identified (a path open without a login): no session to
	// check again, no admin to count it for
	if conn, resp, err := dial("/echo", ""); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		if err == nil {
			conn.Close()
		}
		t.Errorf("a WebSocket without an admin: %v %v, want 403", resp, err)
	}
	none()

	// its longest duration
	limit(WebSocketLimits{Duration: 300 * time.Millisecond})
	conn = open("/echo")
	if !closed(conn) {
		t.Error("the WebSocket lasts longer than its longest duration")
	}
	none()

	// so many for an admin, so many in all
	limit(WebSocketLimits{PerAdmin: 2, Max: 3})
	first, second := open("/echo"), open("/echo")
	refused := func(name, username string) {
		t.Helper()
		conn, resp, err := dial("/echo", username)
		if err == nil {
			conn.Close()
			t.Errorf("%s: accepted", name)
		} else if resp == nil || resp.StatusCode != http.StatusTooManyRequests {
			t.Errorf("%s: %v %v, want 429", name, resp, err)
		}
	}
	refused("a third WebSocket of the admin", "admin")
	other, _, err := dial("/echo", "other")
	if err != nil {
		t.Fatalf("the WebSocket of another admin: %v", err)
	}
	defer other.Close()
	refused("a fourth WebSocket in all", "another")
	// one is closed: there is room again
	first.Close()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		conn, _, err := dial("/echo", "admin")
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no room after a WebSocket was closed: %v", err)
		}
	}
	if !alive(second) {
		t.Error("the other WebSocket of the admin was closed")
	}
	second.Close()
	other.Close()
	none()
}

// what was checked to open a WebSocket is checked again with the plugin as it
// is now: one whose folder is gone, or whose manifest is refused, is closed
func TestWebSocketOverWhenPluginRemoved(t *testing.T) {
	dir := withBundles(t, "kit")
	seen := []http.Header{}
	var lock sync.Mutex
	kit := webSocketPlugin(t, "kit", true, &seen, &lock)
	defer kit.Close()
	l := newLogs()
	f := l.fetcher()
	registration := registrationOf(t, "kit", kit)
	manifest := f.Manifest(context.Background(), registration)
	if manifest == nil {
		t.Fatal("no manifest")
	}
	identity := Identity{Username: "admin", Actions: map[string]bool{"PLUGIN_KIT_READ": true, "PLUGIN_KIT_WRITE": true}}
	over := func() string {
		return f.webSocketOver(context.Background(), registration, manifest, "/term/1", identity, func(context.Context) bool { return false })
	}
	if why := over(); why != "" {
		t.Fatalf("installed: closed: %s", why)
	}
	// reached elsewhere now: the open one goes to the previous address
	writePluginFile(t, "kit", DescriptorFileName, []byte("host=127.0.0.1\nport=1\n"))
	if over() == "" {
		t.Error("another address: kept open")
	}
	installPlugin(t, "kit", kit, "")
	if why := over(); why != "" {
		t.Errorf("same address again: closed: %s", why)
	}
	writePluginFile(t, "kit", ManifestFileName, []byte(`{"manifestVersion": 1, "id": "kit"}`))
	if over() == "" {
		t.Error("refused manifest: kept open")
	}
	l.takeErrors()
	if err := os.RemoveAll(filepath.Join(dir, "kit")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if over() == "" {
			t.Error("folder removed: kept open")
		}
	}
	if errors := l.takeErrors(); len(errors) != 0 {
		t.Errorf("folder removed: logged %q", errors)
	}
}

// the transports of the plugins that are gone are released
func TestTransportsReleased(t *testing.T) {
	dir := pluginsDir(t)
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	installPlugin(t, "acme", server, pluginManifest)
	f := NewFetcher(nil)
	has := func() bool {
		transportsLock.Lock()
		defer transportsLock.Unlock()
		_, found := transports["acme"]
		return found
	}
	transportFor("acme")
	f.Registrations(context.Background())
	if !has() {
		t.Error("installed: no transport kept")
	}
	// a folder that is refused keeps it: the plugin may be repaired
	writePluginFile(t, "acme", DescriptorFileName, []byte("host=\n"))
	f.Registrations(context.Background())
	if !has() {
		t.Error("refused plugin.conf: transport released")
	}
	if err := os.RemoveAll(filepath.Join(dir, "acme")); err != nil {
		t.Fatal(err)
	}
	f.Registrations(context.Background())
	if has() {
		t.Error("folder removed: transport kept")
	}
}
