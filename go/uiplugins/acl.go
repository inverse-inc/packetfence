package uiplugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// maximum nesting and size of a Can expression
const (
	maxCanDepth = 3
	maxCanItems = 16
)

// the target of an ACL rule, the admin role without its action, lowercase
// (eg: SYSLOG_READ is "read syslog", CONFIGURATION_MAIN_READ is
// "read configuration_main")
var canTargetRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// the most characters of an action, as the admin roles accept it
// (pfappserver::Form::Config::AdminRoles check_action): a longer one could be
// offered by the admin role editor and never saved
const maxActionLength = 64

// the built-in admin roles (pfconfig config::AdminRoles): a rule must not name
// one as an action ("access all" would be ALL), an admin role holding it would
// read as the built-in role
var reservedActions = map[string]bool{"ALL": true, "ALL_PF_ONLY": true, "NONE": true}

// Can is the ACL an admin needs, the JSON form of the acl.$can, acl.$some and
// acl.$every of the core views:
//
//	"read syslog"                                  acl.$can('read', 'syslog')
//	{"some": ["read syslog", "read system"]}       any of them
//	{"every": ["read syslog", "update syslog"]}    all of them
//
// "some" and "every" can be nested.
type Can struct {
	Rule  string
	Some  []Can
	Every []Can
}

func (c *Can) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &c.Rule)
	}
	var o struct {
		Some  []Can `json:"some"`
		Every []Can `json:"every"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&o); err != nil {
		return fmt.Errorf("a can is \"<verb> <target>\", {\"some\": [...]} or {\"every\": [...]}: %w", err)
	}
	c.Some, c.Every = o.Some, o.Every
	return nil
}

func (c Can) MarshalJSON() ([]byte, error) {
	switch {
	case c.Rule != "":
		return json.Marshal(c.Rule)
	case c.Some != nil:
		return json.Marshal(map[string][]Can{"some": c.Some})
	default:
		return json.Marshal(map[string][]Can{"every": c.Every})
	}
}

func (c *Can) validate(catalog *Catalog, depth int) error {
	set := 0
	for _, b := range []bool{c.Rule != "", c.Some != nil, c.Every != nil} {
		if b {
			set++
		}
	}
	if set != 1 {
		return errors.New("needs exactly one of \"<verb> <target>\", some or every")
	}
	if c.Rule != "" {
		parts := strings.Split(c.Rule, " ")
		if len(parts) != 2 || !canTargetRe.MatchString(parts[1]) {
			return fmt.Errorf("%q must be \"<verb> <target>\"", c.Rule)
		}
		if !slices.Contains(catalog.ACL.Verbs, parts[0]) {
			return fmt.Errorf("%q: unknown verb %q, one of %v", c.Rule, parts[0], catalog.ACL.Verbs)
		}
		role := Role(c.Rule)
		if reservedActions[role] {
			return fmt.Errorf("%q: %s is an admin role, not an action", c.Rule, role)
		}
		if len(role) > maxActionLength {
			return fmt.Errorf("%q: the action %s is longer than %d characters", c.Rule, role, maxActionLength)
		}
		return nil
	}
	if depth >= maxCanDepth {
		return fmt.Errorf("some/every nested more than %d levels", maxCanDepth)
	}
	list := c.Some
	if c.Every != nil {
		list = c.Every
	}
	if len(list) == 0 || len(list) > maxCanItems {
		return fmt.Errorf("some/every needs 1 to %d items", maxCanItems)
	}
	for i := range list {
		if err := list[i].validate(catalog, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks a Can against the ACL verbs of the catalog
func (c *Can) Validate(catalog *Catalog) error {
	return c.validate(catalog, 0)
}

// Role is the admin role of a rule "<verb> <target>", the reverse of the
// setupAcl of the admin UI: "read syslog" is SYSLOG_READ, "create-multiple
// users" is USERS_CREATE_MULTIPLE, "access <target>" is the role <TARGET>
// without an action.
func Role(rule string) string {
	verb, target, _ := strings.Cut(rule, " ")
	if verb == "access" {
		return strings.ToUpper(target)
	}
	return strings.ToUpper(target) + "_" + strings.ToUpper(strings.ReplaceAll(verb, "-", "_"))
}

// Allowed tells if the admin roles (the X-PacketFence-Admin-Roles of api-aaa)
// satisfy the Can, a nil Can allows everything
func (c *Can) Allowed(roles map[string]bool) bool {
	switch {
	case c == nil:
		return true
	case c.Rule != "":
		return roles[Role(c.Rule)]
	case c.Some != nil:
		for i := range c.Some {
			if c.Some[i].Allowed(roles) {
				return true
			}
		}
		return false
	case c.Every != nil:
		for i := range c.Every {
			if !c.Every[i].Allowed(roles) {
				return false
			}
		}
		return len(c.Every) > 0
	}
	return false // an empty Can: deny, like the admin UI
}

// APIMethod is the path of an API method of the manifest, relative to
// /api/v1/plugin/<name>/ (the plugin service), and for the write methods the ACL needed to offer it:
//
//	"config/syslog_forwarder/{id}"
//	{"path": "config/syslog_forwarder/{id}", "can": "delete syslog"}
type APIMethod struct {
	Path string
	Can  *Can
}

func (a *APIMethod) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &a.Path)
	}
	var o struct {
		Path string `json:"path"`
		Can  *Can   `json:"can"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&o); err != nil {
		return fmt.Errorf("an api method is a path or {\"path\": ..., \"can\": ...}: %w", err)
	}
	a.Path, a.Can = o.Path, o.Can
	return nil
}

