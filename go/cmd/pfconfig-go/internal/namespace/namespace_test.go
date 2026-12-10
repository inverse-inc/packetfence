package namespace

import (
	"errors"
	"slices"
	"testing"
)

func TestType(t *testing.T) {
	tests := map[string]NamespaceType{
		"config::Foo":     NamespaceConfig,
		"resource::Foo":   NamespaceResource,
		"interfaces::x":   NamespaceInterfaces,
		"FilterEngine::A": NamespaceFilterEngine,
		"other":           NamespaceUnknown,
		"":                NamespaceUnknown,
		"xconfig::Foo":    NamespaceUnknown,
	}
	for name, want := range tests {
		if got := (&NamespaceInfos{Name: name}).Type(); got != want {
			t.Errorf("Type(%q)=%v want %v", name, got, want)
		}
	}
}

func TestGetHashDataFrom(t *testing.T) {
	if _, err := GetHashDataFrom("str"); !errors.Is(err, ErrExpectedHashData) {
		t.Errorf("got %v", err)
	}
	if _, err := GetHashDataFrom(nil); !errors.Is(err, ErrExpectedHashData) {
		t.Errorf("got %v", err)
	}
	var nilp *HashData
	if _, err := GetHashDataFrom(nilp); !errors.Is(err, ErrExpectedNonNilData) {
		t.Errorf("got %v", err)
	}
	in := NewHashData(map[string]map[string]string{"a": {"k": "v"}}, []string{"a"})
	out, err := GetHashDataFrom(in)
	if err != nil || out.Sections["a"]["k"] != "v" || !slices.Equal(out.SectionsOrdered, []string{"a"}) {
		t.Errorf("bad copy %v %v", out, err)
	}
}

func TestConstructors(t *testing.T) {
	e := NewEmptyHashData()
	if e.Sections == nil || e.SectionsOrdered == nil || len(e.Sections) != 0 {
		t.Error("empty hash data must have non-nil empty containers")
	}
	if NewScalarData("x").Value != "x" {
		t.Error("scalar")
	}
	if !slices.Equal(NewArrayData([]string{"a"}).Values, []string{"a"}) {
		t.Error("array")
	}
}

func TestDefaultBuildFromConf(t *testing.T) {
	in := NewHashData(map[string]map[string]string{"s": {}}, []string{"s"})
	out, err := DefaultBuildFromConf(&BuildData{Data: in})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := out.(*HashData); !ok {
		t.Errorf("got %T", out)
	}
	if _, err := DefaultBuildFromConf(&BuildData{Data: 3}); err == nil {
		t.Error("expected error on bad data")
	}
}

func TestBuildFloatingDevices(t *testing.T) {
	in := NewHashData(map[string]map[string]string{
		"a": {"trunkPort": "yes", "ip": "1.1.1.1"},
		"b": {"trunkPort": "disabled"},
		"c": {},
		"d": {"trunkPort": "Y"},
		"e": {"trunkPort": "weird"},
	}, []string{"a", "b", "c", "d", "e"})
	out, err := BuildFloatingDevices(&BuildData{Data: in})
	if err != nil {
		t.Fatal(err)
	}
	h := out.(*HashData)
	want := map[string]string{"a": "1", "b": "0", "c": "0", "d": "1", "e": "0"}
	for s, w := range want {
		if got := h.Sections[s]["trunkPort"]; got != w {
			t.Errorf("section %s trunkPort=%q want %q", s, got, w)
		}
	}
	if h.Sections["a"]["ip"] != "1.1.1.1" {
		t.Error("other keys must be preserved")
	}
	if !slices.Equal(h.SectionsOrdered, in.SectionsOrdered) {
		t.Error("order must be preserved")
	}
}

func TestBuildFloatingDevicesErrors(t *testing.T) {
	if _, err := BuildFloatingDevices(&BuildData{Data: nil}); !errors.Is(err, ErrExpectedHashData) {
		t.Errorf("got %v", err)
	}
	out, err := BuildFloatingDevices(&BuildData{Data: NewEmptyHashData()})
	if err != nil || len(out.(*HashData).Sections) != 0 {
		t.Errorf("empty conf: %v %v", out, err)
	}
}

func TestBuildTest(t *testing.T) {
	if _, err := BuildTest(&BuildData{Deps: map[string]any{}}); err == nil {
		t.Error("missing dep must fail")
	}
	if _, err := BuildTest(&BuildData{Deps: map[string]any{"config::FloatingDevices": "x"}}); !errors.Is(err, ErrExpectedHashData) {
		t.Errorf("got %v", err)
	}
	fd := NewHashData(map[string]map[string]string{"11:22:33:44:55:66": {"ip": "10.0.0.1"}}, nil)
	out, err := BuildTest(&BuildData{Deps: map[string]any{"config::FloatingDevices": fd}})
	if err != nil || out.(*ScalarData).Value != "10.0.0.1" {
		t.Errorf("got %v %v", out, err)
	}
	// missing section: empty value, no panic
	out, err = BuildTest(&BuildData{Deps: map[string]any{"config::FloatingDevices": NewEmptyHashData()}})
	if err != nil || out.(*ScalarData).Value != "" {
		t.Errorf("got %v %v", out, err)
	}
}

func TestDefinitionsSane(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range NamespaceDefinitions {
		if seen[d.Name] {
			t.Errorf("duplicate namespace %s", d.Name)
		}
		seen[d.Name] = true
		if d.Type() == NamespaceUnknown {
			t.Errorf("%s has unknown type", d.Name)
		}
		if d.Build == nil {
			t.Errorf("%s has no build func", d.Name)
		}
		if d.Type() == NamespaceConfig && d.ConfFile == nil {
			t.Errorf("%s has no conf file", d.Name)
		}
	}
	for _, d := range NamespaceDefinitions {
		for _, dep := range d.DepResources {
			if !seen[dep] {
				t.Errorf("%s depends on unknown %s", d.Name, dep)
			}
		}
	}
}
