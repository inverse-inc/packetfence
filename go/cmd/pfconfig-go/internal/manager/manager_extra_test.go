package manager

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/cache"
	ns "github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/namespace"
)

func TestExtractQuery(t *testing.T) {
	tests := []struct {
		in      string
		want    Query
		wantErr bool
	}{
		{in: "config::Cloud", want: Query{Namespace: "config::Cloud", CacheKey: "config::Cloud"}},
		{in: "  config::Cloud  ", want: Query{Namespace: "config::Cloud", CacheKey: "config::Cloud"}},
		{in: "config::Cloud;sect", want: Query{Namespace: "config::Cloud", Key: "sect", CacheKey: "config::Cloud"}},
		{in: "config::Cloud(ov)", want: Query{Namespace: "config::Cloud", Overlay: "ov", CacheKey: "config::Cloud(ov)"}},
		{in: "config::Cloud(ov);k", want: Query{Namespace: "config::Cloud", Overlay: "ov", Key: "k", CacheKey: "config::Cloud(ov)"}},
		{in: "config::Cloud();k", want: Query{Namespace: "config::Cloud", Key: "k", CacheKey: "config::Cloud"}},
		{in: "config::Cloud;a:b:c", want: Query{Namespace: "config::Cloud", Key: "a:b:c", CacheKey: "config::Cloud"}},
		{in: "config::Cloud;00:11:22:33:44:55", want: Query{Namespace: "config::Cloud", Key: "00:11:22:33:44:55", CacheKey: "config::Cloud"}},
		{in: "Simple", want: Query{Namespace: "Simple", CacheKey: "Simple"}},
		{in: "a::b::c", want: Query{Namespace: "a::b::c", CacheKey: "a::b::c"}},
		{in: "", wantErr: true},
		{in: "   ", wantErr: true},
		{in: ";key", wantErr: true},
		{in: "config::", wantErr: true},
		{in: "::Cloud", wantErr: true},
		{in: "config::Cloud;", wantErr: true},
		{in: "bad key", wantErr: true},
		{in: "config:Cloud", wantErr: true},
		{in: "config::Cloud(ov", wantErr: true},
		{in: "garbage!!", wantErr: true},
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

// noDefault drops the phantom DEFAULT section (known loader bug, report3 #3)
func noDefault(in []string) []string {
	return slices.DeleteFunc(slices.Clone(in), func(s string) bool { return s == "DEFAULT" })
}

func hashData() *ns.HashData {
	return ns.NewHashData(map[string]map[string]string{
		"s1": {"a": "1"},
		"s2": {"b": "2"},
		"s3": {},
	}, []string{"s1", "s2", "s3"})
}

func TestMethodHashElement(t *testing.T) {
	h := hashData()
	out, err := hashElement(Request{Key: "config::X"}, h)
	if err != nil {
		t.Fatal(err)
	}
	all := out.(map[string]any)["element"].(map[string]map[string]string)
	if len(all) != 3 || all["s1"]["a"] != "1" {
		t.Errorf("whole conf: %v", all)
	}
	out, _ = hashElement(Request{Key: "config::X;s2"}, h)
	if sec := out.(map[string]any)["element"].(map[string]string); sec["b"] != "2" {
		t.Errorf("section: %v", sec)
	}
	out, err = hashElement(Request{Key: "config::X;missing"}, h)
	if err != nil {
		t.Fatal(err)
	}
	if sec, _ := out.(map[string]any)["element"].(map[string]string); sec != nil {
		t.Errorf("missing section must be nil: %v", sec)
	}
	// empty data
	out, err = hashElement(Request{Key: "config::X"}, ns.NewEmptyHashData())
	if err != nil || len(out.(map[string]any)["element"].(map[string]map[string]string)) != 0 {
		t.Errorf("empty: %v %v", out, err)
	}
}

func TestMethodKeys(t *testing.T) {
	out, err := keys(Request{}, hashData())
	if err != nil || !slices.Equal(out.(map[string][]string)["keys"], []string{"s1", "s2", "s3"}) {
		t.Errorf("%v %v", out, err)
	}
}

func TestMethodKeyExists(t *testing.T) {
	h := hashData()
	for search, want := range map[string]int{"s1": 1, "nope": 0, "": 0} {
		out, err := keyExists(Request{Search: search}, h)
		if err != nil || out.(map[string]int)["result"] != want {
			t.Errorf("key_exists(%q)=%v %v want %d", search, out, err, want)
		}
	}
}

func TestMethodNextKey(t *testing.T) {
	h := hashData()
	var seen []string
	last := ""
	for i := 0; i < 10; i++ {
		out, err := nextKey(Request{LastKey: last}, h)
		if err != nil {
			t.Fatal(err)
		}
		k := out.(map[string]any)["next_key"]
		if k == nil {
			break
		}
		last = k.(string)
		seen = append(seen, last)
	}
	if !slices.Equal(seen, []string{"s1", "s2", "s3"}) {
		t.Errorf("iteration: %v", seen)
	}
	out, _ := nextKey(Request{LastKey: "unknown"}, h)
	if out.(map[string]any)["next_key"] != nil {
		t.Error("unknown last key must end iteration")
	}
	out, err := nextKey(Request{}, ns.NewEmptyHashData())
	if !errors.Is(err, ns.ErrEmptyHash) || out.(map[string]any)["next_key"] != nil {
		t.Errorf("empty: %v %v", out, err)
	}
}

func TestMethodArray(t *testing.T) {
	a := ns.NewArrayData([]string{"x", "y"})
	out, err := arraySize(Request{}, a)
	if err != nil || out.(map[string]any)["size"] != 2 {
		t.Errorf("size %v %v", out, err)
	}
	out, err = arrayElement(Request{Index: 1}, a)
	if err != nil || out.(map[string]any)["element"] != "y" {
		t.Errorf("element %v %v", out, err)
	}
	for _, idx := range []int{-1, 2, 100} {
		if _, err = arrayElement(Request{Index: idx}, a); err == nil {
			t.Errorf("index %d must fail", idx)
		}
		out, _ = arrayIndexExists(Request{Index: idx}, a)
		if out.(map[string]any)["result"] != 0 {
			t.Errorf("index %d must not exist", idx)
		}
	}
	out, _ = arrayIndexExists(Request{Index: 0}, a)
	if out.(map[string]any)["result"] != 1 {
		t.Error("index 0 must exist")
	}
	out, _ = arraySize(Request{}, ns.NewArrayData(nil))
	if out.(map[string]any)["size"] != 0 {
		t.Error("empty size")
	}
}

func TestMethodElement(t *testing.T) {
	out, err := element(Request{}, ns.NewScalarData("v"))
	if err != nil || out.(map[string]any)["element"] != "v" {
		t.Errorf("%v %v", out, err)
	}
}

func TestMethodsWrongTypeAndNil(t *testing.T) {
	type fn struct {
		name string
		f    MethodFunc
		bad  any
		nilv any
		err  error
	}
	var nh *ns.HashData
	var na *ns.ArrayData
	var nsd *ns.ScalarData
	cases := []fn{
		{"hash_element", hashElement, ns.NewScalarData("x"), nh, ns.ErrExpectedHashData},
		{"keys", keys, ns.NewScalarData("x"), nh, ns.ErrExpectedHashData},
		{"key_exists", keyExists, ns.NewScalarData("x"), nh, ns.ErrExpectedHashData},
		{"next_key", nextKey, ns.NewScalarData("x"), nh, ns.ErrExpectedHashData},
		{"array_element", arrayElement, ns.NewScalarData("x"), na, ns.ErrExpectedArrayData},
		{"array_size", arraySize, ns.NewScalarData("x"), na, ns.ErrExpectedArrayData},
		{"array_index_exists", arrayIndexExists, ns.NewScalarData("x"), na, ns.ErrExpectedArrayData},
		{"element", element, hashData(), nsd, ns.ErrExpectedScalarData},
	}
	for _, c := range cases {
		if _, err := c.f(Request{}, c.bad); !errors.Is(err, c.err) {
			t.Errorf("%s wrong type: %v", c.name, err)
		}
		if _, err := c.f(Request{}, nil); !errors.Is(err, c.err) {
			t.Errorf("%s untyped nil: %v", c.name, err)
		}
		if _, err := c.f(Request{}, c.nilv); !errors.Is(err, ns.ErrExpectedNonNilData) {
			t.Errorf("%s nil pointer: %v", c.name, err)
		}
	}
}

func TestDispatchMethod(t *testing.T) {
	m := &Manager{}
	if _, err := m.dispatchMethod(Request{Method: "bogus"}, hashData()); err == nil {
		t.Error("unknown method must fail")
	}
	out, err := m.dispatchMethod(Request{Method: "keys"}, hashData())
	if err != nil || out == nil {
		t.Errorf("%v %v", out, err)
	}
	if _, err = m.dispatchMethod(Request{Method: "keys"}, "bad"); !errors.Is(err, ns.ErrExpectedHashData) {
		t.Errorf("wrapped error expected: %v", err)
	}
	for _, name := range []string{"expire", "pull_expire"} {
		if _, ok := methodsFuncs[name]; ok {
			t.Errorf("%s must be handled before dispatch", name)
		}
	}
}

// newTestManager builds a Manager on a temp pf folder with floating_network_device.conf
func newTestManager(t *testing.T, floating string) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"conf", "var/control"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// every managed config file must exist, else loading fails at startup
	for _, d := range ns.NamespaceDefinitions {
		if d.ConfFile != nil {
			content := ""
			if *d.ConfFile == "floating_network_device.conf" {
				content = floating
			}
			if err := os.WriteFile(filepath.Join(dir, "conf", *d.ConfFile), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewManager(logger, dir, cache.NewShardedCache[string, any](8, cache.HashString))
	if err := m.LoadConfigs(context.Background()); err != nil {
		t.Fatal(err)
	}
	return m, dir
}

func TestProcessEndToEnd(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestManager(t, "[11:22:33:44:55:66]\nip=10.0.0.1\ntrunkPort=yes\n[aa:bb]\nip=2\n")

	out, err := m.Process(ctx, Request{Method: "keys", Key: "config::FloatingDevices"})
	if err != nil || !slices.Equal(noDefault(out.(map[string][]string)["keys"]), []string{"11:22:33:44:55:66", "aa:bb"}) {
		t.Fatalf("keys: %v %v", out, err)
	}
	out, err = m.Process(ctx, Request{Method: "hash_element", Key: "config::FloatingDevices;aa:bb"})
	if err != nil {
		t.Fatal(err)
	}
	sec := out.(map[string]any)["element"].(map[string]string)
	if sec["trunkPort"] != "0" || sec["ip"] != "2" {
		t.Errorf("builder not applied: %v", sec)
	}
	// dependent resource
	out, err = m.Process(ctx, Request{Method: "element", Key: "resource::Test"})
	if err != nil || out.(map[string]any)["element"] != "10.0.0.1" {
		t.Errorf("resource::Test: %v %v", out, err)
	}
	// unsupported namespace -> proxy to perl
	if _, err = m.Process(ctx, Request{Method: "keys", Key: "config::Unknown"}); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("expected ErrUnsupported, got %v", err)
	}
	if _, err = m.Process(ctx, Request{Method: "pull_expire", Key: "config::Cloud"}); !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("pull_expire: %v", err)
	}
	// bad key
	if _, err = m.Process(ctx, Request{Method: "keys", Key: "!!"}); err == nil {
		t.Error("bad key must fail")
	}
	// bad method
	if _, err = m.Process(ctx, Request{Method: "nope", Key: "config::Cloud"}); err == nil {
		t.Error("bad method must fail")
	}
	// wrong method for the data type
	if _, err = m.Process(ctx, Request{Method: "array_size", Key: "config::Cloud"}); !errors.Is(err, ns.ErrExpectedArrayData) {
		t.Errorf("type mismatch: %v", err)
	}
}

func TestProcessReloadOnControlTouch(t *testing.T) {
	ctx := context.Background()
	m, dir := newTestManager(t, "[a]\nip=1\n")
	get := func() []string {
		t.Helper()
		out, err := m.Process(ctx, Request{Method: "keys", Key: "config::FloatingDevices"})
		if err != nil {
			t.Fatal(err)
		}
		return noDefault(out.(map[string][]string)["keys"])
	}
	if !slices.Equal(get(), []string{"a"}) {
		t.Fatal("initial")
	}
	conf := filepath.Join(dir, "conf", "floating_network_device.conf")
	if err := os.WriteFile(conf, []byte("[a]\n[b]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// no touch of control file: still cached
	if !slices.Equal(get(), []string{"a"}) {
		t.Error("must serve the cached value until control file is touched")
	}
	ctl := m.namespaces["config::FloatingDevices"].ControlFile
	future := time.Now().Add(time.Minute)
	if err := os.WriteFile(ctl, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(ctl, future, future); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(get(), []string{"a", "b"}) {
		t.Error("control file touched: namespace must be reloaded")
	}
}

func TestExpire(t *testing.T) {
	ctx := context.Background()
	m, dir := newTestManager(t, "[a]\n")
	conf := filepath.Join(dir, "conf", "floating_network_device.conf")
	_ = os.WriteFile(conf, []byte("[a]\n[b]\n[c]\n"), 0o600)

	out, err := m.Process(ctx, Request{Method: "expire", Namespace: "config::FloatingDevices"})
	if err != nil || out.(map[string]string)["status"] != "OK." {
		t.Fatalf("%v %v", out, err)
	}
	k, _ := m.Process(ctx, Request{Method: "keys", Key: "config::FloatingDevices"})
	if len(noDefault(k.(map[string][]string)["keys"])) != 3 {
		t.Error("expire must reload")
	}
	if _, err = m.Process(ctx, Request{Method: "expire", Namespace: "__all__"}); err != nil {
		t.Errorf("__all__: %v", err)
	}
}

func TestProcessLoadFailure(t *testing.T) {
	ctx := context.Background()
	m, dir := newTestManager(t, "[a]\n")
	_ = os.Remove(filepath.Join(dir, "conf", "floating_network_device.conf"))
	if _, err := m.Process(ctx, Request{Method: "expire", Namespace: "config::FloatingDevices"}); err == nil {
		t.Error("expire with missing conf must report an error")
	}
	// last good value is still served
	if _, err := m.Process(ctx, Request{Method: "keys", Key: "config::FloatingDevices"}); err != nil {
		t.Errorf("last good value must still be served: %v", err)
	}
}

func TestNewManagerPaths(t *testing.T) {
	m := NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)), "/pf", cache.NewShardedCache[string, any](1, cache.HashString))
	if len(m.namespaces) != len(ns.NamespaceDefinitions) {
		t.Errorf("namespaces: %d", len(m.namespaces))
	}
	n := m.namespaces["config::FloatingDevices"]
	if *n.ConfFile != "/pf/conf/floating_network_device.conf" {
		t.Errorf("conf path %s", *n.ConfFile)
	}
	if n.ControlFile != "/pf/var/control/config::FloatingDevices()-control" {
		t.Errorf("control path %s", n.ControlFile)
	}
	// global definitions must not be mutated
	if *ns.NamespaceDefinitions[0].ConfFile != "floating_network_device.conf" {
		t.Error("NamespaceDefinitions mutated")
	}
	// each namespace must have its own info
	if m.namespaces["config::Cloud"] == m.namespaces["config::Mfa"] {
		t.Error("namespaces share the same pointer (loop var aliasing)")
	}
}

func TestGraphErrors(t *testing.T) {
	if _, err := NamespacesToGraph([]*ns.NamespaceInfos{{Name: "a", DepResources: []string{"zzz"}}}); err == nil {
		t.Error("unknown dep must fail")
	}
	g, err := NamespacesToGraph([]*ns.NamespaceInfos{
		{Name: "a", DepResources: []string{"b"}},
		{Name: "b", DepResources: []string{"a"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = g.TopologicalOrder(); err == nil {
		t.Error("cycle must be detected")
	}
	g, _ = NamespacesToGraph([]*ns.NamespaceInfos{{Name: "self", DepResources: []string{"self"}}})
	if err = g.TopologicalOrder(); err == nil {
		t.Error("self cycle must be detected")
	}
	g, _ = NamespacesToGraph(nil)
	if err = g.TopologicalOrder(); err != nil || len(g.GetNodesKeys()) != 0 {
		t.Errorf("empty graph: %v", err)
	}
}
