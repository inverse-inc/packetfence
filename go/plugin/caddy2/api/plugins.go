package api

// The admin UI plugins, see the Developers Guide, "Admin UI plugins":
//
//	GET /api/v1/plugins                the installed plugins whose manifest is valid
//	GET /api/v1/plugins/<name>/bundle.js  the UI code of a bundle plugin (go/uiplugins BundleCode)
//	DELETE /api/v1/plugins/<name>/data  erases what a plugin stored (the plugin_* tables)
//	GET /api/v1/config/admin_roles/plugin_actions  the admin role actions the plugins ship (PLUGIN_<ID>_<VERB>)
//	*   /api/v1/plugin/<name>/<path>   the API of the plugin, proxied to <scheme>://<host>:<port>/<path> (go/uiplugins Proxy)
//
// A plugin is installed when its folder is in conf/plugins.d (go/uiplugins
// folder.go): where its service is reached, its manifest and its UI code are
// read from there.
import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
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
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pluginDatabaseTimeout)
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

// how long a query of the database for the plugins may take
const pluginDatabaseTimeout = 3 * time.Second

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
	actions := pluginAdminActions(ctx, uiplugins.AdminRoles(r))
	for _, plugin := range pluginsFetcher.Plugins(ctx, pluginsFetcher.Registrations(ctx)) {
		if plugin.Manifest.MenuAllowed(actions) {
			plugins = append(plugins, listedPlugin{Plugin: plugin, Actions: plugin.Manifest.Held(actions)})
		}
	}
	json.NewEncoder(w).Encode(struct {
		Items  []listedPlugin `json:"items"`
		Status int            `json:"status"`
	}{Items: plugins, Status: http.StatusOK})
}

// pluginAction is an admin role action a plugin ships (the "actions" of its
// manifest, eg: PLUGIN_KIT_READ for the verb "read" of the plugin kit), with
// the plugin that ships it (a list: the format the admin UI reads)
type pluginAction struct {
	Action  string   `json:"action"`
	Plugins []string `json:"plugins"`
}

// the admin role actions of core: a plugin action is one that is not among
// them. A variable for the tests
var pluginCoreActions = aaa.CoreActions

// the actions api-aaa can ask for on a path of the API. Some are not core
// actions and nobody holds them (eg: REPORTS_DELETE): none is ever a plugin
// action, which the role ALL would hold and an admin role could be given.
// The actions of the plugins are PLUGIN_<ID>_<VERB>, no path asks for one
// (aaa TestPathActions)
var pluginPathActions = aaa.PathActions()

// the actions the installed plugins ship, sorted, each with its plugin: read
// from the manifests of the folders, which are only parsed again when they
// change. An action named as a core one, or as one api-aaa asks for on a
// path of the API (pluginPathActions), is left out: none is PLUGIN_<ID>_...,
// should one be added.
func computePluginActions(ctx context.Context) []pluginAction {
	pluginActionsLock.Lock()
	if pluginActionsKnown && (time.Now().Before(pluginActionsExpire) || pluginActionsRefreshing) {
		// kept, or being read again by another request: that one does not
		// hold this one, which gets the previous actions
		kept := pluginActionsKept
		pluginActionsLock.Unlock()
		return kept
	}
	pluginActionsRefreshing = true
	pluginActionsLock.Unlock()

	// read without the lock: a slow pfconfig or filesystem holds this
	// request only
	actions := readPluginActions(ctx)

	pluginActionsLock.Lock()
	defer pluginActionsLock.Unlock()
	pluginActionsRefreshing = false
	if ctx.Err() != nil && pluginActionsKnown {
		// the request was given up while reading: what was read may be
		// partial, the previous actions stay and the next request reads again
		return pluginActionsKept
	}
	pluginActionsKept, pluginActionsKnown = actions, true
	pluginActionsExpire = time.Now().Add(pluginActionsTTL)
	return actions
}

// The actions are asked for each request of an admin with the role ALL: they
// are kept for a few seconds, so that such a request does not list the
// folders and the admin role actions of core each time. The actions of a
// plugin that was just installed are held by these admins that much later.
// When they are read again, by one request, the others get the previous
// ones at once: only the requests that come before the first read ends read
// too.
const pluginActionsTTL = 5 * time.Second

var (
	pluginActionsLock       sync.Mutex
	pluginActionsKept       []pluginAction
	pluginActionsKnown      bool
	pluginActionsRefreshing bool
	pluginActionsExpire     time.Time
)

func readPluginActions(ctx context.Context) []pluginAction {
	core := pluginCoreActions(ctx)
	actions := []pluginAction{}
	// sorted by plugin id; the prefix of the actions of a plugin is its own
	for _, plugin := range pluginsFetcher.Plugins(ctx, pluginsFetcher.Registrations(ctx)) {
		for _, action := range plugin.Manifest.OwnActions() {
			if !core[action] && !pluginPathActions[action] {
				actions = append(actions, pluginAction{Action: action, Plugins: []string{plugin.ID}})
			}
		}
	}
	sort.Slice(actions, func(i, j int) bool { return actions[i].Action < actions[j].Action })
	return actions
}

