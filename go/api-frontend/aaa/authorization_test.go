package aaa

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/inverse-inc/go-utils/log"
)

func TestTokenAuthorizationMiddlewareIsAuthorized(t *testing.T) {
	ctx := log.LoggerNewContext(context.Background())

	m := NewTokenAuthorizationMiddleware(NewMemTokenBackend(1*time.Second, 1*time.Second, []string{}))

	var res bool
	var err error

	// Test a valid GET
	res, err = m.IsAuthorized(ctx, "GET", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesRead": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	// Test the role suffix override
	res, err = m.IsAuthorized(ctx, "POST", "/api/v1/nodes/network_graph", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesRead": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	res, err = m.IsAuthorized(ctx, "GET", "/api/v1/current_user", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesRead": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	// Test a search POST
	res, err = m.IsAuthorized(ctx, "POST", "/api/v1/nodes/search", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesRead": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	// Test a valid GET with a parameter
	res, err = m.IsAuthorized(ctx, "GET", "/api/v1/node/00:11:22:33:44:55", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesRead": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	// Test a valid POST
	res, err = m.IsAuthorized(ctx, "POST", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesCreate": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	// Test a valid PUT
	res, err = m.IsAuthorized(ctx, "PUT", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesUpdate": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	// Test a valid PATCH
	res, err = m.IsAuthorized(ctx, "PATCH", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesUpdate": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	// Test a valid DELETE
	res, err = m.IsAuthorized(ctx, "DELETE", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesDelete": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	// Test an invalid GET
	res, err = m.IsAuthorized(ctx, "GET", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"SystemRead": true,
		},
	})

	if res {
		t.Error("Request was authorized although it should haven't gone through, error:", err)
	}

	// Test an invalid POST
	res, err = m.IsAuthorized(ctx, "POST", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"SystemRead": true,
		},
	})

	if res {
		t.Error("Request was authorized although it should haven't gone through, error:", err)
	}

	// Test an invalid PUT
	res, err = m.IsAuthorized(ctx, "PUT", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"SystemRead": true,
		},
	})

	if res {
		t.Error("Request was authorized although it should haven't gone through, error:", err)
	}

	// Test an invalid PATCH
	res, err = m.IsAuthorized(ctx, "PATCH", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"SystemRead": true,
		},
	})

	if res {
		t.Error("Request was authorized although it should haven't gone through, error:", err)
	}

	// Test an invalid DELETE
	res, err = m.IsAuthorized(ctx, "DELETE", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"SystemRead": true,
		},
	})

	if res {
		t.Error("Request was authorized although it should haven't gone through, error:", err)
	}

	// Test empty roles
	res, err = m.IsAuthorized(ctx, "GET", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{},
	})

	if res {
		t.Error("Request was authorized although it should haven't gone through, error:", err)
	}

	// Test valid universal tenant ID
	res, err = m.IsAuthorized(ctx, "DELETE", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesDelete": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	// Test valid scoped tenant ID
	res, err = m.IsAuthorized(ctx, "DELETE", "/api/v1/nodes", &TokenInfo{
		AdminRoles: map[string]bool{
			"NodesDelete": true,
		},
	})

	if !res {
		t.Error("Request was unauthorized although it should have gone through, error:", err)
	}

	_, err = m.isAuthorizedAdminActions(ctx, "GET", "/api/v1.1/reports", map[string]bool{"REPORTS_READ": true})

	if err != nil {
		t.Error("Request was not authorized although it should have gone through, error:", err)
	}

}

