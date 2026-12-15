package api

// The admin UI plugins, see the Developers Guide, "Admin UI plugins":
//
//	GET /api/v1/plugins                the plugins whose manifest is reachable and valid
//	GET /api/v1/plugins/<name>/bundle.js  the code of a bundle plugin, from its package (go/uiplugins BundleCode)
//	GET /api/v1/config/admin_roles/plugin_actions  the admin role actions the plugins ship (PLUGIN_<ID>_<VERB>)
//	*   /api/v1/plugin/<name>/<path>   the declared API, proxied to <scheme>://<host>:<port>/<path> (go/uiplugins Proxy)
//
// The plugins register themselves in the ui_plugin table (go/uiplugins,
// pf::ui_plugins).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/api-frontend/aaa"
	"github.com/inverse-inc/packetfence/go/config/pfcrypt"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/inverse-inc/packetfence/go/uiplugins"
	"github.com/julienschmidt/httprouter"
	"golang.org/x/sync/singleflight"
)

var pluginsFetcher = newPluginsFetcher()

// what happens to the plugins is in the logs of api-frontend: why one is not
// available as an error, with the file or the URL to look at
func newPluginsFetcher() *uiplugins.Fetcher {
	f := uiplugins.NewFetcher(func(ctx context.Context, msg string) {
		log.LoggerWContext(ctx).Warn(msg)
	})
	f.LogError = func(ctx context.Context, msg string) {
		log.LoggerWContext(ctx).Error(msg)
	}
	f.LogInfo = func(ctx context.Context, msg string) {
		log.LoggerWContext(ctx).Info(msg)
	}
	return f
}

func init() {
	// the key of the signature of the requests to the plugins
	uiplugins.SystemInitKey = pfcrypt.SystemInitKey
	// a WebSocket outlives the request that opens it: the session it was
	// opened with is checked again while it is open, with the actions its
	// roles give then. Not when nobody was identified.
	pluginsFetcher.Recheck = func(r *http.Request, identity uiplugins.Identity) func(context.Context) (map[string]bool, bool) {
		if identity.Username == "" {
			return nil
		}
		token := aaa.RequestToken(r)
		return func(ctx context.Context) (map[string]bool, bool) {
			return pluginSessionActions(ctx, token, identity.Username)
		}
	}
}

// how long the read-only state of the database is reused, as pf::db
// db_check_readonly does
const pluginReadOnlyTTL = 5 * time.Second

type pluginReadOnlyCache struct {
	lock     sync.Mutex
	readOnly bool
	known    bool
	expires  time.Time
	// one query at a time, never under lock
	query singleflight.Group
}

var pluginReadOnly = &pluginReadOnlyCache{}

// get tells if the database is read-only, as pf::db db_readonly_mode: the
// read_only flag is set, or a Galera node is not ready (wsrep_ready is not ON
// while there is a wsrep provider). A database that cannot be read is not
// read-only: the plugin call fails on its own.
//
// The lock is not held during the query. Once the state is known, an expired
// one is still answered while a single query refreshes it in the background;
// the first requests wait for that single query.
func (c *pluginReadOnlyCache) get(ctx context.Context, database func(context.Context) *sql.DB) bool {
	c.lock.Lock()
	readOnly, known, fresh := c.readOnly, c.known, time.Now().Before(c.expires)
	c.lock.Unlock()
	if known && fresh {
		return readOnly
	}
	refresh := c.query.DoChan("read-only", func() (any, error) {
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pluginRegistrationsTimeout)
		defer cancel()
		readOnly := databaseReadOnly(qctx, database(qctx))
		c.lock.Lock()
		c.readOnly, c.known, c.expires = readOnly, true, time.Now().Add(pluginReadOnlyTTL)
		c.lock.Unlock()
		return readOnly, nil
	})
	if known {
		return readOnly
	}
	select {
	case result := <-refresh:
		return result.Val.(bool)
	case <-ctx.Done():
		return false
	}
}

