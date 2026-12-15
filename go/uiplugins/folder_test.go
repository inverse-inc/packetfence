package uiplugins

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type registrationsFixture struct {
	Valid   []Registration `json:"valid"`
	Invalid []Registration `json:"invalid"`
}

// the cases shared with t/unittest/ui_plugins.t
func TestRegistrationValidate(t *testing.T) {
	b, err := os.ReadFile("testdata/registrations.json")
	if err != nil {
		t.Fatal(err)
	}
	f := registrationsFixture{}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Valid) == 0 || len(f.Invalid) == 0 {
		t.Fatal("empty fixture")
	}
	for _, r := range f.Valid {
		if err := r.Validate(); err != nil {
			t.Errorf("valid %+v refused: %s", r, err)
		}
	}
	for _, r := range f.Invalid {
		if err := r.Validate(); err == nil {
			t.Errorf("invalid %+v accepted", r)
		}
	}
	for r, want := range map[Registration]string{
		{Name: "acme", Host: "::1", Port: 8080}:       "http://[::1]:8080",
		{Name: "acme", Host: "localhost", Port: 8080}: "http://localhost:8080",
		{Name: "acme", Host: "acme.svc", Port: 8443}:  "https://acme.svc:8443",
		{Name: "acme", Host: "10.0.0.1", Port: 8443}:  "https://10.0.0.1:8443",
	} {
		if r.BaseURL() != want {
			t.Errorf("%+v is reached at %s, want %s", r, r.BaseURL(), want)
		}
	}
}

func TestParseDescriptor(t *testing.T) {
	for content, want := range map[string]Registration{
		"host=acme\nport=8080\n":                              {Host: "acme", Port: 8080},
		"# where it is reached\n\n  port = 1\n host = ::1 \n": {Host: "::1", Port: 1},
		"host=a.b\r\nport=2\r\n":                              {Host: "a.b", Port: 2},
	} {
		got, err := parseDescriptor([]byte(content))
		if err != nil || got != want {
			t.Errorf("%q: %+v %v, want %+v", content, got, err, want)
		}
	}
	for _, content := range []string{
		"",
		"host=acme\n",
		"port=8080\n",
		"host=acme\nport=x\n",
		"host=acme\nport=8080\nhost=other\n",
		"host=acme\nport=8080\nsha256=00\n",
		"[bundle]\nhost=acme\nport=8080\n",
		"host acme\nport 8080\n",
		"host=acme\nport=+8080\n",
		"host=acme\nport=080800\n",
		"host=acme\nport=8080 #\n",
	} {
		if got, err := parseDescriptor([]byte(content)); err == nil {
			t.Errorf("%q accepted: %+v", content, got)
		}
	}
}

