package configapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gorm.io/gorm"
)

// fakeNodeCategories gives the node roles of node_categories.json of the
// fixtures (the node_category table of the server of the capture) as the
// node roles of the database
func fakeNodeCategories(t *testing.T, dir string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "node_categories.json"))
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	if err := json.Unmarshal(b, &names); err != nil {
		t.Fatal(err)
	}

	saved := filterEngineNodeCategories
	filterEngineNodeCategories = func(context.Context, **gorm.DB) []string { return names }
	t.Cleanup(func() { filterEngineNodeCategories = saved })
}

// sortFilterEngineHashOrder sorts what Perl lists in hash order in the
// responses of the filter engines: the allowed lists of OPTIONS and the
// allowed_values of the siblings of the fields of the conditions
func sortFilterEngineHashOrder(body any) {
	sortAllowed(body)
	sortAllowedValues(body)
}

func sortAllowedValues(v any) {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			if l, ok := e.([]any); ok && k == "allowed_values" {
				sortByValue(l)
			}

			sortAllowedValues(e)
		}
	case []any:
		for _, e := range v {
			sortAllowedValues(e)
		}
	}
}

func sortByValue(l []any) {
	value := func(e any) string {
		m, _ := e.(map[string]any)
		return conditionString(m["value"])
	}

	for i := 1; i < len(l); i++ {
		for j := i; j > 0 && value(l[j]) < value(l[j-1]); j-- {
			l[j], l[j-1] = l[j-1], l[j]
		}
	}
}

// fakeRadiusAttributes gives the radius_attributes of radius_attributes.json
// of the fixtures (the radius_configuration of pf.conf of the server of the
// capture) as the radius_attributes of pf.conf
func fakeRadiusAttributes(t *testing.T, dir string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "radius_attributes.json"))
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	if err := json.Unmarshal(b, &names); err != nil {
		t.Fatal(err)
	}

	saved := filterEngineRadiusAttributes
	filterEngineRadiusAttributes = func(context.Context) []string { return names }
	t.Cleanup(func() { filterEngineRadiusAttributes = saved })
}