// databaseReadOnly is the query of pluginReadOnlyCache, a variable for the tests
var databaseReadOnly = func(ctx context.Context, database *sql.DB) bool {
	if database == nil {
		return false
	}
	var readOnly int
	if err := database.QueryRowContext(ctx, "SELECT @@global.read_only").Scan(&readOnly); err != nil {
		return false
	}
	if readOnly != 0 {
		return true
	}
	var name, provider string
	if err := database.QueryRowContext(ctx, "SHOW STATUS LIKE 'wsrep_provider_name'").Scan(&name, &provider); err != nil || provider == "" {
		return false
	}
	// a node with a wsrep provider that cannot tell it is ready is read-only,
	// as pf::db db_wsrep_healthy
	var ready string
	if err := database.QueryRowContext(ctx, "SHOW STATUS LIKE 'wsrep_ready'").Scan(&name, &ready); err != nil {
		return true
	}
	return ready != "ON"
}

// how long the registrations read from the database are reused, also after a
// failed read (negative caching: a hung database is queried at most once per
// TTL, not by every request)
const pluginRegistrationsTTL = 5 * time.Second

type pluginRegistrationsCache struct {
	lock          sync.Mutex
	registrations map[string]uiplugins.Registration
	// the error of the last read when there are no previous registrations
	err     error
	expires time.Time
	// the reads in flight: concurrent requests share one query
	group singleflight.Group
}

var pluginRegistrations = &pluginRegistrationsCache{}

// loads the registrations, a variable for the tests
var listPluginRegistrations = func(ctx context.Context, database *sql.DB) (map[string]uiplugins.Registration, error) {
	if database == nil {
		return nil, errors.New("no database handle")
	}
	return uiplugins.ListDB(ctx, database, func(err error) {
		log.LoggerWContext(ctx).Error("UI plugin registration ignored: " + err.Error())
	})
}

// how long reading the registrations may take
const pluginRegistrationsTimeout = 3 * time.Second

// the registrations, read from the database at most every
// pluginRegistrationsTTL. The query runs outside the lock and is shared by
// the concurrent requests (singleflight); it is bounded by
// pluginRegistrationsTimeout and does not depend on the request that started
// it. When it fails the last registrations are used until the next TTL.
func (c *pluginRegistrationsCache) get(ctx context.Context, database func(context.Context) *sql.DB) (map[string]uiplugins.Registration, error) {
	if registrations, err, fresh := c.cached(); fresh {
		return registrations, err
	}
	v, err, _ := c.group.Do("registrations", func() (any, error) {
		// another request may have refreshed while this one waited
		if registrations, err, fresh := c.cached(); fresh {
			return registrations, err
		}
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pluginRegistrationsTimeout)
		defer cancel()
		registrations, err := listPluginRegistrations(qctx, database(qctx))
		c.lock.Lock()
		defer c.lock.Unlock()
		c.expires = time.Now().Add(pluginRegistrationsTTL)
		if err != nil {
			if c.registrations != nil {
				log.LoggerWContext(ctx).Warn("Unable to read the UI plugins registrations, using the previous ones: " + err.Error())
				return c.registrations, nil
			}
			c.err = err
			return nil, err
		}
		// two plugins whose actions would have the same names: one is served
		for _, name := range uiplugins.DropActionClashes(registrations) {
			log.LoggerWContext(ctx).Error(fmt.Sprintf("UI plugin %q is not served: its actions (%s) are the ones of another plugin", name, uiplugins.ActionPrefix(name)))
		}
		c.registrations, c.err = registrations, nil
		return registrations, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(map[string]uiplugins.Registration), nil
}

// the cached answer, fresh is false when the TTL is over
func (c *pluginRegistrationsCache) cached() (registrations map[string]uiplugins.Registration, err error, fresh bool) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if !time.Now().Before(c.expires) || (c.registrations == nil && c.err == nil) {
		return nil, nil, false
	}
	if c.registrations != nil {
		return c.registrations, nil, true
	}
	return nil, c.err, true
}

func (c *pluginRegistrationsCache) reset() {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.registrations, c.err = nil, nil
	c.expires = time.Time{}
}