func TestTokenAuthorizationMiddlewareBearerRequestIsAuthorized(t *testing.T) {
	ctx := log.LoggerNewContext(context.Background())

	backend := NewMemTokenBackend(1*time.Second, 1*time.Second, []string{})
	m := NewTokenAuthorizationMiddleware(backend)

	token := "wow-such-beauty-token"

	// Test inexistant token
	req, _ := http.NewRequest("GET", "/api/v1/users", nil)
	addBearerTokenToTestRequest(req, token)

	res, err := m.BearerRequestIsAuthorized(ctx, req)

	if res {
		t.Error("Unauthenticated request has succeeded instead of failing", err)
	}

	// Test valid token with valid role
	backend.StoreTokenInfo(token, &TokenInfo{
		AdminRoles: map[string]bool{
			"UsersRead": true,
		},
	})

	res, err = m.BearerRequestIsAuthorized(ctx, req)

	if !res {
		t.Error("Authenticated request has failed instead of succeeding", err)
	}

	backend.StoreTokenInfo(token, &TokenInfo{
		AdminRoles: map[string]bool{
			"UsersRead": true,
		},
	})

	addBearerTokenToTestRequest(req, token)

	res, err = m.BearerRequestIsAuthorized(ctx, req)

	if !res {
		t.Error("Authenticated request has failed instead of succeeding", err)
	}

	if req.Header.Get("X-PacketFEnce-Admin-Roles") != "UsersRead" {
		t.Error("Didn't set the admin roles header properly")
	}

	backend.StoreTokenInfo(token, &TokenInfo{
		AdminRoles: map[string]bool{
			"UsersRead": true,
		},
	})

	addBearerTokenToTestRequest(req, token)

	res, err = m.BearerRequestIsAuthorized(ctx, req)

	if !res {
		t.Error("Authenticated request has failed instead of succeeding", err)
	}

	// Test valid token with invalid role
	req, _ = http.NewRequest("POST", "/api/v1/users", nil)

	res, err = m.BearerRequestIsAuthorized(ctx, req)

	if res {
		t.Error("Unauthenticated request has succeeded instead of failing", err)
	}

}

// With a token cookie and an Authorization header, the cookie is the token
// that is checked: what comes after gets that one, not the other
func TestBearerRequestIsAuthorizedPassesTheCheckedToken(t *testing.T) {
	ctx := log.LoggerNewContext(context.Background())
	backend := NewMemTokenBackend(1*time.Second, 1*time.Second, []string{})
	m := NewTokenAuthorizationMiddleware(backend)
	backend.StoreTokenInfo("cookie-token", &TokenInfo{Username: "bob", AdminRoles: map[string]bool{"ALL": true}})

	req, _ := http.NewRequest("GET", "/api/v1/users", nil)
	req.AddCookie(&http.Cookie{Name: "token", Value: "cookie-token"})
	addBearerTokenToTestRequest(req, "another-token")
	if ok, err := m.BearerRequestIsAuthorized(ctx, req); !ok {
		t.Fatal("the request of the cookie token is refused", err)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer cookie-token" || req.Header.Get("X-PacketFence-Username") != "bob" {
		t.Errorf("Authorization %q for %q", got, req.Header.Get("X-PacketFence-Username"))
	}

	// without a cookie the header is the token, left as it is
	backend.StoreTokenInfo("header-token", &TokenInfo{Username: "bob", AdminRoles: map[string]bool{"ALL": true}})
	req, _ = http.NewRequest("GET", "/api/v1/users", nil)
	addBearerTokenToTestRequest(req, "header-token")
	if ok, err := m.BearerRequestIsAuthorized(ctx, req); !ok || req.Header.Get("Authorization") != "Bearer header-token" {
		t.Errorf("header token: %v %v %q", ok, err, req.Header.Get("Authorization"))
	}
}

// the actions of the API paths that are not core actions are held by nobody,
// and the admin role form refuses them (pfappserver::Form::Config::AdminRoles
// check_action): it accepts the core actions and the ones of the plugins,
// PLUGIN_<ID>_<VERB>. A path entry with a role named PLUGIN_... would be
// accepted there: this test fails. They are also the action of a method
// (_READ, _CREATE, _UPDATE, _DELETE) on what a core action already names.
func TestPathActions(t *testing.T) {
	ctx := log.LoggerNewContext(context.Background())
	core := CoreActions(ctx)
	if len(core) == 0 {
		t.Fatal("no core action")
	}
	suffixes := []string{"_READ", "_CREATE", "_UPDATE", "_DELETE"}
	bases := map[string]bool{}
	for action := range core {
		for _, suffix := range suffixes {
			if base, found := strings.CutSuffix(action, suffix); found {
				bases[base] = true
			}
		}
	}
	actions := PathActions()
	for _, action := range []string{"SYSTEM_READ", "NODES_READ", "REPORTS_DELETE", "CONFIGURATION_MAIN_DELETE", "PFCRON_DELETE", "ADMIN_API_AUDIT_LOG_CREATE"} {
		if !actions[action] {
			t.Errorf("%s is not a path action", action)
		}
	}
	notCore := 0
	for action := range actions {
		// the actions of the plugins are PLUGIN_<ID>_<VERB>, the admin role
		// form accepts them all: none can be the action of a path
		if strings.HasPrefix(action, "PLUGIN_") {
			t.Errorf("%s: a path asks for an action named as the ones of the plugins", action)
		}
		if core[action] {
			continue
		}
		notCore++
		known := false
		for _, suffix := range suffixes {
			if base, found := strings.CutSuffix(action, suffix); found && bases[base] {
				known = true
			}
		}
		if !known {
			t.Errorf("%s: a path asks for it, no core action names what it is on", action)
		}
	}
	if notCore == 0 {
		t.Error("every path action is a core action: REPORTS_DELETE was expected not to be")
	}
}

