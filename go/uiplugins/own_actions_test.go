package uiplugins

import (
	"reflect"
	"strings"
	"testing"
)

// a manifest plugin (a page from the manifest) with actions of its own, some
// granted by PacketFence actions
const ownManifest = `{
  "manifestVersion": 1,
  "id": "kit-a",
  "title": {"en": "Kit"},
  "actions": {
    "read": {"grantedBy": ["read system", "read nodes"]},
    "write": {"grantedBy": ["update system"]},
    "audit": {}
  },
  "menu": {"area": "status", "can": {"some": ["read", "read reports"]}},
  "template": "bundle",
  "bundle": {"hostApi": 1, "mounts": ["page"],
    "routes": [
      {"path": "/write/*", "can": "write"},
      {"methods": ["GET"], "path": "/audit", "can": {"every": ["audit", "read"]}},
      {"methods": ["GET", "OPTIONS", "POST", "DELETE"], "path": "/*", "can": "read"}
    ]}
}`

func ownTestManifest(t *testing.T, manifest string) *Manifest {
	t.Helper()
	m, err := ParseManifest([]byte(manifest))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(DefaultCatalog, m.ID); err != nil {
		t.Fatal(err)
	}
	return m
}

func actionsOf(list string) map[string]bool {
	actions := map[string]bool{}
	for _, a := range strings.Split(list, ",") {
		if a != "" {
			actions[a] = true
		}
	}
	return actions
}

// the action of a verb is PLUGIN_<ID>_<VERB>
func TestOwnActionName(t *testing.T) {
	for _, c := range []struct{ id, verb, want string }{
		{"kit", "read", "PLUGIN_KIT_READ"},
		{"kit-a", "runtests", "PLUGIN_KIT_A_RUNTESTS"},
		{"kit_a", "x2", "PLUGIN_KIT_A_X2"},
	} {
		if got := OwnAction(c.id, c.verb); got != c.want {
			t.Errorf("OwnAction(%q, %q) = %q, want %q", c.id, c.verb, got, c.want)
		}
	}
	m := ownTestManifest(t, ownManifest)
	if got, want := m.OwnActions(), []string{"PLUGIN_KIT_A_AUDIT", "PLUGIN_KIT_A_READ", "PLUGIN_KIT_A_WRITE"}; !reflect.DeepEqual(got, want) {
		t.Errorf("OwnActions() = %v, want %v", got, want)
	}
}

// an admin holds an action of the plugin from an admin role, or from a
// PacketFence action that grants it
func TestEffectiveActions(t *testing.T) {
	m := ownTestManifest(t, ownManifest)
	for _, c := range []struct {
		actions string
		held    []string
		sent    []string
	}{
		{"", []string{}, []string{}},
		{"SYSTEM_READ", []string{"read"}, []string{"PLUGIN_KIT_A_READ"}},
		{"NODES_READ", []string{"read"}, []string{"PLUGIN_KIT_A_READ"}},
		{"SYSTEM_UPDATE", []string{"write"}, []string{"PLUGIN_KIT_A_WRITE"}},
		{"SYSTEM_READ,SYSTEM_UPDATE", []string{"read", "write"}, []string{"PLUGIN_KIT_A_READ", "PLUGIN_KIT_A_WRITE"}},
		{"PLUGIN_KIT_A_WRITE", []string{"write"}, []string{"PLUGIN_KIT_A_WRITE"}},
		{"PLUGIN_KIT_A_AUDIT,REPORTS_READ,REPORTS_UPDATE,USERS_READ", []string{"audit"}, []string{"PLUGIN_KIT_A_AUDIT", "REPORTS_READ", "REPORTS_UPDATE"}},
		// the actions of another plugin are not this one's
		{"PLUGIN_KIT_READ,PLUGIN_KIT_B_READ,PLUGIN_KIT_A_READX", []string{}, []string{}},
	} {
		given := actionsOf(c.actions)
		if got := m.Held(given); !reflect.DeepEqual(got, c.held) {
			t.Errorf("Held(%q) = %v, want %v", c.actions, got, c.held)
		}
		if got := m.ActionsFor(DefaultCatalog, given); !reflect.DeepEqual(got, c.sent) {
			t.Errorf("ActionsFor(%q) = %v, want %v", c.actions, got, c.sent)
		}
		if !reflect.DeepEqual(given, actionsOf(c.actions)) {
			t.Errorf("the actions given were changed: %v", given)
		}
	}
	// grantedBy is not a target of the manifest: its actions are not sent
	if targets := m.Targets(); !reflect.DeepEqual(targets, map[string]bool{"REPORTS": true}) {
		t.Errorf("Targets() = %v", targets)
	}
}

