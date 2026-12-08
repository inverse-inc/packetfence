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

// the built-in admin roles (pfconfig config::AdminRoles): a rule must not name
// one as an action ("access all" would be ALL), an admin role holding it would
// read as the built-in role
var reservedActions = map[string]bool{"ALL": true, "ALL_PF_ONLY": true, "NONE": true}

// a verb of the actions a plugin ships (manifest "actions"): lowercase letters
// and digits, no "_" so that PLUGIN_<ID>_<VERB> reads one way only
var ownVerbRe = regexp.MustCompile(`^[a-z][a-z0-9]{0,31}$`)

// the most actions a plugin ships, and PacketFence rules that grant one
const (
	maxOwnActions = 16
	maxGrantedBy  = 16
)

// PluginAction is an admin role action a plugin ships. The manifest names its
// verb only ("read"), the action is OwnAction of the plugin id and the verb
// (PLUGIN_KIT_READ): the actions of two plugins never overlap. An admin holds
// it when an admin role gives it, with the role ALL, or when the admin holds
// one of the PacketFence actions of grantedBy ("read system").
type PluginAction struct {
	GrantedBy []string `json:"grantedBy,omitempty"`
}

// ActionPrefix is what the actions of a plugin start with: PLUGIN_<ID>_, the
// id in upper case, its "-" as "_"
func ActionPrefix(id string) string {
	return "PLUGIN_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_")) + "_"
}

// OwnAction is the admin role action of a verb a plugin ships:
// PLUGIN_<ID>_<VERB>
func OwnAction(id, verb string) string {
	return ActionPrefix(id) + strings.ToUpper(verb)
}

// is a rule a verb of the plugin ("read"), not a PacketFence rule
// ("read system")
func isOwnRule(rule string) bool {
	return !strings.Contains(rule, " ")
}

// Can is the ACL an admin needs, the JSON form of the acl.$can, acl.$some and
// acl.$every of the core views:
//
//	"read syslog"                                  acl.$can('read', 'syslog')
//	"read"                                         an action of the plugin (PluginAction)
//	{"some": ["read", "read system"]}              any of them
//	{"every": ["read syslog", "update syslog"]}    all of them
//
// "some" and "every" can be nested.
type Can struct {
	Rule  string
	Some  []Can
	Every []Can
	// the action of a rule that is a verb of the plugin, set by bind
	// (ParseManifest): without it such a rule allows nobody
	own string
}

// bind gives the rules that are verbs of the plugin their action
func (c *Can) bind(id string) {
	if c == nil {
		return
	}
	if c.Rule != "" && isOwnRule(c.Rule) {
		c.own = OwnAction(id, c.Rule)
	}
	for i := range c.Some {
		c.Some[i].bind(id)
	}
	for i := range c.Every {
		c.Every[i].bind(id)
	}
}

// role is the admin role action of a rule
func (c *Can) role() string {
	if isOwnRule(c.Rule) {
		return c.own // "" when not bound: held by nobody
	}
	return Role(c.Rule)
}