// Session: the session of a token as the backend of api-aaa knows it now,
// nil once it is over
func TestSession(t *testing.T) {
	saved := sessionBackend.Load()
	defer sessionBackend.Store(saved)
	sessionBackend.Store(nil)
	if Session("token") != nil {
		t.Error("a session without a backend")
	}
	backend := NewMemTokenBackend(200*time.Millisecond, 1*time.Second, []string{})
	SetSessionBackend(backend)
	backend.StoreTokenInfo("token", &TokenInfo{Username: "bob", AdminRoles: map[string]bool{"ALL": true}})
	if session := Session("token"); session == nil || session.Username != "bob" || !session.AdminRoles["ALL"] {
		t.Errorf("the session of the token: %+v", session)
	}
	if Session("another") != nil || Session("") != nil {
		t.Error("a session for an unknown token")
	}
	// reading it does not extend it
	time.Sleep(150 * time.Millisecond)
	Session("token")
	time.Sleep(150 * time.Millisecond)
	if Session("token") != nil {
		t.Error("the session is not over after its expiration")
	}

	req, _ := http.NewRequest("GET", "/api/v1/users", nil)
	addBearerTokenToTestRequest(req, "header-token")
	if RequestToken(req) != "header-token" {
		t.Errorf("the token of the Authorization header: %q", RequestToken(req))
	}
	req.AddCookie(&http.Cookie{Name: "token", Value: "cookie-token"})
	if RequestToken(req) != "cookie-token" {
		t.Errorf("the token of the cookie: %q", RequestToken(req))
	}
}

func addBearerTokenToTestRequest(r *http.Request, token string) {
	r.Header.Set("Authorization", "Bearer "+token)
}

func BenchmarkIsAuthorizedAdminActionsStatic(b *testing.B) {
	ctx := log.LoggerNewContext(context.Background())

	m := NewTokenAuthorizationMiddleware(NewMemTokenBackend(1*time.Second, 1*time.Second, []string{}))
	for n := 0; n < b.N; n++ {
		m.isAuthorizedAdminActions(ctx, "GET", "/api/v1/nodes", map[string]bool{"NODES_READ": true})
	}
}

func BenchmarkIsAuthorizedAdminActionsDynamic(b *testing.B) {
	ctx := log.LoggerNewContext(context.Background())

	m := NewTokenAuthorizationMiddleware(NewMemTokenBackend(1*time.Second, 1*time.Second, []string{}))
	for n := 0; n < b.N; n++ {
		m.isAuthorizedAdminActions(ctx, "GET", "/api/v1/node/00:11:22:33:44:55", map[string]bool{"NODES_READ": true})
	}
}

func TestPftestAdminRoleMapping(t *testing.T) {
	ctx := log.LoggerNewContext(context.Background())

	m := NewTokenAuthorizationMiddleware(NewMemTokenBackend(1*time.Second, 1*time.Second, []string{}))

	// PFTEST_CREATE is the role POST /api/v1/pftest/* maps to via the
	// explicit pathAdminRolesMap entry — not the SYSTEM fall-through.
	for _, path := range []string{
		"/api/v1/pftest/authentication",
		"/api/v1/pftest/profile_filter",
		"/api/v1/pftest/cluster/authentication",
		"/api/v1/pftest/cluster/profile_filter",
	} {
		if _, err := m.isAuthorizedAdminActions(ctx, "POST", path, map[string]bool{"PFTEST_CREATE": true}); err != nil {
			t.Errorf("POST %s with PFTEST_CREATE should be authorized, error: %s", path, err)
		}

		if _, err := m.isAuthorizedAdminActions(ctx, "POST", path, map[string]bool{"SERVICES_READ": true}); err == nil {
			t.Errorf("POST %s with only SERVICES_READ must be denied", path)
		}

		// SYSTEM_CREATE used to be the implicit fall-through requirement;
		// the explicit PFTEST mapping must take precedence.
		if _, err := m.isAuthorizedAdminActions(ctx, "POST", path, map[string]bool{"SYSTEM_CREATE": true}); err == nil {
			t.Errorf("POST %s with SYSTEM_CREATE must be denied now that PFTEST is explicit", path)
		}
	}
}

