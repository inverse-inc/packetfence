package uiplugins

import (
	"reflect"
	"testing"
)

// the plugin only gets the actions of the targets its manifest names, matched
// exactly: users is not users_sources
func TestActionsForExact(t *testing.T) {
	m := &Manifest{Menu: Menu{Can: &Can{Some: []Can{{Rule: "read users"}, {Rule: "access syslog"}}}}}
	actions := map[string]bool{
		"USERS_READ":              true,
		"USERS_CREATE_MULTIPLE":   true,
		"USERS_SOURCES_READ":      true,
		"USERS_ROLES_READ":        true,
		"USERSX_READ":             true,
		"USERS":                   true,
		"SYSLOG":                  true,
		"SYSLOG_READ":             true,
		"USERS_SET_ACCESS_LEVEL":  true,
		"CONFIGURATION_MAIN_READ": true,
		"USERS_DELETE":            false,
	}
	got := m.ActionsFor(DefaultCatalog, actions)
	want := []string{"SYSLOG", "SYSLOG_READ", "USERS", "USERS_CREATE_MULTIPLE", "USERS_READ", "USERS_SET_ACCESS_LEVEL"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ActionsFor: got %v, want %v", got, want)
	}
}

// the actions follow the catalog the manifest was validated with: a verb only
// a custom catalog has is passed when that catalog is used
func TestActionsForCatalog(t *testing.T) {
	custom := *DefaultCatalog
	custom.ACL.Verbs = append(append([]string{}, DefaultCatalog.ACL.Verbs...), "approve")
	m := &Manifest{Menu: Menu{Can: &Can{Rule: "approve widgets"}}}
	actions := map[string]bool{"WIDGETS_APPROVE": true}
	if got := m.ActionsFor(DefaultCatalog, actions); len(got) != 0 {
		t.Errorf("ActionsFor(DefaultCatalog): got %v, want none", got)
	}
	if got, want := m.ActionsFor(&custom, actions), []string{"WIDGETS_APPROVE"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ActionsFor(custom): got %v, want %v", got, want)
	}
}

// Roles returns the admin roles a Can expression names, deduped + sorted.
// Covers nil, single leaf, nested Some, nested Every, deep nesting, dedup
// of repeated rules.
func TestCanRoles(t *testing.T) {
	for _, tc := range []struct {
		name string
		can  *Can
		want []string
	}{
		{"nil returns empty", nil, []string{}},
		{"single rule", &Can{Rule: "read syslog"}, []string{"SYSLOG_READ"}},
		{"access verb drops suffix", &Can{Rule: "access system"}, []string{"SYSTEM"}},
		{"some OR",
			&Can{Some: []Can{{Rule: "read syslog"}, {Rule: "write syslog"}}},
			[]string{"SYSLOG_READ", "SYSLOG_WRITE"},
		},
		{"every AND",
			&Can{Every: []Can{{Rule: "read users"}, {Rule: "create users"}}},
			[]string{"USERS_CREATE", "USERS_READ"},
		},
		{"nested some+every",
			&Can{Some: []Can{
				{Rule: "read syslog"},
				{Every: []Can{{Rule: "read users"}, {Rule: "write users"}}},
			}},
			[]string{"SYSLOG_READ", "USERS_READ", "USERS_WRITE"},
		},
		{"dedup repeated rule",
			&Can{Some: []Can{{Rule: "read syslog"}, {Rule: "read syslog"}}},
			[]string{"SYSLOG_READ"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.can.Roles()
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Roles() = %v, want %v", got, tc.want)
			}
		})
	}
}

// AdminRoles unions roles across Menu.Can + API + Form fields + Form tabs,
// deduped and sorted. The admin-role editor consumes this to surface
// plugin-declared roles.
func TestManifestAdminRoles(t *testing.T) {
	m := &Manifest{
		Menu: Menu{Can: &Can{Rule: "read widgets"}},
		API: map[string]APIMethod{
			"delete": {Path: "widgets/{id}", Can: &Can{Rule: "delete widgets"}},
			"update": {Path: "widgets/{id}", Can: &Can{Rule: "update widgets"}},
		},
		Form: Form{
			Fields: []Field{{Namespace: "n", Can: &Can{Rule: "read widgets"}}}, // dedup
			Tabs: []Tab{{
				Title:  Text{"en": "x"},
				Can:    &Can{Rule: "access widgets_admin"},
				Fields: []Field{{Namespace: "y", Can: &Can{Rule: "write widgets"}}},
			}},
		},
	}
	want := []string{"WIDGETS_ADMIN", "WIDGETS_DELETE", "WIDGETS_READ", "WIDGETS_UPDATE", "WIDGETS_WRITE"}
	if got := m.AdminRoles(); !reflect.DeepEqual(got, want) {
		t.Errorf("AdminRoles() = %v, want %v", got, want)
	}
}

func TestManifestAdminRolesEmpty(t *testing.T) {
	m := &Manifest{}
	if got := m.AdminRoles(); len(got) != 0 {
		t.Errorf("empty manifest AdminRoles() = %v, want empty", got)
	}
}
