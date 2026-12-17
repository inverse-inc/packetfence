package switchtypes

import (
	"sort"
	"testing"
)

func TestListsSorted(t *testing.T) {
	// the lookups search them: the generator writes them sorted
	if !sort.StringsAreSorted(Types) || !sort.StringsAreSorted(Vendors) {
		t.Fatal("Types and Vendors must be sorted: run addons/dev-helpers/gen-go-switch-types.pl")
	}
}

func TestLookups(t *testing.T) {
	for _, tc := range []struct {
		name           string
		isType, vendor bool
	}{
		{"Cisco", false, true},
		{"Generic", true, true},
		{"Cisco::Cisco_IOS_15_0", true, false},
		{"Cisco::Mine", false, false},
		{"Template", false, false},
		{"cisco", false, false},
		{"", false, false},
	} {
		if got := IsType(tc.name); got != tc.isType {
			t.Errorf("IsType(%q) = %v, want %v", tc.name, got, tc.isType)
		}

		if got := IsVendor(tc.name); got != tc.vendor {
			t.Errorf("IsVendor(%q) = %v, want %v", tc.name, got, tc.vendor)
		}
	}
}
