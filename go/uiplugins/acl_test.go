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

// Targets are the PacketFence targets every can of the manifest names, through
// nested some and every; OwnActions the actions the plugin ships
func TestManifestActions(t *testing.T) {
	m := &Manifest{
		ID:      "kit-a",
		Actions: map[string]PluginAction{"read": {}, "runtests": {GrantedBy: []string{"read nodes"}}},
		Menu: Menu{Can: &Can{Some: []Can{
			{Rule: "read widgets"},
			{Rule: "read"},
			{Every: []Can{{Rule: "read system"}, {Rule: "create-multiple users"}}},
		}}},
		API: map[string]APIMethod{
			"list":   {Path: "widgets"},
			"delete": {Path: "widgets/{id}", Can: &Can{Rule: "delete widgets"}},
			"update": {Path: "widgets/{id}", Can: &Can{Rule: "update widgets"}},
		},
		Form: Form{
			Fields: []Field{{Namespace: "n", Can: &Can{Rule: "read widgets"}}},
			Tabs: []Tab{{
				Title:  Text{"en": "x"},
				Can:    &Can{Rule: "access widgets_admin"},
				Fields: []Field{{Namespace: "y", Can: &Can{Rule: "write widgets"}}},
			}},
		},
	}
	want := []string{"PLUGIN_KIT_A_READ", "PLUGIN_KIT_A_RUNTESTS"}
	if got := m.OwnActions(); !reflect.DeepEqual(got, want) {
		t.Errorf("OwnActions() = %v, want %v", got, want)
	}
	wantTargets := map[string]bool{"SYSTEM": true, "USERS": true, "WIDGETS": true, "WIDGETS_ADMIN": true}
	if got := m.Targets(); !reflect.DeepEqual(got, wantTargets) {
		t.Errorf("Targets() = %v, want %v", got, wantTargets)
	}
	if got := (&Manifest{}).OwnActions(); got == nil || len(got) != 0 {
		t.Errorf("OwnActions() of an empty manifest = %#v, want an empty list", got)
	}
}

// a rule cannot name a built-in admin role as an action
func TestCanReservedActions(t *testing.T) {
	catalog := DefaultCatalog
	for _, rule := range []string{"access all", "access none", "access all_pf_only"} {
		if err := (&Can{Rule: rule}).Validate(catalog, nil); err == nil {
			t.Errorf("%q was accepted", rule)
		}
	}
	for _, rule := range []string{"access widgets", "read all", "read widgets"} {
		if err := (&Can{Rule: rule}).Validate(catalog, nil); err != nil {
			t.Errorf("%q was refused: %s", rule, err)
		}
	}
}