// the route of a request decides the can it needs: the first that matches,
// none is a refusal
func TestBundleRoutes(t *testing.T) {
	m := ownTestManifest(t, ownManifest)
	const reader, writer, auditor = "SYSTEM_READ", "SYSTEM_READ,SYSTEM_UPDATE", "SYSTEM_READ,PLUGIN_KIT_A_AUDIT"
	for _, c := range []struct {
		method, path, actions string
		allowed               bool
	}{
		{"GET", "/config", reader, true},
		{"GET", "/", reader, true},
		{"OPTIONS", "/threads/1", reader, true},
		{"POST", "/chat", reader, true}, // a POST that needs the read action only
		{"DELETE", "/threads/1", reader, true},
		{"PUT", "/threads/1", reader, false},   // no route for PUT outside /write/
		{"PUT", "/threads/1", writer, false},   // whoever asks
		{"PATCH", "/threads/1", writer, false}, //
		{"POST", "/write/settings", reader, false},
		{"POST", "/write/settings", writer, true},
		{"PATCH", "/write/settings", writer, true},
		{"GET", "/write/pending", reader, false}, // the first route decides, not the next that would allow
		{"GET", "/write/pending", writer, true},
		{"GET", "/write", reader, false}, // /write/ for a router that adds the "/" at the end: under "/write/*"
		{"GET", "/write", writer, true},
		{"GET", "/writes", reader, true}, // "/write/*" is under /write/
		// an encoded "/": a separator here, the inside of a part for a
		// router that splits before decoding. The can of both routes
		{"POST", "/write%2Fsettings", reader, false}, // /write/*, matched once decoded
		{"POST", "/write%2Fsettings", writer, true},
		{"POST", "/%77rite/settings", reader, false},
		{"GET", "/files/site%2Fa", reader, true}, // the same route either way
		{"GET", "/files/a%20b", reader, true},
		// a "\\": a separator for some
		{"POST", "/write%5Csettings", reader, false},
		{"POST", "/write%5csettings", writer, true},
		{"GET", "/files%5C..%5Cwrite", writer, false},
		// as a lenient router reads the path: the can of each route it gives
		{"POST", "/WRITE/settings", reader, false}, // /write/* for a router that ignores the case
		{"POST", "/Write/Settings", reader, false},
		{"POST", "/WRITE/settings", writer, true},
		{"POST", "/write;x/settings", reader, false}, // ";parameters" some routers ignore
		{"POST", "/write;x/settings", writer, true},
		{"POST", "/WRITE;x/settings/", reader, false},
		{"GET", "/AUDIT", reader, false}, // /audit needs audit too
		{"GET", "/audit/", reader, false},
		{"GET", "/Audit/", auditor, true},
		{"GET", "/audit;v=1", reader, false},
		{"GET", "/auditx", reader, true}, // not /audit, however it is read
		{"GET", "/write/", reader, false},
		{"GET", "/write/", writer, true},
		{"POST", "//write/settings", writer, false}, // an empty part: refused
		{"POST", "/a//b", reader, false},
		{"GET", "/threads/", reader, true}, // a trailing "/" is fine
		{"GET", "/audit", reader, false},
		{"GET", "/audit", auditor, true},
		{"GET", "/audit", "PLUGIN_KIT_A_AUDIT", false}, // menu.can
		{"POST", "/audit", reader, true},               // the route of /audit is GET only: the next one
		{"GET", "/config", "", false},
		{"GET", "/config", "PLUGIN_KIT_A_WRITE", false}, // menu.can
		{"GET", "/config", "PLUGIN_KIT_A_READ", true},
		{"GET", "/config", "REPORTS_READ", false}, // menu.can passes, the route needs read
		{"TRACE", "/config", reader, false},
	} {
		err := AllowedPassthrough(m, c.method, c.path, actionsOf(c.actions))
		if (err == nil) != c.allowed {
			t.Errorf("%s %s with %q: allowed %v, want %v (%v)", c.method, c.path, c.actions, err == nil, c.allowed, err)
		}
	}
	// a write is one by its method, whatever its route asks: refused on a
	// read-only member
	for method, write := range map[string]bool{"GET": false, "OPTIONS": false, "POST": true, "PUT": true, "PATCH": true, "DELETE": true} {
		if got := IsWrite(m, method, "/chat"); got != write {
			t.Errorf("IsWrite(%s) = %v, want %v", method, got, write)
		}
	}
}