// Any admin can list the UI plugins and reach them (the UI filters their
// menus, the api handler checks the can of the manifests), this does not need
// pfconfig, unlike the test above
func TestUiPluginsAllowedToAnyAdmin(t *testing.T) {
	ctx := context.Background()
	m := &TokenAuthorizationMiddleware{}
	for _, roles := range []map[string]bool{{}, {"NODES_READ": true}} {
		for _, c := range []struct{ method, path string }{
			{"GET", "/api/v1/plugins"},
			{"GET", "/api/v1/plugin/acme/items"},
			{"POST", "/api/v1/plugin/acme/items"},
			{"DELETE", "/api/v1/plugin/acme/items/a"},
		} {
			if res, err := m.isAuthorizedAdminActions(ctx, c.method, c.path, roles); !res {
				t.Errorf("%s %s was unauthorized, error: %v", c.method, c.path, err)
			}
		}
	}
	// the other paths keep their admin role
	if res, _ := m.isAuthorizedAdminActions(ctx, "GET", "/api/v1/config/admin_roles", map[string]bool{"NODES_READ": true}); res {
		t.Error("/api/v1/config/admin_roles was authorized without ADMIN_ROLES_READ")
	}
	// the plugin actions are with the admin roles, for the admin role editor
	if res, _ := m.isAuthorizedAdminActions(ctx, "GET", "/api/v1/config/admin_roles/plugin_actions", map[string]bool{"NODES_READ": true, "SYSTEM_READ": true}); res {
		t.Error("/api/v1/config/admin_roles/plugin_actions was authorized without ADMIN_ROLES_READ")
	}
	if res, err := m.isAuthorizedAdminActions(ctx, "GET", "/api/v1/config/admin_roles/plugin_actions", map[string]bool{"ADMIN_ROLES_READ": true}); !res {
		t.Errorf("/api/v1/config/admin_roles/plugin_actions was not authorized with ADMIN_ROLES_READ: %v", err)
	}
	// the list is matched exactly: a path that only starts with it falls to
	// the SYSTEM role
	// the UI code of a bundle plugin: any admin, the handler checks menu.can
	for _, path := range []string{"/api/v1/plugins/acme/bundle.js", "/api/v1/plugins/a-b-c/bundle.js"} {
		if res, err := m.isAuthorizedAdminActions(ctx, "GET", path, map[string]bool{"NODES_READ": true}); !res {
			t.Errorf("%s was not authorized to any admin: %v", path, err)
		}
	}
	// erasing what a plugin stored: SYSTEM_UPDATE, whatever the method
	for _, method := range []string{"DELETE", "GET"} {
		if res, _ := m.isAuthorizedAdminActions(ctx, method, "/api/v1/plugins/acme/data", map[string]bool{"NODES_READ": true, "SYSTEM_READ": true, "SYSTEM_DELETE": true}); res {
			t.Errorf("%s /api/v1/plugins/acme/data was authorized without SYSTEM_UPDATE", method)
		}
	}
	if res, err := m.isAuthorizedAdminActions(ctx, "DELETE", "/api/v1/plugins/acme/data", map[string]bool{"SYSTEM_UPDATE": true}); !res {
		t.Errorf("DELETE /api/v1/plugins/acme/data was not authorized with SYSTEM_UPDATE: %v", err)
	}
	for _, path := range []string{"/api/v1/pluginsX", "/api/v1/plugins/../config/admin_roles", "/api/v1/plugins/x",
		"/api/v1/plugins/Acme/bundle.js", "/api/v1/plugins/a_b/bundle.js", "/api/v1/plugins/acme/bundle.jsx", "/api/v1/plugins/../bundle.js", "/api/v1/plugins/a/b/bundle.js"} {
		if res, _ := m.isAuthorizedAdminActions(ctx, "GET", path, map[string]bool{"NODES_READ": true}); res {
			t.Errorf("%s was authorized to any admin", path)
		}
		if res, err := m.isAuthorizedAdminActions(ctx, "GET", path, map[string]bool{"SYSTEM_READ": true}); !res {
			t.Errorf("%s was not authorized with SYSTEM_READ: %v", path, err)
		}
	}
}

