package uiplugins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// what a Fetcher logs, by level
type logs struct {
	lock          sync.Mutex
	errors, infos []string
	errorf, infof func(ctx context.Context, msg string)
}

func newLogs() *logs {
	l := &logs{}
	l.errorf = func(ctx context.Context, msg string) {
		l.lock.Lock()
		defer l.lock.Unlock()
		l.errors = append(l.errors, msg)
	}
	l.infof = func(ctx context.Context, msg string) {
		l.lock.Lock()
		defer l.lock.Unlock()
		l.infos = append(l.infos, msg)
	}
	return l
}

func (l *logs) fetcher() *Fetcher {
	f := NewFetcher(nil)
	f.LogError, f.LogInfo = l.errorf, l.infof
	return f
}

// the errors logged since the last call
func (l *logs) takeErrors() []string {
	l.lock.Lock()
	defer l.lock.Unlock()
	errors := l.errors
	l.errors = nil
	return errors
}

func (l *logs) takeInfos() []string {
	l.lock.Lock()
	defer l.lock.Unlock()
	infos := l.infos
	l.infos = nil
	return infos
}

// one error, with each of the texts
func expectError(t *testing.T, step string, got []string, texts ...string) {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("%s: expected one error logged, got %d: %q", step, len(got), got)
	}
	for _, text := range texts {
		if !strings.Contains(got[0], text) {
			t.Errorf("%s: %q is not in the error logged: %s", step, text, got[0])
		}
	}
	t.Logf("%s: %s", step, got[0])
}