// RoutesOf: the route of the path as written first, then the ones of its
// lenient readings
func TestRoutesOf(t *testing.T) {
	m := ownTestManifest(t, ownManifest)
	paths := func(routes []*BundleRoute) string {
		list := []string{}
		for _, route := range routes {
			if route == nil {
				list = append(list, "none")
				continue
			}
			list = append(list, route.Path)
		}
		return strings.Join(list, " ")
	}
	for _, c := range []struct{ method, path, want string }{
		{"GET", "/config", "/*"},
		{"GET", "/write/x", "/write/*"},
		{"GET", "/WRITE/x", "/* /write/*"},
		{"GET", "/write;a=b/x", "/* /write/*"},
		{"GET", "/audit/", "/* /audit"},
		{"GET", "/AUDIT", "/* /audit"},
		{"POST", "/AUDIT", "/*"}, // the route of /audit is GET only
		{"GET", "/write/", "/write/* /*"},
		{"PUT", "/config", "none"},
		{"PUT", "/WRITE/x", "none"},            // no route as written
		{"GET", "/write", "/* /write/*"},       // /write/ for a router that adds the "/" at the end
		{"GET", "/config/..;/write/x", "none"}, // /write/x once the parameters are removed, then cleaned
		{"GET", "/.;/write/x", "none"},
		{"GET", "/config/;a/x", "none"}, // an empty part without its parameters
		{"GET", "/a//b", "none"},
		{"GET", "/", "/*"},
		{"GET", "/write%2Fx", "/write/* /*"},
		{"GET", "/WRITE%2fx", "/* /write/*"},
		{"GET", "/write%5Cx", "/* /write/*"},
		{"GET", "/files/site%2Fa", "/*"},
		{"GET", "/a%5C..%5Cb", "none"},
		{"GET", "/a%zz", "none"},
	} {
		if got := paths(RoutesOf(m, c.method, c.path)); got != c.want {
			t.Errorf("RoutesOf(%s %s) = %s, want %s", c.method, c.path, got, c.want)
		}
	}

	// a narrow route open to the readers before the rest: what a router
	// would not read as under it needs the can of the rest
	open := ownTestManifest(t, strings.Replace(ownManifest,
		`{"path": "/write/*", "can": "write"},`, `{"methods": ["GET"], "path": "/public/*", "can": "read"}, {"methods": ["GET"], "path": "/*", "can": "write"},`, 1))
	const reader, writer = "SYSTEM_READ", "SYSTEM_READ,SYSTEM_UPDATE"
	for _, c := range []struct {
		path, actions string
		allowed       bool
	}{
		{"/public/secret", reader, true},
		{"/public/a;b", reader, true},
		{"/public/", reader, false}, // /public for a router that ignores the "/" at the end: the rest
		{"/public/", writer, true},
		{"/public%2Fsecret", reader, false}, // the file "public/secret" of /{file}
		{"/public%2fsecret", reader, false},
		{"/public%2Fsecret", writer, true},
		{"/secret", reader, false},
		{"/PUBLIC/secret", reader, false},
	} {
		err := AllowedPassthrough(open, "GET", c.path, actionsOf(c.actions))
		if (err == nil) != c.allowed {
			t.Errorf("GET %s with %q: allowed %v, want %v (%v)", c.path, c.actions, err == nil, c.allowed, err)
		}
	}

	// a reading without a route is refused: the handler a router would give
	// it to (GET /{file} for /public%2Fsecret) is one no route opens
	lone := ownTestManifest(t, strings.Replace(ownManifest,
		`{"methods": ["GET", "OPTIONS", "POST", "DELETE"], "path": "/*", "can": "read"}`, `{"methods": ["GET"], "path": "/public/*", "can": "read"}, {"methods": ["GET"], "path": "/status", "can": "read"}`, 1))
	// the "/" at the end goes both ways: /admin is /admin/ for some routers
	slash := ownTestManifest(t, strings.Replace(ownManifest,
		`{"path": "/write/*", "can": "write"},`, `{"path": "/admin/", "can": "write"},`, 1))
	for _, c := range []struct {
		m             *Manifest
		path, actions string
		allowed       bool
	}{
		{lone, "/public/secret", reader, true},
		{lone, "/public/a%2Fb", reader, true},
		{lone, "/public%2Fsecret", reader, false},
		{lone, "/public%2Fsecret", writer, false},
		{lone, "/public%5Csecret", reader, false},
		{lone, "/public/", reader, false}, // /public has no route
		{lone, "/status", reader, true},   // /status/ may have none
		{lone, "/status/", reader, false},
		{slash, "/admin/", reader, false},
		{slash, "/admin", reader, false},
		{slash, "/ADMIN", reader, false},
		{slash, "/admin", writer, true},
		{slash, "/admins", reader, true},
		{slash, "/config/..;/admin/", writer, false},
	} {
		err := AllowedPassthrough(c.m, "GET", c.path, actionsOf(c.actions))
		if (err == nil) != c.allowed {
			t.Errorf("GET %s with %q: allowed %v, want %v (%v)", c.path, c.actions, err == nil, c.allowed, err)
		}
	}
}