// a plugin of GET /api/v1/plugins: its manifest, and the verbs of the actions
// of the plugin the admin holds (a role gives them, or a PacketFence action of
// their grantedBy): the admin UI checks a can "<verb>" with them
type listedPlugin struct {
	uiplugins.Plugin
	Actions []string `json:"actions"`
}

// GET /api/v1/plugins: the plugins whose menu.can the admin satisfies
func (h *APIHandler) plugins(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	ctx := r.Context()
	plugins := []listedPlugin{}
	registrations, err := pluginRegistrations.get(ctx, h.pluginDB)
	if err != nil {
		// the admin UI must work without any plugin
		log.LoggerWContext(ctx).Error("Unable to load the UI plugins registrations: " + err.Error())
	} else {
		actions := pluginAdminActions(ctx, uiplugins.AdminRoles(r))
		for _, plugin := range pluginsFetcher.Plugins(ctx, registrations) {
			if plugin.Manifest.MenuAllowed(actions) {
				plugins = append(plugins, listedPlugin{Plugin: plugin, Actions: plugin.Manifest.Held(actions)})
			}
		}
	}
	json.NewEncoder(w).Encode(struct {
		Items  []listedPlugin `json:"items"`
		Status int            `json:"status"`
	}{Items: plugins, Status: http.StatusOK})
}

// pluginAction is an admin role action a plugin ships (the "actions" of its
// manifest, eg: PLUGIN_KIT_READ for the verb "read" of the plugin kit), with
// the plugin that ships it
type pluginAction struct {
	Action  string   `json:"action"`
	Plugins []string `json:"plugins"`
}

// how long the plugin actions are reused
const pluginActionsTTL = 5 * time.Second

// how long computing the plugin actions may take: reading the registrations
// and fetching the manifests that are not cached
const pluginActionsTimeout = 10 * time.Second

// how long the admin actions of a request wait for the plugin actions, only
// until they are known a first time
const pluginActionsFirstWait = 2 * time.Second

// how long GET .../plugin_actions waits for a computation: the admin role
// editor is not held longer by a plugin that is slow to answer, it gets the
// previous answer
const pluginActionsListWait = 3 * time.Second

type pluginActionsCache struct {
	lock    sync.Mutex
	actions []pluginAction
	known   bool
	expires time.Time
	// one computation at a time, never under lock
	group singleflight.Group
}

var pluginActions = &pluginActionsCache{}

// the admin role actions of core: a plugin action is one that is not among
// them. A variable for the tests
var pluginCoreActions = aaa.CoreActions

// the actions api-aaa can ask for on a path of the API. Some are not core
// actions and nobody holds them (eg: REPORTS_DELETE): none is ever a plugin
// action, which the role ALL would hold and an admin role could be given.
// The actions of the plugins are PLUGIN_<ID>_<VERB>, no path asks for one
// (aaa TestPathActions)
var pluginPathActions = aaa.PathActions()

// get returns the plugin actions, computed at most every pluginActionsTTL by
// a single computation that does not depend on the request that started it.
// A fresh answer is returned at once. Otherwise the computation is awaited
// for wait at most (and the request), then the previous answer is returned,
// nil when there is none yet. When the registrations cannot be read the
// previous answer is kept, and without one the actions stay unknown.
func (c *pluginActionsCache) get(ctx context.Context, database func(context.Context) *sql.DB, wait time.Duration) []pluginAction {
	c.lock.Lock()
	actions, fresh := c.actions, c.known && time.Now().Before(c.expires)
	c.lock.Unlock()
	if fresh {
		return actions
	}
	refresh := c.group.DoChan("actions", func() (any, error) {
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pluginActionsTimeout)
		defer cancel()
		actions, err := computePluginActions(qctx, database)
		c.lock.Lock()
		defer c.lock.Unlock()
		if err != nil {
			log.LoggerWContext(ctx).Warn("Unable to load the UI plugins registrations, the plugin actions are not refreshed: " + err.Error())
			// the previous answer is kept. Without one the actions stay
			// unknown: the next request computes them again, and the one
			// of an admin with the role ALL waits for it (eg: the database
			// was not reachable yet when the service started)
			if c.known {
				c.expires = time.Now().Add(pluginActionsTTL)
			}
			return c.actions, nil
		}
		c.actions, c.known, c.expires = actions, true, time.Now().Add(pluginActionsTTL)
		return actions, nil
	})
	if wait <= 0 {
		return actions
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case result := <-refresh:
		actions, _ = result.Val.([]pluginAction)
	case <-timer.C:
	case <-ctx.Done():
	}
	return actions
}