// what is in PluginsConfDir, and what of it is a plugin
func TestInstalled(t *testing.T) {
	dir := pluginsDir(t)
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	if plugins, invalid := Installed(); len(plugins) != 0 || len(invalid) != 0 {
		t.Errorf("an empty directory: %v %v", plugins, invalid)
	}
	acme := installPlugin(t, "acme", server, valid)
	writePluginFile(t, "noconf", ManifestFileName, []byte(valid))
	writePluginFile(t, "badconf", DescriptorFileName, []byte("host=http://acme\nport=1\n"))
	writePluginFile(t, "Bad_Name", DescriptorFileName, []byte("host=acme\nport=1\n"))
	writePluginFile(t, ".hidden", DescriptorFileName, []byte("host=acme\nport=1\n"))
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("host=acme\nport=1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	plugins, invalid := Installed()
	if len(plugins) != 1 || plugins["acme"] != acme {
		t.Errorf("plugins: %v", plugins)
	}
	if len(invalid) != 3 || invalid["noconf"] == nil || invalid["badconf"] == nil || invalid["Bad_Name"] == nil {
		t.Errorf("invalid: %v", invalid)
	}
	if !errors.Is(invalid["noconf"], fs.ErrNotExist) || !strings.Contains(invalid["noconf"].Error(), filepath.Join(dir, "noconf", DescriptorFileName)) {
		t.Errorf("no plugin.conf: %v", invalid["noconf"])
	}
	if !strings.Contains(invalid["badconf"].Error(), filepath.Join(dir, "badconf", DescriptorFileName)) || !strings.Contains(invalid["badconf"].Error(), "invalid host") {
		t.Errorf("a refused plugin.conf: %v", invalid["badconf"])
	}
	// the directory is not there (no plugin was ever installed)
	PluginsConfDir = filepath.Join(dir, "missing")
	if plugins, invalid := Installed(); len(plugins) != 0 || len(invalid) != 0 {
		t.Errorf("no directory: %v %v", plugins, invalid)
	}
	PluginsConfDir = dir
	for _, name := range []string{"../acme", "acme/..", "", ".", "Acme"} {
		if _, err := RegistrationOf(name); err == nil {
			t.Errorf("RegistrationOf(%q) accepted", name)
		}
		if _, err := LoadManifest(name, DefaultCatalog); err == nil {
			t.Errorf("LoadManifest(%q) accepted", name)
		}
		if _, err := BundleCode(name); err == nil {
			t.Errorf("BundleCode(%q) accepted", name)
		}
	}
}

// A plugin is what its folder says, as it is now: installed, changed and
// removed without a restart, and the logs say once why it is not available.
func TestPluginFollowsItsFolder(t *testing.T) {
	dir := filepath.Join(pluginsDir(t), "acme")
	ctx := context.Background()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}))
	defer server.Close()
	l := newLogs()
	f := l.fetcher()
	listed := func() int { return len(f.Plugins(ctx, f.Registrations(ctx))) }
	api := func() int {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/v1/plugin/acme/items", nil)
		registration, found := f.Registration(ctx, "acme")
		if !found {
			return http.StatusNotFound
		}
		f.Proxy(w, r, registration, "/items", Identity{Username: "admin", Actions: map[string]bool{"SYSLOG_READ": true}}, nil)
		return w.Code
	}
	quiet := func(step string) {
		t.Helper()
		if errors, infos := l.takeErrors(), l.takeInfos(); len(errors) != 0 || len(infos) != 0 {
			t.Errorf("%s: logged %q %q", step, errors, infos)
		}
	}
	oneError := func(step string, texts ...string) {
		t.Helper()
		// asked twice: logged once
		listed()
		api()
		got := l.takeErrors()
		if len(got) != 1 {
			t.Errorf("%s: %d errors logged, expected 1: %q", step, len(got), got)
			return
		}
		for _, text := range texts {
			if !strings.Contains(got[0], text) {
				t.Errorf("%s: %q is not in %q", step, text, got[0])
			}
		}
		t.Logf("%s: %s", step, got[0])
	}

	if listed() != 0 || api() != http.StatusNotFound {
		t.Error("no folder: a plugin")
	}
	quiet("no folder")

	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if listed() != 0 || api() != http.StatusNotFound {
		t.Error("an empty folder: a plugin")
	}
	oneError("an empty folder", `UI plugin "acme" is not available`, filepath.Join(dir, DescriptorFileName))

	writePluginFile(t, "acme", DescriptorFileName, []byte("host=acme\n"))
	oneError("plugin.conf without a port", "host and port are required")

	installPlugin(t, "acme", server, "")
	if listed() != 0 || api() != http.StatusBadGateway {
		t.Error("no manifest: a plugin")
	}
	oneError("no manifest", "no "+filepath.Join(dir, ManifestFileName))

	writePluginFile(t, "acme", ManifestFileName, []byte(`{"manifestVersion": 1, "id": "acme"}`))
	oneError("a refused manifest", filepath.Join(dir, ManifestFileName), "title")
	writePluginFile(t, "acme", ManifestFileName, []byte(strings.Replace(pluginManifest, `"id": "acme"`, `"id": "other"`, 1)))
	oneError("the manifest of another plugin", `"other"`)
	if calls != 0 {
		t.Errorf("a plugin that is not available was called %d time(s)", calls)
	}

	writePluginFile(t, "acme", ManifestFileName, []byte(pluginManifest))
	if listed() != 1 || api() != http.StatusOK {
		t.Error("a valid folder: no plugin")
	}
	if infos := l.takeInfos(); len(infos) != 1 || infos[0] != `UI plugin "acme" is available` {
		t.Errorf("a valid folder: logged %q", infos)
	}
	listed()
	api()
	quiet("available")

	// a bundle needs its code
	writePluginFile(t, "acme", ManifestFileName, []byte(strings.Replace(bundleManifest, `"id": "kit"`, `"id": "acme"`, 1)))
	if listed() != 0 {
		t.Error("a bundle without bundle.js is listed")
	}
	oneError("a bundle without its code", "no "+filepath.Join(dir, BundleFileName))
	if _, err := BundleCode("acme"); !errors.Is(err, ErrNoBundle) {
		t.Errorf("no bundle.js: %v", err)
	}
	writePluginFile(t, "acme", BundleFileName, []byte("export default {}\n"))
	if listed() != 1 {
		t.Error("a bundle with bundle.js is not listed")
	}
	if code, err := BundleCode("acme"); err != nil || string(code) != "export default {}\n" {
		t.Errorf("bundle.js: %q %v", code, err)
	}
	l.takeInfos()

	// a file replaced by one of the same size and modification time (a
	// package, cp -p) is read again
	manifestFile := filepath.Join(dir, ManifestFileName)
	before, err := os.Stat(manifestFile)
	if err != nil {
		t.Fatal(err)
	}
	current, _ := os.ReadFile(manifestFile)
	changed := strings.Replace(string(current), `"en": "Kit"`, `"en": "Kat"`, 1)
	if changed == string(current) || len(changed) != len(current) {
		t.Fatalf("the manifest of the test was not changed")
	}
	tmp := manifestFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(changed), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, manifestFile); err != nil {
		t.Fatal(err)
	}
	if plugins := f.Plugins(ctx, f.Registrations(ctx)); len(plugins) != 1 || plugins[0].Manifest.Title["en"] != "Kat" {
		t.Errorf("a replaced manifest is not read again: %v", plugins)
	}

	// not a regular file: never opened (a FIFO would block)
	if err := os.Remove(manifestFile); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(manifestFile, 0644); err != nil {
		t.Fatal(err)
	}
	oneError("manifest.json is a FIFO", "no "+manifestFile)

	// removed: off at once, nothing is logged for a plugin that is gone
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if listed() != 0 || api() != http.StatusNotFound {
		t.Error("folder removed: a plugin")
	}
	quiet("folder removed")
}

