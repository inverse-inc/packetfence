package configapi

import (
	"reflect"
	"testing"

	"github.com/inverse-inc/packetfence/go/configstore"
)

func TestRequiredWhen(t *testing.T) {
	s := &Schema{Fields: []Field{
		{Name: "dhcpd", Type: "string"},
		{Name: "dns", Type: "string", RequiredMessage: "Please specify the DNS.", RequiredWhen: func(fif func(string) string) bool { return fif("dhcpd") == "enabled" }},
	}}

	for _, c := range []struct {
		params map[string]any
		errs   []FieldError
	}{
		{map[string]any{"dhcpd": "enabled"}, []FieldError{{Field: "dns", Message: "Please specify the DNS."}}},
		{map[string]any{"dhcpd": "enabled", "dns": ""}, []FieldError{{Field: "dns", Message: "Please specify the DNS."}}},
		{map[string]any{"dhcpd": "enabled", "dns": "1.1.1.1"}, nil},
		{map[string]any{"dhcpd": "disabled"}, nil},
		// a missing or null input is "" (match_when)
		{map[string]any{}, nil},
		{map[string]any{"dhcpd": nil}, nil},
	} {
		_, errs := s.Validate(c.params)
		if !reflect.DeepEqual(errs, c.errs) {
			t.Errorf("%v: got %v, want %v", c.params, errs, c.errs)
		}
	}

	if meta := s.Meta(nil, false)["dns"].(map[string]any); meta["required"] != false {
		t.Errorf("OPTIONS required of dns: got %v", meta["required"])
	}
}

func TestValidateOnly(t *testing.T) {
	s := &Schema{Fields: []Field{
		{Name: "id", Type: "string"},
		{Name: "network", Type: "string", Required: true, ValidateOnly: true},
	}}

	if _, errs := s.Validate(map[string]any{"id": "x"}); len(errs) != 1 {
		t.Errorf("validate without network: got %v", errs)
	}

	if got := s.Format(configstore.Item{"id": "x", "network": "x"}); !reflect.DeepEqual(got, map[string]any{"id": "x"}) {
		t.Errorf("Format: got %v", got)
	}

	if _, ok := s.Meta(nil, false)["network"]; !ok {
		t.Error("network is not in the OPTIONS")
	}
}