func (c *pluginActionsCache) reset() {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.actions, c.known, c.expires = nil, false, time.Time{}
}

// the actions the reachable plugins ship, sorted, each with its plugin. An
// action named as a core one, or as one api-aaa asks for on a path of the API
// (pluginPathActions), is left out: none is PLUGIN_<ID>_..., should one be
// added.
func computePluginActions(ctx context.Context, database func(context.Context) *sql.DB) ([]pluginAction, error) {
	registrations, err := pluginRegistrations.get(ctx, database)
	if err != nil {
		return nil, err
	}
	core := pluginCoreActions(ctx)
	byAction := map[string][]string{}
	// sorted by plugin id
	for _, plugin := range pluginsFetcher.Plugins(ctx, registrations) {
		for _, action := range plugin.Manifest.OwnActions() {
			if !core[action] && !pluginPathActions[action] {
				byAction[action] = append(byAction[action], plugin.ID)
			}
		}
	}
	actions := make([]pluginAction, 0, len(byAction))
	for action, plugins := range byAction {
		actions = append(actions, pluginAction{Action: action, Plugins: plugins})
	}
	sort.Slice(actions, func(i, j int) bool { return actions[i].Action < actions[j].Action })
	return actions, nil
}

// allPluginActions are the plugin actions an admin with the role ALL holds on
// top of the core actions (aaa.SetPluginActions): every one of them. Called
// for each request of such an admin, it only waits until the plugin actions
// are known a first time.
func (h *APIHandler) allPluginActions(ctx context.Context) []string {
	wait := time.Duration(0)
	pluginActions.lock.Lock()
	if !pluginActions.known {
		wait = pluginActionsFirstWait
	}
	pluginActions.lock.Unlock()
	actions := pluginActions.get(ctx, h.pluginDB, wait)
	names := make([]string, len(actions))
	for i := range actions {
		names[i] = actions[i].Action
	}
	return names
}

// GET /api/v1/config/admin_roles/plugin_actions: the admin role actions the
// plugins ship (PLUGIN_<ID>_<VERB>). The admin role
// editor offers them with the core actions. It is under the admin roles of
// the configuration, served here and not by the Perl API: api-aaa asks for
// ADMIN_ROLES_READ as for the rest of /api/v1/config/admin_roles. Without any
// plugin, or when the plugins cannot be loaded, the list is empty: the admin
// UI must work without any plugin.
func (h *APIHandler) pluginActionsList(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	actions := pluginActions.get(r.Context(), h.pluginDB, pluginActionsListWait)
	if actions == nil {
		actions = []pluginAction{}
	}
	json.NewEncoder(w).Encode(struct {
		Items  []pluginAction `json:"items"`
		Status int            `json:"status"`
	}{Items: actions, Status: http.StatusOK})
}

// pluginRoutes adds the routes of the admin UI plugins
func (h *APIHandler) pluginRoutes(router *httprouter.Router) {
	router.GET("/api/v1/plugins", h.plugins)
	// with the admin roles, not under /api/v1/plugins/: a static segment
	// there conflicts with :name
	router.GET("/api/v1/config/admin_roles/plugin_actions", h.pluginActionsList)
	router.GET("/api/v1/plugins/:name/bundle.js", h.pluginBundle)
	for _, method := range uiplugins.ProxyMethods {
		router.Handle(method, "/api/v1/plugin/:name/*path", h.pluginProxy)
	}
}