// A plugin that is not available is logged as an error with its name, the
// reason and what to look at, whatever needs it (the list of the plugins or a
// call to its API): once, not at each request, again when the reason changes,
// and once more when it is available.
func TestPluginNotAvailableIsLogged(t *testing.T) {
	savedPlain, savedDir := plainHTTP, PluginsConfDir
	defer func() { PluginsConfDir = savedDir }()
	PluginsConfDir = t.TempDir()
	ctx := context.Background()

	// a certificate that is not trusted: the file to look at
	tlsServer := httptest.NewTLSServer(pluginHandler(&[]pluginRequest{}))
	defer tlsServer.Close()
	plainHTTP = func(string) bool { return false }
	l := newLogs()
	f := l.fetcher()
	f.Plugins(ctx, map[string]Registration{"acme": registrationOf(t, "acme", tlsServer)})
	expectError(t, "certificate not trusted", l.takeErrors(), `UI plugin "acme" is not available`, "x509", filepath.Join(PluginsConfDir, "acme", CAFileName))
	// restored before a fetch in the background can read it
	plainHTTP = savedPlain

	// nothing listens
	l = newLogs()
	f = l.fetcher()
	down := Registration{Name: "down", Host: "127.0.0.1", Port: 1}
	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		f.Proxy(w, httptest.NewRequest("GET", "/api/v1/plugin/down/items", nil), down, "/items", Identity{}, nil)
		if w.Code != http.StatusBadGateway {
			t.Fatalf("down: got %d", w.Code)
		}
		if strings.Contains(w.Body.String(), "127.0.0.1") {
			t.Errorf("the reason is answered to the client: %s", w.Body)
		}
	}
	f.Plugins(ctx, map[string]Registration{"down": down})
	expectError(t, "service down, 4 requests", l.takeErrors(), `UI plugin "down" is not available`, "127.0.0.1:1", "is the service of the plugin running?")

	// a registration that is refused
	f.Plugins(ctx, map[string]Registration{"bad": {Name: "bad", Host: "", Port: 1}})
	expectError(t, "registration refused", l.takeErrors(), `UI plugin "bad" is not available`)

	// a manifest that is refused, then repaired
	var lock sync.Mutex
	manifest := `{"manifestVersion": 1, "id": "acme"}`
	var calls int32
	server := pluginServer(t, &calls, func(w http.ResponseWriter) {
		lock.Lock()
		defer lock.Unlock()
		w.Write([]byte(manifest))
	})
	l = newLogs()
	f = l.fetcher()
	f.TTL = time.Millisecond
	acme := map[string]Registration{"acme": registrationFor(t, "acme", server)}
	f.Plugins(ctx, acme)
	f.Plugins(ctx, acme)
	expectError(t, "manifest refused", l.takeErrors(), `UI plugin "acme" is not available`, "the manifest of http://", "is refused")
	if infos := l.takeInfos(); len(infos) != 0 {
		t.Errorf("manifest refused: %q", infos)
	}
	lock.Lock()
	manifest = valid
	lock.Unlock()
	available := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline) && !available; time.Sleep(20 * time.Millisecond) {
		available = len(f.Plugins(ctx, acme)) == 1
	}
	infos := l.takeInfos()
	if !available || len(infos) != 1 || infos[0] != `UI plugin "acme" is available` {
		t.Errorf("manifest repaired: available %v, logged %q", available, infos)
	}
	f.Plugins(ctx, acme)
	if infos, errors := l.takeInfos(), l.takeErrors(); len(infos) != 0 || len(errors) != 0 {
		t.Errorf("available: logged again %q %q", infos, errors)
	}

	// a bundle plugin: each thing missing in its folder is named, as it changes
	seen := []pluginRequest{}
	bundle := httptest.NewServer(bundleHandler(&seen, &lock))
	defer bundle.Close()
	kit := map[string]Registration{"kit": registrationOf(t, "kit", bundle)}
	l = newLogs()
	f = l.fetcher()
	dir := filepath.Join(PluginsConfDir, "kit")
	descriptor := filepath.Join(dir, DescriptorFileName)
	f.Plugins(ctx, kit)
	expectError(t, "bundle: no folder", l.takeErrors(), `UI plugin "kit" is not available`, "no folder "+dir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	f.Plugins(ctx, kit)
	expectError(t, "bundle: no descriptor", l.takeErrors(), "no "+descriptor)
	if err := os.WriteFile(descriptor, []byte("[bundle]\n"), 0644); err != nil {
		t.Fatal(err)
	}
	f.Plugins(ctx, kit)
	expectError(t, "bundle: no sha256", l.takeErrors(), "no sha256 in the [bundle] section of "+descriptor)
	if err := os.WriteFile(descriptor, []byte("[bundle]\nsha256=00\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if plugins := f.Plugins(ctx, kit); len(plugins) != 1 {
		t.Errorf("bundle: descriptor written: %v", plugins)
	}
	if infos := l.takeInfos(); len(infos) != 1 || infos[0] != `UI plugin "kit" is available` {
		t.Errorf("bundle: descriptor written: logged %q", infos)
	}
	// its code: the file and both SHA-256
	if _, err := BundleCode("kit"); err == nil || !strings.Contains(err.Error(), "no "+filepath.Join(dir, BundleFileName)) {
		t.Errorf("bundle: no code: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, BundleFileName), []byte("export default {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := BundleCode("kit")
	if err == nil || !strings.Contains(err.Error(), filepath.Join(dir, BundleFileName)) || !strings.Contains(err.Error(), descriptor+" names 00") {
		t.Errorf("bundle: another code: %v", err)
	}
	t.Logf("bundle: another code: %v", err)
}

// Every plugin needs its folder on this server, even one with no file in it:
// without it the plugin is not listed, its API answers 502 and its service is
// not contacted, and the logs say which folder is missing. Putting the folder
// in place makes it available, removing it turns it off at once.
func TestPluginNeedsItsFolder(t *testing.T) {
	requireFolders(t)
	savedDir := PluginsConfDir
	defer func() { PluginsConfDir = savedDir }()
	PluginsConfDir = t.TempDir()
	ctx := context.Background()
	var calls int32
	server := pluginServer(t, &calls, func(w http.ResponseWriter) { w.Write([]byte(valid)) })
	registration := registrationFor(t, "acme", server)
	acme := map[string]Registration{"acme": registration}
	dir := filepath.Join(PluginsConfDir, "acme")
	l := newLogs()
	f := l.fetcher()
	api := func() int {
		w := httptest.NewRecorder()
		f.Proxy(w, httptest.NewRequest("GET", "/api/v1/plugin/acme/items", nil), registration, "/items", Identity{}, nil)
		return w.Code
	}

	if plugins := f.Plugins(ctx, acme); len(plugins) != 0 {
		t.Errorf("no folder: listed %v", plugins)
	}
	if code := api(); code != http.StatusBadGateway {
		t.Errorf("no folder: its API answers %d", code)
	}
	if calls != 0 {
		t.Errorf("no folder: its service was contacted %d time(s)", calls)
	}
	expectError(t, "no folder", l.takeErrors(), `UI plugin "acme" is not available`, "no folder "+dir+" on this server")

	// a file of that name is not its folder
	if err := os.WriteFile(dir, nil, 0644); err != nil {
		t.Fatal(err)
	}
	if plugins := f.Plugins(ctx, acme); len(plugins) != 0 {
		t.Errorf("a file: listed %v", plugins)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}

	// an empty folder is enough for a plugin with no file to put in it
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if plugins := f.Plugins(ctx, acme); len(plugins) != 1 {
		t.Errorf("folder in place: not listed")
	}
	if infos := l.takeInfos(); len(infos) != 1 || infos[0] != `UI plugin "acme" is available` {
		t.Errorf("folder in place: logged %q", infos)
	}

	// removed: off at once, although its manifest is cached
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if plugins := f.Plugins(ctx, acme); len(plugins) != 0 {
		t.Errorf("folder removed: listed %v", plugins)
	}
	if code := api(); code != http.StatusBadGateway {
		t.Errorf("folder removed: its API answers %d", code)
	}
}