// validRule checks a PacketFence rule "<verb> <target>"
func validRule(catalog *Catalog, rule string) error {
	parts := strings.Split(rule, " ")
	if len(parts) != 2 || !canTargetRe.MatchString(parts[1]) {
		return fmt.Errorf("%q must be \"<verb> <target>\"", rule)
	}
	if !slices.Contains(catalog.ACL.Verbs, parts[0]) {
		return fmt.Errorf("%q: unknown verb %q, one of %v", rule, parts[0], catalog.ACL.Verbs)
	}
	role := Role(rule)
	if reservedActions[role] {
		return fmt.Errorf("%q: %s is an admin role, not an action", rule, role)
	}
	// only a plugin gives these, with a verb of its own
	if role == "PLUGIN" || strings.HasPrefix(role, "PLUGIN_") {
		return fmt.Errorf("%q: %s is an action of a plugin, a plugin names its own with the verb alone (actions)", rule, role)
	}
	return nil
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
		return fmt.Errorf("a can is \"<verb> <target>\", \"<verb>\" (an action of the plugin), {\"some\": [...]} or {\"every\": [...]}: %w", err)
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

func (c *Can) validate(catalog *Catalog, own map[string]PluginAction, depth int) error {
	set := 0
	for _, b := range []bool{c.Rule != "", c.Some != nil, c.Every != nil} {
		if b {
			set++
		}
	}
	if set != 1 {
		return errors.New("needs exactly one of \"<verb> <target>\", \"<verb>\", some or every")
	}
	if c.Rule != "" {
		if isOwnRule(c.Rule) {
			if _, found := own[c.Rule]; !found {
				return fmt.Errorf("%q is not an action of the plugin (actions), a PacketFence rule is \"<verb> <target>\"", c.Rule)
			}
			return nil
		}
		return validRule(catalog, c.Rule)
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
		if err := list[i].validate(catalog, own, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks a Can against the ACL verbs of the catalog and the actions
// the plugin ships (own)
func (c *Can) Validate(catalog *Catalog, own map[string]PluginAction) error {
	return c.validate(catalog, own, 0)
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

// Allowed tells if the actions of the admin (Manifest.Effective: the actions
// of the plugin granted by a PacketFence action are among them) satisfy the
// Can, a nil Can allows everything
func (c *Can) Allowed(roles map[string]bool) bool {
	switch {
	case c == nil:
		return true
	case c.Rule != "":
		role := c.role()
		return role != "" && roles[role]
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

// rules calls fn with each rule ("<verb> <target>", or "<verb>" for an action
// of the plugin) of a Can, through its nested some and every. A nil Can has
// no rule.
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

// cans calls fn with each can of the manifest: menu.can, the api methods, the
// fields and the tabs of the form, the routes of a bundle. Some are nil.
func (m *Manifest) cans(fn func(c *Can)) {
	fn(m.Menu.Can)
	for name := range m.API {
		fn(m.API[name].Can)
	}
	for i := range m.Form.Fields {
		fn(m.Form.Fields[i].Can)
	}
	for i := range m.Form.Tabs {
		fn(m.Form.Tabs[i].Can)
		for j := range m.Form.Tabs[i].Fields {
			fn(m.Form.Tabs[i].Fields[j].Can)
		}
	}
	if m.Bundle != nil {
		for i := range m.Bundle.Routes {
			fn(m.Bundle.Routes[i].Can)
		}
	}
}

// bind gives the rules of the manifest that are verbs of the plugin their
// action (ParseManifest)
func (m *Manifest) bind() {
	m.cans(func(c *Can) { c.bind(m.ID) })
}

// Targets are the PacketFence targets the cans of the manifest name (eg:
// SYSLOG for "read syslog")
func (m *Manifest) Targets() map[string]bool {
	targets := map[string]bool{}
	m.cans(func(c *Can) {
		c.rules(func(rule string) {
			if _, target, found := strings.Cut(rule, " "); found {
				targets[strings.ToUpper(target)] = true
			}
		})
	})
	return targets
}

// OwnActions are the admin role actions the plugin ships (OwnAction of each
// verb of "actions", eg: PLUGIN_KIT_READ), sorted, held by the admin or not.
func (m *Manifest) OwnActions() []string {
	list := make([]string, 0, len(m.Actions))
	for verb := range m.Actions {
		list = append(list, OwnAction(m.ID, verb))
	}
	sort.Strings(list)
	return list
}

// Effective are the actions of an admin as the cans of this manifest see
// them: the admin's, and each action of the plugin a PacketFence action of
// its grantedBy gives. The actions given are not changed.
func (m *Manifest) Effective(actions map[string]bool) map[string]bool {
	if len(m.Actions) == 0 {
		return actions
	}
	effective := make(map[string]bool, len(actions)+len(m.Actions))
	for action, held := range actions {
		effective[action] = held
	}
	for verb, a := range m.Actions {
		for _, rule := range a.GrantedBy {
			if actions[Role(rule)] {
				effective[OwnAction(m.ID, verb)] = true
				break
			}
		}
	}
	return effective
}

// Held are the verbs of the actions of the plugin the admin holds (Effective),
// sorted: what the admin UI checks a rule "<verb>" with
func (m *Manifest) Held(actions map[string]bool) []string {
	effective := m.Effective(actions)
	list := []string{}
	for verb := range m.Actions {
		if effective[OwnAction(m.ID, verb)] {
			list = append(list, verb)
		}
	}
	sort.Strings(list)
	return list
}

// MenuAllowed tells if the admin satisfies menu.can: the page is listed, its
// bundle served, the plugin called
func (m *Manifest) MenuAllowed(actions map[string]bool) bool {
	return m.Menu.Can.Allowed(m.Effective(actions))
}

// ActionsFor are the actions the plugin is told the admin holds: the actions
// of the plugin (Effective), and the admin's on the PacketFence targets the
// cans of the manifest name, exactly the actions a rule "<verb> <target>" can
// be (Role) for a verb of the catalog the manifest was validated with:
// <TARGET>_<VERB>, or <TARGET> for an access role. USERS_READ belongs to the
// target users, USERS_SOURCES_READ does not (it is the target users_sources).
// The targets of grantedBy are not among them: the plugin checks its own
// action.
func (m *Manifest) ActionsFor(c *Catalog, actions map[string]bool) []string {
	roles := map[string]bool{}
	for target := range m.Targets() {
		for _, verb := range c.ACL.Verbs {
			roles[Role(verb+" "+strings.ToLower(target))] = true
		}
	}
	for _, action := range m.OwnActions() {
		roles[action] = true
	}
	list := []string{}
	for action, ok := range m.Effective(actions) {
		if ok && roles[action] {
			list = append(list, action)
		}
	}
	sort.Strings(list)
	return list
}