func TestPkiAdminRoleMapping(t *testing.T) {
	ctx := log.LoggerNewContext(context.Background())

	m := NewTokenAuthorizationMiddleware(NewMemTokenBackend(1*time.Second, 1*time.Second, []string{}))

	for _, c := range []struct {
		method, path, role string
	}{
		{"GET", "/api/v1/pki/certs", "PKI_READ"},
		{"POST", "/api/v1/pki/certs/search", "PKI_READ"},
		{"GET", "/api/v1/pki/cert/3", "PKI_READ"},
		{"POST", "/api/v1/pki/cert/3/download", "PKI_CREATE"},
		{"POST", "/api/v1/pki/cert/3/email", "PKI_CREATE"},
		{"POST", "/api/v1/pki/certs", "PKI_CREATE"},
		{"PATCH", "/api/v1/pki/profile/1", "PKI_UPDATE"},
		{"DELETE", "/api/v1/pki/cert/3/1", "PKI_DELETE"},
		{"GET", "/api/v1/pki/scepservers", "PKI_READ"},
	} {
		if _, err := m.isAuthorizedAdminActions(ctx, c.method, c.path, map[string]bool{c.role: true}); err != nil {
			t.Errorf("%s %s with %s should be authorized, error: %s", c.method, c.path, c.role, err)
		}

		// The PKI API used to fall through to the SYSTEM role
		systemRole := "SYSTEM" + c.role[len("PKI"):]
		if _, err := m.isAuthorizedAdminActions(ctx, c.method, c.path, map[string]bool{systemRole: true}); err == nil {
			t.Errorf("%s %s with %s must be denied", c.method, c.path, systemRole)
		}
	}

	// Building a PKCS#12 with the private key is not a read
	for _, path := range []string{"/api/v1/pki/cert/3/download", "/api/v1/pki/cert/3/email"} {
		if _, err := m.isAuthorizedAdminActions(ctx, "POST", path, map[string]bool{"PKI_READ": true}); err == nil {
			t.Errorf("POST %s with only PKI_READ must be denied", path)
		}
	}
}

// An admin with the role ALL holds the actions of the admin UI plugins on top
// of the core actions, the other roles only hold their own actions
func TestActionsForRolesPluginActions(t *testing.T) {
	ctx := log.LoggerNewContext(context.Background())
	SetPluginActions(func(context.Context) []string { return []string{"WIDGETS_READ"} })
	defer pluginActions.Store(nil)

	all := ActionsForRoles(ctx, []string{"ALL"})
	if !all["WIDGETS_READ"] || !all["SYSTEM_READ"] {
		t.Errorf("ALL: WIDGETS_READ %v, SYSTEM_READ %v", all["WIDGETS_READ"], all["SYSTEM_READ"])
	}
	if both := ActionsForRoles(ctx, []string{"NONE", "ALL"}); !both["WIDGETS_READ"] {
		t.Error("NONE,ALL: no WIDGETS_READ")
	}
	for _, role := range []string{"ALL_PF_ONLY", "NONE", "Node Manager", "unknown"} {
		if ActionsForRoles(ctx, []string{role})["WIDGETS_READ"] {
			t.Errorf("%s holds WIDGETS_READ", role)
		}
	}
	if !ActionsForRoles(ctx, []string{"ALL_PF_ONLY"})["SYSTEM_READ"] {
		t.Error("ALL_PF_ONLY: no SYSTEM_READ")
	}
	core := CoreActions(ctx)
	if core["WIDGETS_READ"] || !core["SYSTEM_READ"] {
		t.Errorf("CoreActions: WIDGETS_READ %v, SYSTEM_READ %v", core["WIDGETS_READ"], core["SYSTEM_READ"])
	}

	// without a source of plugin actions
	pluginActions.Store(nil)
	if ActionsForRoles(ctx, []string{"ALL"})["WIDGETS_READ"] {
		t.Error("ALL holds WIDGETS_READ without plugin actions")
	}
}