func TestOwnActionsValidation(t *testing.T) {
	replace := func(old, new string) string {
		if !strings.Contains(ownManifest, old) {
			t.Fatalf("no %q in the manifest", old)
		}
		return strings.Replace(ownManifest, old, new, 1)
	}
	for name, manifest := range map[string]string{
		"a verb with _":            replace(`"audit": {}`, `"audit_log": {}`),
		"a verb in upper case":     replace(`"audit": {}`, `"Audit": {}`),
		"a verb with a target":     replace(`"audit": {}`, `"audit kit": {}`),
		"grantedBy an own verb":    replace(`["update system"]`, `["read"]`),
		"grantedBy an admin role":  replace(`["update system"]`, `["access all"]`),
		"grantedBy unknown verb":   replace(`["update system"]`, `["fix system"]`),
		"grantedBy a plugin's":     replace(`["update system"]`, `["read plugin_kit"]`),
		"a can not declared":       replace(`"can": "write"}`, `"can": "configure"}`),
		"a can on a plugin action": replace(`"can": "write"}`, `"can": "write plugin_kit_a"}`),
		"no routes":                ownManifest[:strings.Index(ownManifest, `,`+"\n"+`    "routes"`)] + `}}`,
		"empty routes":             ownManifest[:strings.Index(ownManifest, `"routes"`)] + `"routes": []}}`,
		"a route without can":      replace(`{"path": "/write/*", "can": "write"}`, `{"path": "/write/*"}`),
		"a relative route":         replace(`"/write/*"`, `"write/*"`),
		"a pattern in the middle":  replace(`"/write/*"`, `"/write/*/x"`),
		"a partial pattern":        replace(`"/write/*"`, `"/write*"`),
		"a .. route":               replace(`"/write/*"`, `"/write/../*"`),
		"a route with a query":     replace(`"/write/*"`, `"/write?x=1"`),
		"an unknown method":        replace(`["GET"]`, `["TRACE"]`),
		"a method in lower case":   replace(`["GET"]`, `["get"]`),
		"a method twice":           replace(`["GET"]`, `["GET", "GET"]`),
		"no method at all":         replace(`["GET"]`, `[]`),
		"an unknown route key":     replace(`{"path": "/write/*", "can": "write"}`, `{"path": "/write/*", "can": "write", "public": true}`),
		"an unknown action key":    replace(`"audit": {}`, `"audit": {"label": "x"}`),
	} {
		m, err := ParseManifest([]byte(manifest))
		if err == nil {
			err = m.Validate(DefaultCatalog, "kit-a")
		}
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the shared actions of the plugins are gone: a rule cannot name them
	for _, rule := range []string{"read plugin", "write plugin"} {
		if err := (&Can{Rule: rule}).Validate(DefaultCatalog, nil); err == nil {
			t.Errorf("%q was accepted", rule)
		}
	}
}

// a rule that is a verb of the plugin, in a manifest that was not parsed
// (ParseManifest binds it to its plugin), allows nobody
func TestOwnRuleUnbound(t *testing.T) {
	c := &Can{Rule: "read"}
	if c.Allowed(map[string]bool{"READ": true, "_READ": true, "": true, "PLUGIN_KIT_READ": true}) {
		t.Error("an unbound rule allowed an admin")
	}
}

// the actions of an own verb work on the pages made from the manifest too
func TestOwnActionsManifestPage(t *testing.T) {
	manifest := strings.Replace(pluginManifest, `"menu":`, `"actions": {"manage": {"grantedBy": ["delete syslog"]}}, "menu":`, 1)
	manifest = strings.Replace(manifest, `"can": "update syslog"`, `"can": "manage"`, 1)
	if !strings.Contains(manifest, `"can": "manage"`) {
		t.Fatal("the manifest of the tests has no update can to replace")
	}
	m := ownTestManifest(t, manifest)
	path := strings.Replace(m.API["update"].Path, "{id}", "a", 1)
	for actions, allowed := range map[string]bool{
		"SYSLOG_READ":                     false,
		"SYSLOG_READ,SYSLOG_UPDATE":       false,
		"SYSLOG_READ,SYSLOG_DELETE":       true,
		"SYSLOG_READ,PLUGIN_ACME_MANAGE":  true,
		"SYSLOG_READ,PLUGIN_ACME2_MANAGE": false,
	} {
		if err := Allowed(m, "PATCH", "/"+strings.TrimPrefix(path, "/"), actionsOf(actions)); (err == nil) != allowed {
			t.Errorf("PATCH with %q: allowed %v, want %v (%v)", actions, err == nil, allowed, err)
		}
	}
}

// two plugins whose actions would have the same names: one is kept
func TestDropActionClashes(t *testing.T) {
	registrations := map[string]Registration{}
	for _, name := range []string{"kit", "kit-a", "kit_a", "kita", "kit-a-b", "kit_a_b", "kit-a_b"} {
		registrations[name] = Registration{Name: name, Host: "127.0.0.1", Port: 1}
	}
	dropped := DropActionClashes(registrations)
	if want := []string{"kit-a_b", "kit_a", "kit_a_b"}; !reflect.DeepEqual(dropped, want) {
		t.Errorf("dropped %v, want %v", dropped, want)
	}
	for _, name := range []string{"kit", "kit-a", "kita", "kit-a-b"} {
		if _, found := registrations[name]; !found {
			t.Errorf("%s was dropped", name)
		}
	}
	if len(registrations) != 4 {
		t.Errorf("kept %v", registrations)
	}
}
