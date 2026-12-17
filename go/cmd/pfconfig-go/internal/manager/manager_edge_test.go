package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/cache"
	ns "github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/namespace"
)

// newEdgeManager builds a Manager on a temp pf folder.
// files maps a conf file name (relative to conf/) to its content; a nil
// map means "every managed conf exists and is empty".
func newEdgeManager(t *testing.T, files map[string]string) (*Manager, string, error) {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"conf", "var/control"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if files == nil {
		files = map[string]string{}
		for _, d := range ns.NamespaceDefinitions {
			if d.ConfFile != nil {
				files[*d.ConfFile] = ""
			}
		}
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, "conf", name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)), dir, cache.NewShardedCache[string, any](8, cache.HashString))
	return m, dir, m.LoadConfigs()
}

// allConfs returns every managed conf as empty, with overrides.
func allConfs(overrides map[string]string) map[string]string {
	files := map[string]string{}
	for _, d := range ns.NamespaceDefinitions {
		if d.ConfFile != nil {
			files[*d.ConfFile] = ""
		}
	}
	for k, v := range overrides {
		files[k] = v
	}
	return files
}

func mustEdgeManager(t *testing.T, overrides map[string]string) (*Manager, string) {
	t.Helper()
	m, dir, err := newEdgeManager(t, allConfs(overrides))
	if err != nil {
		t.Fatal(err)
	}
	return m, dir
}

func touchFuture(t *testing.T, path string, d time.Duration) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(d)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
}

func processKeys(t *testing.T, m *Manager, namespace string) ([]string, error) {
	t.Helper()
	out, err := m.Process(context.Background(), Request{Method: "keys", Key: namespace})
	if err != nil {
		return nil, err
	}
	return out["keys"].([]string), nil
}

// ---------------------------------------------------------------------------
// Request decoding (what Perl clients actually send)
// ---------------------------------------------------------------------------