// a service that does not answer: its calls are a 502, the reason is in the
// logs and not in the answer
func TestPluginServiceDown(t *testing.T) {
	pluginsDir(t)
	writePluginFile(t, "down", DescriptorFileName, []byte("host=127.0.0.1\nport=1\n"))
	writePluginFile(t, "down", ManifestFileName, []byte(strings.Replace(pluginManifest, `"id": "acme"`, `"id": "down"`, 1)))
	l := newLogs()
	f := l.fetcher()
	ctx := context.Background()
	if plugins := f.Plugins(ctx, f.Registrations(ctx)); len(plugins) != 1 {
		t.Fatalf("a plugin whose service is down is installed: %v", plugins)
	}
	registration, _ := f.Registration(ctx, "down")
	w := httptest.NewRecorder()
	f.Proxy(w, httptest.NewRequest("GET", "/api/v1/plugin/down/items", nil), registration, "/items", Identity{Username: "admin", Actions: map[string]bool{"SYSLOG_READ": true}}, nil)
	if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "127.0.0.1") {
		t.Errorf("down: %d %s", w.Code, w.Body)
	}
	errors := l.takeErrors()
	if len(errors) != 1 || !strings.Contains(errors[0], "127.0.0.1:1") || !strings.Contains(errors[0], "is the service of the plugin running?") {
		t.Errorf("down: logged %q", errors)
	}
}