// GET /api/v1/plugins/<name>/bundle.js: the code of a bundle plugin the
// admin may use (menu.can), as its package installed it. The admin UI loads
// it with the admin token, then imports it.
func (h *APIHandler) pluginBundle(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	ctx := r.Context()
	w.Header().Del("Content-Type")
	name := p.ByName("name")
	registrations, err := pluginRegistrations.get(ctx, h.pluginDB)
	if err != nil {
		uiplugins.Error(w, http.StatusServiceUnavailable, "Unable to load the plugins")
		return
	}
	registration, found := registrations[name]
	if !found {
		uiplugins.Error(w, http.StatusNotFound, fmt.Sprintf("No plugin %q", name))
		return
	}
	manifest := pluginsFetcher.Manifest(ctx, registration)
	if manifest == nil || !manifest.IsBundle() {
		uiplugins.Error(w, http.StatusNotFound, fmt.Sprintf("No bundle for the plugin %q", name))
		return
	}
	if !manifest.MenuAllowed(pluginAdminActions(ctx, uiplugins.AdminRoles(r))) {
		uiplugins.Error(w, http.StatusForbidden, fmt.Sprintf("Plugin %q: the admin roles do not satisfy menu.can", name))
		return
	}
	code, err := uiplugins.BundleCode(name)
	if err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("UI plugin %q: its UI code is not served: %s", name, err))
		uiplugins.Error(w, http.StatusNotFound, fmt.Sprintf("No bundle for the plugin %q", name))
		return
	}
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(code)
}

// * /api/v1/plugin/<name>/<path>
func (h *APIHandler) pluginProxy(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	ctx := r.Context()
	// ServeHTTP set a default, the plugin answer sets its own
	w.Header().Del("Content-Type")
	name := p.ByName("name")
	registrations, err := pluginRegistrations.get(ctx, h.pluginDB)
	if err != nil {
		log.LoggerWContext(ctx).Error("Unable to load the UI plugins registrations: " + err.Error())
		uiplugins.Error(w, http.StatusServiceUnavailable, "Unable to load the plugins")
		return
	}
	registration, found := registrations[name]
	if !found {
		uiplugins.Error(w, http.StatusNotFound, fmt.Sprintf("No plugin %q", name))
		return
	}
	// the path as the admin sent it, not decoded: an item id can hold a "/"
	path, ok := uiplugins.ProxyPath(r, name)
	if !ok {
		uiplugins.Error(w, http.StatusNotFound, fmt.Sprintf("No plugin %q", name))
		return
	}
	// a public path of the plugin (no_auth in api-aaa): nobody was
	// identified, whatever the headers of the request say
	identity := uiplugins.Identity{Anonymous: true}
	if !aaa.IsNoAuth(r) {
		identity = uiplugins.IdentityOf(r, pluginAdminActions(ctx, uiplugins.AdminRoles(r)))
	}
	pluginsFetcher.Proxy(w, r, registration, path, identity, func(ctx context.Context) bool {
		return pluginReadOnly.get(ctx, h.pluginDB)
	})
}

// the actions of admin roles, as api-aaa computes them, a variable for the
// tests
var pluginAdminActions = aaa.ActionsForRoles

// pluginSessionActions are the actions of the session of a token now, false
// when it is over or not the one of username anymore: the roles are the ones
// of the session, their actions the ones the admin roles give now (a role
// that lost an action since)
func pluginSessionActions(ctx context.Context, token, username string) (map[string]bool, bool) {
	session := aaa.Session(token)
	if session == nil || session.Username != username {
		return nil, false
	}
	// ctx is the one of the request that opened the WebSocket: it carries
	// the configuration as it was then (configstore), and would give the
	// actions the roles had then. The current one is taken instead.
	return pluginSessionRoleActions(session, pfconfigdriver.NewContext(ctx)), true
}

// the actions the roles of a session give, a variable for the tests
var pluginSessionRoleActions = func(session *aaa.TokenInfo, ctx context.Context) map[string]bool {
	return session.AdminActions(ctx)
}
