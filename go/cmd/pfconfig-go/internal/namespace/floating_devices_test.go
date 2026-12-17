package namespace

import (
	"errors"
	"testing"
)

// Perl config::FloatingDevices: trunkPort =~ /^\s*(y|yes|true|enabled|1)\s*$/i ? '1' : '0'
func TestBuildFloatingDevicesTrunkPortLikePerl(t *testing.T) {
	cases := map[string]string{
		"y": "1", "Y": "1", "yes": "1", "YES": "1", "true": "1", "True": "1",
		"enabled": "1", "ENABLED": "1", "1": "1",
		" yes ": "1", "\tenabled\t": "1",
		"enable": "0", // not in the Perl regex
		"on":     "0", "no": "0", "n": "0", "false": "0", "disabled": "0", "0": "0",
		"": "0", " ": "0", "2": "0", "yess": "0", "y es": "0", "11": "0",
	}
	sections := map[string]map[string]string{}
	order := []string{}
	for v := range cases {
		name := "s[" + v + "]"
		sections[name] = map[string]string{"trunkPort": v}
		order = append(order, name)
	}
	out, err := BuildFloatingDevices(&BuildData{Data: NewHashData(sections, order)})
	if err != nil {
		t.Fatal(err)
	}
	h := out.(*HashData)
	for v, want := range cases {
		if got := h.Sections["s["+v+"]"]["trunkPort"]; got != want {
			t.Errorf("trunkPort=%q -> %q, want %q", v, got, want)
		}
	}
}

func TestBuildFloatingDevicesTrunkPortKeyCase(t *testing.T) {
	// only the exact key "trunkPort" is normalized; other keys untouched
	in := NewHashData(map[string]map[string]string{"a": {"trunkport": "yes"}}, []string{"a"})
	out, err := BuildFloatingDevices(&BuildData{Data: in})
	if err != nil {
		t.Fatal(err)
	}
	sec := out.(*HashData).Sections["a"]
	if sec["trunkport"] != "yes" || sec["trunkPort"] != "0" {
		t.Errorf("got %v", sec)
	}
}

func TestBuildFloatingDevicesNilPointer(t *testing.T) {
	var h *HashData
	if _, err := BuildFloatingDevices(&BuildData{Data: h}); !errors.Is(err, ErrExpectedNonNilData) {
		t.Errorf("got %v", err)
	}
}

func TestIsErrorFromNamespace(t *testing.T) {
	for _, e := range allErrors {
		if !IsErrorFromNamespace(e) {
			t.Errorf("%v", e)
		}
		if !IsErrorFromNamespace(errors.Join(errors.New("ctx"), e)) {
			t.Errorf("wrapped %v", e)
		}
	}
	if IsErrorFromNamespace(errors.New("other")) || IsErrorFromNamespace(nil) {
		t.Error("foreign error must not match")
	}
	if IsErrorFromNamespace(NewErrMissingDep("x")) {
		t.Error("missing dep is not a data error")
	}
}

func TestErrorMessagesDistinct(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range allErrors {
		if seen[e.Error()] {
			t.Errorf("duplicate error message %q", e.Error())
		}
		seen[e.Error()] = true
	}
}

func TestTypeEdge(t *testing.T) {
	for name, want := range map[string]NamespaceType{
		"config::":       NamespaceConfig,
		"Config::Cloud":  NamespaceUnknown,
		"configX::Cloud": NamespaceUnknown,
		"":               NamespaceUnknown,
		"resource::x":    NamespaceResource,
	} {
		n := NamespaceInfos{Name: name}
		if got := n.Type(); got != want {
			t.Errorf("%q: %v want %v", name, got, want)
		}
	}
}