func TestPublicPaths(t *testing.T) {
	pluginsDir(t)
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	public := `"template": "collection", "public": [{"path": "/install.sh"}, {"methods": ["POST", "GET"], "path": "/hooks/a_b-c.d~e"}, {"path": "/enroll/*"}, {"methods": ["POST"], "path": "/enroll/push/*"}],`
	manifest := strings.Replace(pluginManifest, `"template": "collection",`, public, 1)
	installPlugin(t, "acme", server, manifest)
	for _, c := range []struct {
		name, method, path string
		want               bool
	}{
		{"acme", "GET", "/install.sh", true},
		{"acme", "POST", "/install.sh", false},
		{"acme", "HEAD", "/install.sh", false},
		{"acme", "POST", "/hooks/a_b-c.d~e", true},
		{"acme", "GET", "/hooks/a_b-c.d~e", true},
		{"acme", "DELETE", "/hooks/a_b-c.d~e", false},
		{"acme", "GET", "/install.sh/", false},
		{"acme", "GET", "/install%2Esh", false},
		{"acme", "GET", "/x/../install.sh", false},
		{"acme", "GET", "/items", false},
		// everything under a path, in its clean form only
		{"acme", "GET", "/enroll/tok-1.2_3~4", true},
		{"acme", "GET", "/enroll/a/b", true},
		{"acme", "POST", "/enroll/tok", false},
		{"acme", "POST", "/enroll/push/tok", true},
		{"acme", "GET", "/enroll/push/tok", true},
		{"acme", "GET", "/enroll", false},
		{"acme", "GET", "/enroll/", false},
		{"acme", "GET", "/enrollx", false},
		{"acme", "GET", "/enroll/../items", false},
		{"acme", "GET", "/enroll/a/../../items", false},
		{"acme", "GET", "/enroll/%2e%2e/items", false},
		{"acme", "GET", "/enroll/a%2Fb", false},
		{"acme", "GET", "/enroll//a", false},
		{"acme", "GET", "/enroll/a/", false},
		{"acme", "GET", "/enroll/a b", false},
		{"acme", "GET", "/", false},
		{"other", "GET", "/install.sh", false},
		{"../acme", "GET", "/install.sh", false},
	} {
		if got := IsPublic(c.name, c.method, c.path); got != c.want {
			t.Errorf("%s %s of %s: public %v, want %v", c.method, c.path, c.name, got, c.want)
		}
	}
	// a manifest that is refused opens nothing
	writePluginFile(t, "acme", ManifestFileName, []byte(strings.Replace(manifest, `"manifestVersion": 1`, `"manifestVersion": 99`, 1)))
	if IsPublic("acme", "GET", "/install.sh") {
		t.Error("public path of a refused manifest")
	}
	// nor a folder without a plugin.conf
	writePluginFile(t, "acme", ManifestFileName, []byte(manifest))
	if !IsPublic("acme", "GET", "/install.sh") {
		t.Error("manifest repaired: not public")
	}
	os.Remove(filepath.Join(PluginsConfDir, "acme", DescriptorFileName))
	if IsPublic("acme", "GET", "/install.sh") {
		t.Error("public path without a plugin.conf")
	}

	for _, bad := range []string{
		`[{"path": "install.sh"}]`,
		`[{"path": "/"}]`,
		`[{"path": "/*"}]`,
		`[{"path": "/a*"}]`,
		`[{"path": "/a/*/b"}]`,
		`[{"path": "/a/**"}]`,
		`[{"path": "/a/../b/*"}]`,
		`[{"path": "/a/*"}, {"methods": ["POST"], "path": "/a/*"}]`,
		`[{"path": "/a?b"}]`,
		`[{"path": "/a%2Fb"}]`,
		`[{"path": "/a/../b"}]`,
		`[{"path": "/a/"}]`,
		`[{"path": "/a//b"}]`,
		`[{"path": "/a", "methods": []}]`,
		`[{"path": "/a", "methods": ["HEAD"]}]`,
		`[{"path": "/a", "methods": ["get"]}]`,
		`[{"path": "/a"}, {"methods": ["POST"], "path": "/a"}]`,
		`[{"path": "/a", "methods": ["POST", "POST"]}]`,
		`[` + strings.Repeat(`{"path": "/a"},`, maxPublicPaths) + `{"path": "/a"}]`,
	} {
		m, err := ParseManifest([]byte(strings.Replace(pluginManifest, `"template": "collection",`, `"template": "collection", "public": `+bad+`,`, 1)))
		if err == nil {
			err = m.Validate(DefaultCatalog, "acme")
		}
		if err == nil {
			t.Errorf("public %s accepted", bad)
		}
	}
}

// the cost of the files looked at for each request to a plugin
func BenchmarkFolder(b *testing.B) {
	pluginsDir(b)
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	installPlugin(b, "acme", server, pluginManifest)
	b.Run("RegistrationOf", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			RegistrationOf("acme")
		}
	})
	b.Run("LoadManifest", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			LoadManifest("acme", DefaultCatalog)
		}
	})
	b.Run("IsPublic", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			IsPublic("acme", "GET", "/install.sh")
		}
	})
	b.Run("Installed", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			Installed()
		}
	})
}

// a read that failed says nothing of the file: it is not kept, the next
// request reads the file again, though the file did not change
func TestReadErrorIsNotKept(t *testing.T) {
	pluginsDir(t)
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	installPlugin(t, "acme", server, pluginManifest)
	writePluginFile(t, "acme", CAFileName, []byte("not a certificate\n"))
	saved := readFile
	defer func() { readFile = saved }()
	failing := true
	readFile = func(file string, limit int64) ([]byte, error) {
		if failing {
			return nil, errors.New("too many open files")
		}
		return saved(file, limit)
	}
	if _, err := RegistrationOf("acme"); err == nil {
		t.Fatal("plugin.conf: a failed read gave an address")
	}
	if _, err := LoadManifest("acme", DefaultCatalog); err == nil {
		t.Fatal("manifest.json: a failed read gave a manifest")
	}
	transportFor("acme")
	transportsLock.Lock()
	_, kept := transports["acme"]
	transportsLock.Unlock()
	if kept {
		t.Error("ca.pem: the transport of a failed read is kept")
	}
	failing = false
	if _, err := RegistrationOf("acme"); err != nil {
		t.Errorf("plugin.conf: the failed read was kept: %v", err)
	}
	if _, err := LoadManifest("acme", DefaultCatalog); err != nil {
		t.Errorf("manifest.json: the failed read was kept: %v", err)
	}
	transportFor("acme")
	transportsLock.Lock()
	_, kept = transports["acme"]
	transportsLock.Unlock()
	if !kept {
		t.Error("ca.pem: the transport of a read file is not kept")
	}
}