// allPluginActions are the plugin actions an admin with the role ALL holds on
// top of the core actions (aaa.SetPluginActions): every one of them. Called
// for each request of such an admin.
func (h *APIHandler) allPluginActions(ctx context.Context) []string {
	actions := computePluginActions(ctx)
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
// plugin the list is empty.
func (h *APIHandler) pluginActionsList(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	actions := computePluginActions(r.Context())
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
	router.DELETE("/api/v1/plugins/:name/data", h.pluginPurge)
	for _, method := range uiplugins.ProxyMethods {
		router.Handle(method, "/api/v1/plugin/:name/*path", h.pluginProxy)
	}
}

// GET /api/v1/plugins/<name>/bundle.js: the code of a bundle plugin the
// admin may use (menu.can), the bundle.js of its folder. The admin UI loads
// it with the admin token, then imports it.
func (h *APIHandler) pluginBundle(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	ctx := r.Context()
	w.Header().Del("Content-Type")
	name := p.ByName("name")
	registration, found := pluginsFetcher.Registration(ctx, name)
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
	registration, found := pluginsFetcher.Registration(ctx, name)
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

// the tables of the storage of the plugins (db/pf-schema), each row is the
// one of the plugin named in its "plugin" column, and how many rows of each
// are deleted at once: a row of plugin_file holds up to 7 MiB, and a Galera
// cluster refuses a transaction above wsrep_max_ws_size (2 GiB by default)
var pluginStorageTables = []struct {
	name  string
	batch int
}{
	{"plugin_file", 20},
	{"plugin_search", 1000},
	{"plugin_data", 1000},
}

// how long one call may spend erasing the data of a plugin: under the time
// haproxy-admin and the admin UI wait for an answer
var pluginPurgeBudget = 30 * time.Second

// purgePluginData erases the rows of a plugin in the tables of the storage,
// in batches, each one its own transaction, until nothing is left or the
// budget of the call is spent. It gives how many rows it deleted per table
// and whether it erased everything: when not, the call is made again. A
// variable for the tests.
var purgePluginData = func(ctx context.Context, database *sql.DB, name string) (deleted map[string]int64, complete bool, err error) {
	deleted = map[string]int64{}
	deadline := time.Now().Add(pluginPurgeBudget)
	for _, table := range pluginStorageTables {
		deleted[table.name] = 0
		for {
			res, err := database.ExecContext(ctx, "DELETE FROM `"+table.name+"` WHERE `plugin` = ? LIMIT "+strconv.Itoa(table.batch), name)
			if err != nil {
				return deleted, false, err
			}
			n, _ := res.RowsAffected()
			deleted[table.name] += n
			if n < int64(table.batch) {
				break
			}
			if time.Now().After(deadline) {
				return deleted, false, nil
			}
		}
	}
	return deleted, true, nil
}

// the database of pluginPurge, a variable for the tests
var pluginPurgeDB = (*APIHandler).pluginDB

// how long a call that erases the data of a plugin may take in all
const pluginPurgeTimeout = 60 * time.Second

// DELETE /api/v1/plugins/<name>/data: erases what a plugin stored in the
// tables of the storage. api-aaa asks for SYSTEM_UPDATE. It is by name and
// not for the installed plugins only: removing a plugin never erases what it
// stored, an administrator does it here, when they choose to, before or
// after the folder is removed. A plugin that stored a lot is erased in
// several calls: the answer says "complete": false until nothing is left.
func (h *APIHandler) pluginPurge(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	ctx := r.Context()
	name := p.ByName("name")
	if !uiplugins.ValidName(name) {
		uiplugins.Error(w, http.StatusNotFound, fmt.Sprintf("No plugin %q", name))
		return
	}
	database := pluginPurgeDB(h, ctx)
	if database == nil {
		uiplugins.Error(w, http.StatusServiceUnavailable, "The database is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, pluginPurgeTimeout)
	defer cancel()
	deleted, complete, err := purgePluginData(ctx, database, name)
	if err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("Unable to erase the data of the UI plugin %q (deleted so far: %v): %s", name, deleted, err))
		uiplugins.Error(w, http.StatusInternalServerError, fmt.Sprintf("Unable to erase the data of the plugin %q", name))
		return
	}
	log.LoggerWContext(ctx).Info(fmt.Sprintf("Erased data of the UI plugin %q: %v, complete: %v", name, deleted, complete))
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Deleted  map[string]int64 `json:"deleted"`
		Complete bool             `json:"complete"`
		Status   int              `json:"status"`
	}{deleted, complete, http.StatusOK})
}