func TestRequestDecodePerlPayloads(t *testing.T) {
	tests := []struct {
		in   string
		want Request
	}{
		{`{"method":"keys","key":"config::Cloud"}`, Request{Method: "keys", Key: "config::Cloud"}},
		{`{"method":"next_key","key":"config::Cloud","last_key":null}`, Request{Method: "next_key", Key: "config::Cloud"}},
		{`{"method":"expire","namespace":"config::Cloud","light":0}`, Request{Method: "expire", Namespace: "config::Cloud"}},
		{`{"method":"expire","namespace":"config::Cloud","light":"1"}`, Request{Method: "expire", Namespace: "config::Cloud", Light: true}},
		{`{"method":"expire","namespace":"config::Cloud","light":true}`, Request{Method: "expire", Namespace: "config::Cloud", Light: true}},
		{`{"method":"array_index_exists","key":"x","index":"3"}`, Request{Method: "array_index_exists", Key: "x", Index: 3}},
		{`{"method":"keys","key":"x","unknown_field":[1,{"a":2}]}`, Request{Method: "keys", Key: "x"}},
		// Perl undef -> null
		{`{"method":"expire","namespace":"config::Cloud","light":null}`, Request{Method: "expire", Namespace: "config::Cloud"}},
		{`{"method":"keys","key":"x","no_last_touch_cache":null}`, Request{Method: "keys", Key: "x"}},
		{`{"method":"array_index_exists","key":"x","index":null}`, Request{Method: "array_index_exists", Key: "x"}},
		// Perl truthiness
		{`{"method":"expire","namespace":"config::Cloud","light":""}`, Request{Method: "expire", Namespace: "config::Cloud"}},
		{`{"method":"expire","namespace":"config::Cloud","light":2}`, Request{Method: "expire", Namespace: "config::Cloud", Light: true}},
	}
	for _, tt := range tests {
		var got Request
		if err := json.Unmarshal([]byte(tt.in), &got); err != nil {
			t.Errorf("%s: %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("%s: got %+v want %+v", tt.in, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// ExtractQuery edge cases
// ---------------------------------------------------------------------------

func TestExtractQueryEdge(t *testing.T) {
	tests := []struct {
		in      string
		want    Query
		wantErr bool
	}{
		{in: "config::Cloud(a,b)", want: Query{Namespace: "config::Cloud", Overlay: "a,b", CacheKey: "config::Cloud(a,b)"}},
		{in: "config::Cloud;key with spaces", want: Query{Namespace: "config::Cloud", Key: "key with spaces", CacheKey: "config::Cloud()"}},
		{in: "config::Cloud;é", want: Query{Namespace: "config::Cloud", Key: "é", CacheKey: "config::Cloud()"}},
		{in: "config::Cloud\n", want: Query{Namespace: "config::Cloud", CacheKey: "config::Cloud()"}},
		{in: "config:::Cloud", wantErr: true},
		{in: "config::::Cloud", wantErr: true},
		{in: "config::Cloud(ov)extra", wantErr: true},
		{in: "config::Cloud)", wantErr: true},
		{in: "config::Clo-ud", wantErr: true},
		{in: "config::Cloud(a;b)", wantErr: true},
	}
	for _, tt := range tests {
		got, err := ExtractQuery(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("ExtractQuery(%q) err=%v wantErr=%v", tt.in, err, tt.wantErr)
			continue
		}
		if !tt.wantErr && got != tt.want {
			t.Errorf("ExtractQuery(%q)=%+v want %+v", tt.in, got, tt.want)
		}
	}
}

// ---------------------------------------------------------------------------
// methods: Perl compatibility
// ---------------------------------------------------------------------------

func TestNextKeySingleAndEmpty(t *testing.T) {
	h := ns.NewHashData(map[string]map[string]string{"only": {}}, []string{"only"})
	out, _ := nextKey(Request{}, h)
	if out["next_key"] != "only" {
		t.Errorf("first: %v", out)
	}
	out, _ = nextKey(Request{LastKey: "only"}, h)
	if out["next_key"] != nil {
		t.Errorf("after last: %v", out)
	}
	out, _ = nextKey(Request{LastKey: "whatever"}, ns.NewEmptyHashData())
	if out["next_key"] != nil {
		t.Errorf("unknown last key on empty hash: %v", out)
	}
}

func TestHashElementSectionWithSpecialChars(t *testing.T) {
	m, _ := mustEdgeManager(t, map[string]string{
		"floating_network_device.conf": "[00:11:22:33:44:55]\nip=1\n[a b]\nip=2\n",
	})
	for key, ip := range map[string]string{"00:11:22:33:44:55": "1", "a b": "2"} {
		out, err := m.Process(context.Background(), Request{Method: "hash_element", Key: "config::FloatingDevices;" + key})
		if err != nil {
			t.Errorf("%q: %v", key, err)
			continue
		}
		if sec := out["element"].(map[string]string); sec["ip"] != ip {
			t.Errorf("%q: %v", key, sec)
		}
	}
}

func TestKeyExistsCaseSensitive(t *testing.T) {
	h := ns.NewHashData(map[string]map[string]string{"Abc": {}}, []string{"Abc"})
	out, _ := keyExists(Request{Search: "abc"}, h)
	if out["result"] != 0 {
		t.Error("key_exists must be case sensitive (Perl uses eq)")
	}
}

func TestArrayElementWholeArrayAndBadIndex(t *testing.T) {
	a := ns.NewArrayData([]string{"x", "y"})
	out, err := arrayElement(Request{Key: "conf"}, a)
	if err != nil || !slices.Equal(out["element"].([]string), []string{"x", "y"}) {
		t.Errorf("no index -> whole array: %v %v", out, err)
	}
	for _, k := range []string{"conf;abc", "conf;1.5", "conf;99999999999999999999"} {
		if _, err := arrayElement(Request{Key: k}, a); err == nil {
			t.Errorf("%q must fail", k)
		}
	}
}

func TestElementOnEmptyData(t *testing.T) {
	out, err := element(Request{}, ns.NewEmptyHashData())
	if err != nil || out["element"] == nil {
		t.Errorf("empty hash: %v %v", out, err)
	}
	out, err = element(Request{}, ns.NewArrayData(nil))
	if err != nil {
		t.Errorf("nil array: %v %v", out, err)
	}
	if _, err = element(Request{}, "unexpected"); !errors.Is(err, ns.ErrInvalidType) {
		t.Errorf("bad type: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Process
// ---------------------------------------------------------------------------

func TestProcessOverlayNotBuilt(t *testing.T) {
	m, _ := mustEdgeManager(t, nil)
	if _, err := m.Process(context.Background(), Request{Method: "keys", Key: "config::Cloud(ov)"}); err == nil {
		t.Error("overlay that is not built must return an error, not data")
	}
}

func TestProcessExpireVariants(t *testing.T) {
	m, _ := mustEdgeManager(t, nil)
	ctx := context.Background()
	for _, n := range []string{"", "config::Unknown", "config::cloud"} {
		if _, err := m.Process(ctx, Request{Method: "expire", Namespace: n}); !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("expire %q: %v, want ErrUnsupported", n, err)
		}
	}
	m.lastTouchCache.Store(0)
	if _, err := m.Process(ctx, Request{Method: "expire", Namespace: "__all__"}); err != nil {
		t.Fatal(err)
	}
	if m.LastTouchCache() == 0 {
		t.Error("expire must update last_touch_cache")
	}
}

func TestExpireAllReloadsEverything(t *testing.T) {
	m, dir := mustEdgeManager(t, nil)
	for _, d := range ns.NamespaceDefinitions {
		if err := os.WriteFile(filepath.Join(dir, "conf", *d.ConfFile), []byte("[new]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Process(context.Background(), Request{Method: "expire", Namespace: "__all__"}); err != nil {
		t.Fatal(err)
	}
	for _, d := range ns.NamespaceDefinitions {
		got, err := processKeys(t, m, d.Name)
		if err != nil || !slices.Equal(got, []string{"new"}) {
			t.Errorf("%s: %v %v", d.Name, got, err)
		}
	}
}

func TestExpireOneDoesNotReloadOthers(t *testing.T) {
	m, dir := mustEdgeManager(t, nil)
	_ = os.WriteFile(filepath.Join(dir, "conf", "cloud.conf"), []byte("[c]\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "conf", "mfa.conf"), []byte("[m]\n"), 0o600)
	if _, err := m.Process(context.Background(), Request{Method: "expire", Namespace: "config::Cloud"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := processKeys(t, m, "config::Cloud"); !slices.Equal(got, []string{"c"}) {
		t.Errorf("cloud: %v", got)
	}
	if got, _ := processKeys(t, m, "config::Mfa"); len(got) != 0 {
		t.Errorf("mfa must not be reloaded: %v", got)
	}
}

// A missing control file means "never updated": no reload, even for a cache entry older than 24h.
func TestMissingControlFileNoReload(t *testing.T) {
	m, dir := mustEdgeManager(t, map[string]string{"floating_network_device.conf": "[a]\n"})
	item, _ := m.cache.Get("config::FloatingDevices()")
	m.cache.SetWithTime("config::FloatingDevices()", item.Value, time.Now().Add(-48*time.Hour))
	_ = os.WriteFile(filepath.Join(dir, "conf", "floating_network_device.conf"), []byte("[a]\n[b]\n"), 0o600)
	got, err := processKeys(t, m, "config::FloatingDevices")
	if err != nil || !slices.Equal(got, []string{"a"}) {
		t.Errorf("must not reload without a control file: %v %v", got, err)
	}
}

func TestControlFileTouchedOnceReloadsOnce(t *testing.T) {
	m, dir := mustEdgeManager(t, map[string]string{"floating_network_device.conf": "[a]\n"})
	conf := filepath.Join(dir, "conf", "floating_network_device.conf")
	ctl := m.namespaces["config::FloatingDevices"].ControlFile
	_ = os.WriteFile(conf, []byte("[a]\n[b]\n"), 0o600)
	if err := os.WriteFile(ctl, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Second)
	_ = os.Chtimes(ctl, now, now)
	time.Sleep(1100 * time.Millisecond) // control mtime now in the past
	if got, _ := processKeys(t, m, "config::FloatingDevices"); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("first read after touch must reload: %v", got)
	}
	_ = os.WriteFile(conf, []byte("[a]\n[b]\n[c]\n"), 0o600)
	if got, _ := processKeys(t, m, "config::FloatingDevices"); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("no new touch: must serve the cache, got %v", got)
	}
}

// Perl keeps serving the last good config when a file becomes unparsable.
// Go must not return an error to the client on every request after someone saves a broken file.
func TestReloadFailureServesLastGoodValue(t *testing.T) {
	m, dir := mustEdgeManager(t, map[string]string{"floating_network_device.conf": "[a]\n"})
	_ = os.WriteFile(filepath.Join(dir, "conf", "floating_network_device.conf"), []byte("orphan=1\n[a]\n"), 0o600)
	touchFuture(t, m.namespaces["config::FloatingDevices"].ControlFile, time.Minute)
	for i := range 3 {
		got, err := processKeys(t, m, "config::FloatingDevices")
		if err != nil {
			t.Fatalf("request %d: broken conf must not break reads: %v", i, err)
		}
		if !slices.Equal(got, []string{"a"}) {
			t.Errorf("request %d: %v", i, got)
		}
	}
}

func TestReloadFailureMissingFileServesLastGoodValue(t *testing.T) {
	m, dir := mustEdgeManager(t, map[string]string{"floating_network_device.conf": "[a]\n"})
	_ = os.Remove(filepath.Join(dir, "conf", "floating_network_device.conf"))
	touchFuture(t, m.namespaces["config::FloatingDevices"].ControlFile, time.Minute)
	if _, err := processKeys(t, m, "config::FloatingDevices"); err != nil {
		t.Errorf("deleted conf must not break reads: %v", err)
	}
}

// Perl config namespaces log the parse error and serve an empty hash: one missing
// optional file (cloud.conf, mfa.conf... only exist as .example) must not stop the service.
func TestStartupMissingConfFile(t *testing.T) {
	files := allConfs(nil)
	delete(files, "cloud.conf")
	m, _, err := newEdgeManager(t, files)
	if err != nil {
		t.Fatalf("startup must not fail when cloud.conf is missing: %v", err)
	}
	got, err := processKeys(t, m, "config::Cloud")
	if err != nil || len(got) != 0 {
		t.Errorf("missing file must give an empty hash: %v %v", got, err)
	}
}

func TestStartupNoConfFileAtAll(t *testing.T) {
	if _, _, err := newEdgeManager(t, map[string]string{}); err != nil {
		t.Errorf("startup must not fail on a fresh install without any of the managed files: %v", err)
	}
}

func TestStartupBrokenConfFile(t *testing.T) {
	m, _, err := newEdgeManager(t, allConfs(map[string]string{"mfa.conf": "orphan=1\n"}))
	if err != nil {
		t.Fatalf("startup must not fail on one broken file: %v", err)
	}
	if _, err := processKeys(t, m, "config::Cloud"); err != nil {
		t.Errorf("other namespaces must be served: %v", err)
	}
}

// Perl config::Syslog has no -import: conf/syslog.conf.defaults is NOT merged.
func TestDefaultsNotImportedForSyslog(t *testing.T) {
	m, _ := mustEdgeManager(t, map[string]string{
		"syslog.conf":          "[mine]\ntype=file\n",
		"syslog.conf.defaults": "[local]\ntype=server\n",
	})
	got, err := processKeys(t, m, "config::Syslog")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"mine"}) {
		t.Errorf("config::Syslog keys %v, want only [mine] (no .defaults import in Perl)", got)
	}
}

func TestFloatingDevicesTrunkPortNormalized(t *testing.T) {
	m, _ := mustEdgeManager(t, map[string]string{
		"floating_network_device.conf": "[a]\ntrunkPort=enabled\n[b]\ntrunkPort=no\n[c]\nip=1\n",
	})
	out, err := m.Process(context.Background(), Request{Method: "element", Key: "config::FloatingDevices"})
	if err != nil {
		t.Fatal(err)
	}
	all := out["element"].(map[string]map[string]string)
	for sec, want := range map[string]string{"a": "1", "b": "0", "c": "0"} {
		if all[sec]["trunkPort"] != want {
			t.Errorf("%s trunkPort=%q want %q", sec, all[sec]["trunkPort"], want)
		}
	}
}

// ---------------------------------------------------------------------------
// dependencies between namespaces
// ---------------------------------------------------------------------------

// depManager: resource::Count depends on config::FloatingDevices and counts its sections.
func depManager(t *testing.T, failBuild *bool) (*Manager, string) {
	t.Helper()
	m, dir := mustEdgeManager(t, map[string]string{"floating_network_device.conf": "[a]\n"})
	m.namespaces["resource::Count"] = &ns.NamespaceInfos{
		Name:         "resource::Count",
		DepResources: []string{"config::FloatingDevices"},
		Build: func(bd *ns.BuildData) (any, error) {
			if failBuild != nil && *failBuild {
				return nil, errors.New("build failed")
			}
			h, err := ns.GetHashDataFrom(bd.Deps["config::FloatingDevices"])
			if err != nil {
				return nil, err
			}
			return ns.NewScalarData(fmt.Sprint(len(h.Sections))), nil
		},
	}
	if err := m.LoadConfigs(); err != nil {
		t.Fatal(err)
	}
	return m, dir
}

func countValue(t *testing.T, m *Manager) string {
	t.Helper()
	out, err := m.Process(context.Background(), Request{Method: "element", Key: "resource::Count"})
	if err != nil {
		t.Fatal(err)
	}
	return out["element"].(string)
}

func TestExpireRebuildsDependents(t *testing.T) {
	m, dir := depManager(t, nil)
	if countValue(t, m) != "1" {
		t.Fatal("initial")
	}
	_ = os.WriteFile(filepath.Join(dir, "conf", "floating_network_device.conf"), []byte("[a]\n[b]\n[c]\n"), 0o600)
	if _, err := m.Process(context.Background(), Request{Method: "expire", Namespace: "config::FloatingDevices"}); err != nil {
		t.Fatal(err)
	}
	if got := countValue(t, m); got != "3" {
		t.Errorf("dependent not rebuilt: %s", got)
	}
}

func TestControlTouchRebuildsDependents(t *testing.T) {
	m, dir := depManager(t, nil)
	_ = os.WriteFile(filepath.Join(dir, "conf", "floating_network_device.conf"), []byte("[a]\n[b]\n"), 0o600)
	touchFuture(t, m.namespaces["config::FloatingDevices"].ControlFile, time.Minute)
	if _, err := processKeys(t, m, "config::FloatingDevices"); err != nil {
		t.Fatal(err)
	}
	if got := countValue(t, m); got != "2" {
		t.Errorf("dependent not rebuilt after control touch: %s", got)
	}
}

// When a dependent fails to build, the reload must not leave the parent new and the dependent old.
func TestReloadFailureKeepsNamespacesConsistent(t *testing.T) {
	fail := false
	m, dir := depManager(t, &fail)
	_ = os.WriteFile(filepath.Join(dir, "conf", "floating_network_device.conf"), []byte("[a]\n[b]\n"), 0o600)
	fail = true
	_, _ = m.Process(context.Background(), Request{Method: "expire", Namespace: "config::FloatingDevices"})
	fail = false
	keys, _ := processKeys(t, m, "config::FloatingDevices")
	count := countValue(t, m)
	if fmt.Sprint(len(keys)) != count {
		t.Errorf("inconsistent state after failed reload: config has %d sections, dependent says %s", len(keys), count)
	}
}

// ---------------------------------------------------------------------------
// concurrency
// ---------------------------------------------------------------------------

func TestConcurrentReadsExpiresAndTouches(t *testing.T) {
	m, dir := mustEdgeManager(t, map[string]string{"floating_network_device.conf": "[a]\n[b]\n"})
	ctx := context.Background()
	ctl := m.namespaces["config::FloatingDevices"].ControlFile
	conf := filepath.Join(dir, "conf", "floating_network_device.conf")
	// write files before starting: a half-written conf is a different problem
	_ = os.WriteFile(ctl, nil, 0o600)
	_ = os.WriteFile(conf, []byte("[a]\n[b]\n[c]\n"), 0o600)
	var wg sync.WaitGroup
	errs := make(chan error, 1000)
	for i := range 40 {
		wg.Go(func() {
			for j := range 25 {
				var err error
				switch (i + j) % 5 {
				case 0:
					_, err = m.Process(ctx, Request{Method: "expire", Namespace: "config::FloatingDevices"})
				case 1:
					now := time.Now()
					_ = os.Chtimes(ctl, now, now)
				default:
					_, err = m.Process(ctx, Request{Method: "keys", Key: "config::FloatingDevices"})
				}
				if err != nil {
					errs <- err
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