func (a APIMethod) MarshalJSON() ([]byte, error) {
	if a.Can == nil {
		return json.Marshal(a.Path)
	}
	return json.Marshal(struct {
		Path string `json:"path"`
		Can  *Can   `json:"can"`
	}{a.Path, a.Can})
}

// rules calls fn with each rule ("<verb> <target>") of a Can, through its
// nested some and every. A nil Can has no rule.
func (c *Can) rules(fn func(rule string)) {
	if c == nil {
		return
	}
	if c.Rule != "" {
		fn(c.Rule)
		return
	}
	for i := range c.Some {
		c.Some[i].rules(fn)
	}
	for i := range c.Every {
		c.Every[i].rules(fn)
	}
}

// rules calls fn with each rule of the cans of the manifest: menu.can, the
// api methods, the fields and the tabs of the form
func (m *Manifest) rules(fn func(rule string)) {
	m.Menu.Can.rules(fn)
	for _, a := range m.API {
		a.Can.rules(fn)
	}
	for _, field := range m.Form.Fields {
		field.Can.rules(fn)
	}
	for _, tab := range m.Form.Tabs {
		tab.Can.rules(fn)
		for _, field := range tab.Fields {
			field.Can.rules(fn)
		}
	}
}

// Targets are the targets the cans of the manifest name (eg: SYSLOG for
// "read syslog")
func (m *Manifest) Targets() map[string]bool {
	targets := map[string]bool{}
	m.rules(func(rule string) {
		_, target, _ := strings.Cut(rule, " ")
		targets[strings.ToUpper(target)] = true
	})
	return targets
}

// Actions are the admin role actions the cans of the manifest name (Role of
// each rule, eg: SYSLOG_READ for "read syslog"), sorted. Unlike ActionsFor
// these are only the actions the manifest names, held by the admin or not,
// core actions or actions of the plugin's own.
func (m *Manifest) Actions() []string {
	actions := map[string]bool{}
	m.rules(func(rule string) { actions[Role(rule)] = true })
	list := make([]string, 0, len(actions))
	for action := range actions {
		list = append(list, action)
	}
	sort.Strings(list)
	return list
}

// ActionsFor are the actions of the admin on the targets the manifest names,
// exactly the actions a rule "<verb> <target>" can be (Role) for a verb of
// the catalog the manifest was validated with: <TARGET>_<VERB>, or <TARGET>
// for an access role. USERS_READ belongs to the target users,
// USERS_SOURCES_READ does not (it is the target users_sources).
func (m *Manifest) ActionsFor(c *Catalog, actions map[string]bool) []string {
	roles := map[string]bool{}
	for target := range m.Targets() {
		for _, verb := range c.ACL.Verbs {
			roles[Role(verb+" "+strings.ToLower(target))] = true
		}
	}
	list := []string{}
	for action, ok := range actions {
		if ok && roles[action] {
			list = append(list, action)
		}
	}
	sort.Strings(list)
	return list
}
