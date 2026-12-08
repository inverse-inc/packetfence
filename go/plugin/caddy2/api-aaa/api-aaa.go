package apiaaa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/go-utils/sharedutils"
	"github.com/inverse-inc/go-utils/statsd"
	"github.com/inverse-inc/packetfence/go/api-frontend/aaa"
	"github.com/inverse-inc/packetfence/go/panichandler"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/inverse-inc/packetfence/go/plugin/caddy2/utils"
	"github.com/julienschmidt/httprouter"
)

// Register the plugin in caddy
func init() {
	caddy.RegisterModule(ApiAAAHandler{})
	httpcaddyfile.RegisterHandlerDirective("api-aaa", utils.ParseCaddyfile[ApiAAAHandler])
}

// CaddyModule returns the Caddy module information.
func (ApiAAAHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID: "http.handlers.api-aaa",
		New: func() caddy.Module {
			return &ApiAAAHandler{}
		},
	}
}

type PrettyTokenInfo struct {
	AdminActions []string  `json:"admin_actions"`
	AdminRoles   []string  `json:"admin_roles"`
	Username     string    `json:"username"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type ApiAAAHandler struct {
	router             *httprouter.Router                 `json:"-"`
	systemBackend      *aaa.MemAuthenticationBackend      `json:"-"`
	webservicesBackend *aaa.MemAuthenticationBackend      `json:"-"`
	authentication     *aaa.TokenAuthenticationMiddleware `json:"-"`
	authorization      *aaa.TokenAuthorizationMiddleware  `json:"-"`
	NoAuthPaths        map[string]bool                    `json:"no_auth_paths"`
	TokenBackend       []string                           `json:"token_backend"`

	// the paths of no_auth_from_dir: path, then the methods that skip
	// authentication on it
	NoAuthMethodPaths map[string]map[string]bool `json:"no_auth_method_paths,omitempty"`
}

// Setup the api-aaa middleware
// Also loads the pfconfig resources and registers them in the pool
func (s *ApiAAAHandler) UnmarshalCaddyfile(c *caddyfile.Dispenser) error {

	noAuthPaths := map[string]bool{}
	noAuthMethodPaths := map[string]map[string]bool{}
	tokenBackendArgs := []string{}
	var err error
	for c.Next() {
		for c.NextBlock(0) {
			switch c.Val() {
			case "no_auth":
				args := c.RemainingArgs()

				if len(args) != 1 {
					return c.ArgErr()
				} else {
					path := args[0]
					noAuthPaths[path] = true
					fmt.Println("The following path will not be authenticated via the api-aaa module", path)
				}
			case "no_auth_from_dir":
				// Reads the *.conf files of the directory: each line that
				// is not blank or a # comment is a path that skips
				// authentication, for GET, or "METHOD /path" for another
				// method. A plugin package drops its file here (under its
				// own /api/v1/plugin/<name>/), so that it does not spell
				// no_auth in a configuration of its own. A relative
				// directory is relative to this Caddyfile, as an import is.
				// A missing directory is not an error: it ships empty.
				args := c.RemainingArgs()
				if len(args) != 1 {
					return c.ArgErr()
				}
				dir := args[0]
				if !filepath.IsAbs(dir) {
					dir = filepath.Join(filepath.Dir(c.File()), dir)
				}
				entries, err := readBarePathsFromDir(dir)
				if err != nil {
					return fmt.Errorf("no_auth_from_dir %s: %w", args[0], err)
				}
				for _, e := range entries {
					if noAuthMethodPaths[e.Path] == nil {
						noAuthMethodPaths[e.Path] = map[string]bool{}
					}
					noAuthMethodPaths[e.Path][e.Method] = true
					fmt.Println("The following path will not be authenticated via the api-aaa module", e.Method, e.Path)
				}
				fmt.Printf("api-aaa: %d path(s) without authentication read from %s\n", len(entries), dir)
			case "session_backend":
				args := c.RemainingArgs()

				if len(args) == 0 {
					return c.ArgErr()
				}

				tokenBackendArgs, err = validateTokenArgs(args)
				if err != nil {
					return err
				}

			default:
				return c.ArgErr()
			}
		}
	}

	s.NoAuthPaths = noAuthPaths
	s.NoAuthMethodPaths = noAuthMethodPaths
	s.TokenBackend = tokenBackendArgs
	return nil
}

// noAuthEntry is a line of a no_auth_from_dir file: a path that skips
// authentication for one method
type noAuthEntry struct {
	Method string
	Path   string
}

// the methods a line of a no_auth_from_dir file can name
var noAuthMethods = map[string]bool{
	http.MethodGet: true, http.MethodOptions: true, http.MethodPost: true,
	http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true,
}

// readBarePathsFromDir reads the *.conf files of dir. A missing directory is
// not an error (no entry): it ships empty, a plugin package adds its file.
//
// A line is a path ("/api/v1/plugin/x/health": GET) or a method and a path
// ("POST /api/v1/plugin/x/hook"). The path is exact, there is no pattern.
// Blank lines and lines starting with # are skipped. Anything else is an
// error that names the file and the line: more words, a method that is not
// GET, OPTIONS, POST, PUT, PATCH or DELETE (upper case), a path that is not
// one of a plugin (noAuthPathError). There is no comment at the end of a
// line.
func readBarePathsFromDir(dir string) ([]noAuthEntry, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.conf"))
	if err != nil {
		return nil, err
	}
	var entries []noAuthEntry
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read %s: %w", file, err)
		}
		for i, line := range strings.Split(string(content), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			entry := noAuthEntry{Method: http.MethodGet, Path: line}
			if fields := strings.Fields(line); len(fields) == 2 {
				entry = noAuthEntry{Method: fields[0], Path: fields[1]}
			} else if len(fields) != 1 {
				return nil, fmt.Errorf("%s:%d: a line is a path, or a method and a path (got %q)", file, i+1, line)
			}
			if !noAuthMethods[entry.Method] {
				return nil, fmt.Errorf("%s:%d: %q is not a method (GET, OPTIONS, POST, PUT, PATCH, DELETE)", file, i+1, entry.Method)
			}
			if reason := noAuthPathError(entry.Path); reason != "" {
				return nil, fmt.Errorf("%s:%d: %s (got %q)", file, i+1, reason, entry.Path)
			}
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// the only paths a no_auth_from_dir file can open: the ones of a plugin
const noAuthPathPrefix = "/api/v1/plugin/"

// noAuthPathError tells why a path of a no_auth_from_dir file is refused, ""
// when it is accepted. A package opens paths of its own plugin, never one of
// core: the path is under /api/v1/plugin/<name>/. It is written as a request
// is matched (isNoAuthPath), in its clean form and with unreserved characters
// only: no pattern ("*"), no query ("?"), no fragment ("#"), nothing encoded
// ("%").
func noAuthPathError(p string) string {
	rest, found := strings.CutPrefix(p, noAuthPathPrefix)
	if !found {
		return "a path is under " + noAuthPathPrefix + "<name>/"
	}
	if name, sub, _ := strings.Cut(rest, "/"); name == "" || sub == "" {
		return "a path is under " + noAuthPathPrefix + "<name>/"
	}
	for _, c := range p {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.ContainsRune("/-._~", c):
		default:
			return fmt.Sprintf("a path is exact, of letters, digits, \"/\", \"-\", \".\", \"_\" and \"~\" only (not %q)", string(c))
		}
	}
	if path.Clean(p) != p {
		return "a path has no empty, \".\" or \"..\" part and no \"/\" at its end"
	}
	return ""
}

func (m *ApiAAAHandler) Provision(_ caddy.Context) error {
	ctx := log.LoggerNewContext(context.Background())
	err := m.buildApiAAAHandler(ctx)

	if err != nil {
		return err
	}

	return nil
}

func hasDuplicate(a []string) bool {
	dups := map[string]struct{}{}
	for _, i := range a {
		if _, found := dups[i]; found {
			return true
		}
		dups[i] = struct{}{}
	}
	return false
}

func validateTokenArgs(args []string) ([]string, error) {
	if hasDuplicate(args) {
		return nil, errors.New("Cannot defined a backend type multiple times")
	}

	for _, i := range args {
		switch i {
		default:
			err := fmt.Errorf("Invalid session_backend type '%s'", i)
			return nil, err
		case "mem", "redis", "db":
			break
		}
	}
	return args, nil
}

// Build the ApiAAAHandler which will initialize the cache and instantiate the router along with its routes
func (h *ApiAAAHandler) buildApiAAAHandler(ctx context.Context) error {
	webservices := &pfconfigdriver.PfConfWebservices{}
	unifiedApiSystemUser := &pfconfigdriver.UnifiedApiSystemUser{}
	advanced := &pfconfigdriver.PfConfAdvanced{}
	adminLogin := &pfconfigdriver.PfConfAdminLogin{}
	servicesURL := &pfconfigdriver.PfConfServicesURL{}

	pfconfigdriver.UpdateConfigStore(ctx, func(ctx context.Context, u *pfconfigdriver.ConfigStoreUpdater) {
		u.AddStruct(ctx, "PfConfWebservices", webservices)
		u.AddStruct(ctx, "UnifiedApiSystemUser", unifiedApiSystemUser)
		u.AddStruct(ctx, "PfConfAdvanced", advanced)
		u.AddStruct(ctx, "PfConfAdminLogin", adminLogin)
		u.AddStruct(ctx, "PfConfServicesURL", servicesURL)
	})

	tokenBackend := aaa.MakeTokenBackend(ctx, h.TokenBackend)
	// what stays open for an admin after its request (a WebSocket of a UI
	// plugin) checks the session again with it
	aaa.SetSessionBackend(tokenBackend)
	h.authentication = aaa.NewTokenAuthenticationMiddleware(tokenBackend)

	// Backend for the system Unified API user
	if unifiedApiSystemUser.User != "" {
		h.systemBackend = aaa.NewMemAuthenticationBackend(
			map[string]string{},
			map[string]bool{"ALL": true},
		)
		h.systemBackend.SetUser(unifiedApiSystemUser.User, unifiedApiSystemUser.Pass)
		h.authentication.AddAuthenticationBackend(h.systemBackend)
	} else {
		return errors.New("Unable to setup the system user authentication backend")
	}

	// Backend for the pf.conf webservices user
	h.webservicesBackend = aaa.NewMemAuthenticationBackend(
		map[string]string{},
		map[string]bool{"ALL": true},
	)
	h.authentication.AddAuthenticationBackend(h.webservicesBackend)

	if webservices.User != "" {
		h.webservicesBackend.SetUser(webservices.User, webservices.Pass.String())
	}

	// Backend for SSO
	if sharedutils.IsEnabled(adminLogin.SSOStatus) {
		url, err := url.Parse(fmt.Sprintf("%s%s", servicesURL.HttpdPortal, adminLogin.SSOAuthorizePath))
		sharedutils.CheckError(err)
		h.authentication.AddAuthenticationBackend(aaa.NewPortalAuthenticationBackend(ctx, url, false))
	}

	// Backend for username/password auth via the internal auth sources
	if sharedutils.IsEnabled(adminLogin.AllowUsernamePassword) {
		url, err := url.Parse(fmt.Sprintf("%s/api/v1/authentication/admin_authentication", servicesURL.PfperlApi))
		sharedutils.CheckError(err)
		h.authentication.AddAuthenticationBackend(aaa.NewPfAuthenticationBackend(ctx, url, false))
	}

	h.authorization = aaa.NewTokenAuthorizationMiddleware(tokenBackend)

	router := httprouter.New()
	router.POST("/api/v1/login", h.handleLogin)
	router.GET("/api/v1/token_info", h.handleTokenInfo)
	router.GET("/api/v1/sso_info", h.handleSSOInfo)

	h.router = router

	return nil
}

// Handle an API login
func (h ApiAAAHandler) handleLogin(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	ctx := r.Context()
	defer statsd.NewStatsDTiming(ctx).Send("api-aaa.login")

	var loginParams struct {
		Username string
		Password string
	}

	err := json.NewDecoder(r.Body).Decode(&loginParams)

	if err != nil {
		msg := fmt.Sprintf("Error while decoding payload: %s", err)
		log.LoggerWContext(ctx).Error(msg)
		http.Error(w, fmt.Sprint(err), http.StatusBadRequest)
		return
	}

	auth, token, err := h.authentication.Login(ctx, loginParams.Username, loginParams.Password)
	w.Header().Set("Content-Type", "application/json")

	if auth {
		expire := time.Now().Add(15 * time.Minute)
		cookie := http.Cookie{Name: "token", Value: token, Path: "/", Expires: expire, MaxAge: 90000}
		http.SetCookie(w, &cookie)
		w.WriteHeader(http.StatusOK)
		res, _ := json.Marshal(map[string]string{
			"token": token,
		})
		w.Write(res)
	} else {
		w.WriteHeader(http.StatusUnauthorized)
		res, _ := json.Marshal(map[string]string{
			"message": err.Error(),
		})
		w.Write(res)
	}
}

// Handle getting the token info
func (h ApiAAAHandler) handleTokenInfo(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	ctx := r.Context()
	defer statsd.NewStatsDTiming(ctx).Send("api-aaa.token_info")

	if r.URL.Query().Get("no-expiration-extension") == "" {
		h.authentication.TouchTokenInfo(ctx, w, r)
	}
	info, expiration := h.authorization.GetTokenInfoFromBearerRequest(ctx, r)

	if info != nil {
		// We'll want to render the roles as an array, not as a map
		prettyInfo := PrettyTokenInfo{
			AdminActions: make([]string, len(info.AdminActions(ctx))),
			AdminRoles:   make([]string, len(info.AdminRoles)),
			Username:     info.Username,
			ExpiresAt:    expiration,
		}

		i := 0
		for r, _ := range info.AdminActions(ctx) {
			prettyInfo.AdminActions[i] = r
			i++
		}

		i = 0
		for r, _ := range info.AdminRoles {
			prettyInfo.AdminRoles[i] = r
			i++
		}

		w.WriteHeader(http.StatusOK)
		res, _ := json.Marshal(map[string]interface{}{
			"item": prettyInfo,
		})
		w.Write(res)
	} else {
		w.WriteHeader(http.StatusNotFound)
		res, _ := json.Marshal(map[string]string{
			"message": "Couldn't find any information for the current token. Either it is invalid or it has expired.",
		})
		w.Write(res)
	}
}

func (h ApiAAAHandler) handleSSOInfo(w http.ResponseWriter, r *http.Request, p httprouter.Params) {
	adminLogin := pfconfigdriver.GetStruct(r.Context(), "PfConfAdminLogin").(*pfconfigdriver.PfConfAdminLogin)
	info := struct {
		LoginText string `json:"login_text"`
		LoginURL  string `json:"login_url"`
		IsEnabled bool   `json:"is_enabled"`
	}{
		LoginText: adminLogin.SSOLoginText,
		LoginURL:  fmt.Sprintf("%s%s", adminLogin.SSOBaseUrl, adminLogin.SSOLoginPath),
		IsEnabled: sharedutils.IsEnabled(adminLogin.SSOStatus),
	}

	json.NewEncoder(w).Encode(info)
}

func (h ApiAAAHandler) HandleAAA(w http.ResponseWriter, r *http.Request) bool {
	if aaa.IsPathPublic(r.URL.Path) {
		return true
	}

	ctx := r.Context()

	// Perform HTTP Basic Auth for FleetDM event reporting
	username, password, succ := r.BasicAuth()
	if succ && username != "" && password != "" {
		auth, token, err := h.authentication.Login(ctx, username, password)
		if !auth {
			w.WriteHeader(http.StatusUnauthorized)
			res, _ := json.Marshal(map[string]string{
				"message": err.Error(),
			})
			w.Write(res)
			return false
		}
		r.Header.Set("Authorization", "Bearer "+token)
	}

	auth, err := h.authentication.BearerRequestIsAuthorized(ctx, r)

	if !auth {
		w.WriteHeader(http.StatusUnauthorized)

		if err == nil {
			err = errors.New("Invalid token. Login again using /api/v1/login")
		}

		res, _ := json.Marshal(map[string]string{
			"message": err.Error(),
		})
		w.Write(res)
		return false
	}

	h.authentication.TouchTokenInfo(ctx, w, r)

	auth, err = h.authorization.BearerRequestIsAuthorized(ctx, r)

	if auth {
		return true
	} else {
		if err.Error() == aaa.InvalidTokenInfoErr {
			w.WriteHeader(http.StatusUnauthorized)
		} else {
			w.WriteHeader(http.StatusForbidden)
		}
		res, _ := json.Marshal(map[string]string{
			"message": err.Error(),
		})
		w.Write(res)
		return false
	}
}

func (h *ApiAAAHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	ctx := r.Context()
	webservices := pfconfigdriver.GetStruct(ctx, "PfConfWebservices").(*pfconfigdriver.PfConfWebservices)
	// Reload the webservices user info
	if webservices.User != "" {
		h.webservicesBackend.SetUser(webservices.User, webservices.Pass.String())
	}

	defer panichandler.Http(ctx, w)

	// the identity of a request is the one HandleAAA sets, never the one its
	// client sent: a path without a login has none
	aaa.DropIdentityHeaders(r.Header)
	// nor in a trailer: what comes after may read the trailers of a request
	// with its headers (the Perl API does). No trailer goes further: the
	// ones a client sends after its body are set on its own request, not on
	// this copy
	r = r.WithContext(ctx)
	r.Trailer = nil

	defer func() {
		// We default to application/json if there is no content type
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", "application/json")
		}
	}()

	if handle, params, _ := h.router.Lookup(r.Method, r.URL.Path); handle != nil {
		handle(w, r, params)

		// TODO change me and wrap actions into something that handles server errors
		return nil
	} else {
		// a no_auth path: marked, so that the handlers after this one know
		// that nobody was identified
		if h.isNoAuthPath(r.Method, r.URL) {
			return next.ServeHTTP(w, aaa.WithNoAuth(r))
		}
		if h.HandleAAA(w, r) {
			return next.ServeHTTP(w, r)
		}
	}
	return nil
}

// isNoAuthPath tells whether the request skips authentication. A no_auth
// entry covers every method; one ending in "/*" covers every path below it,
// and the path must then be in its clean form, so that dot segments can't
// step out of it. A path of no_auth_from_dir is exact, for its methods only,
// and it is compared with the path as the client wrote it, still encoded:
// what comes after api-aaa may route on that form (an encoded "/" is not a
// separator there), and would land on another endpoint than the one made
// public. /api/v1/plugin/x/items%2Fpublic is not /api/v1/plugin/x/items/public.
func (h *ApiAAAHandler) isNoAuthPath(method string, u *url.URL) bool {
	p := u.Path
	if h.NoAuthPaths[p] || h.NoAuthMethodPaths[u.EscapedPath()][method] {
		return true
	}
	clean := path.Clean(p)
	if strings.HasSuffix(p, "/") && clean != "/" {
		clean += "/"
	}
	if clean != p {
		return false
	}
	for noAuth := range h.NoAuthPaths {
		if prefix, ok := strings.CutSuffix(noAuth, "*"); ok && strings.HasSuffix(prefix, "/") && strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func (p *ApiAAAHandler) Validate() error {
	return nil
}

func (p *ApiAAAHandler) Cleanup() error {
	return nil
}

var (
	_ caddy.Provisioner           = (*ApiAAAHandler)(nil)
	_ caddy.CleanerUpper          = (*ApiAAAHandler)(nil)
	_ caddy.Validator             = (*ApiAAAHandler)(nil)
	_ caddyhttp.MiddlewareHandler = (*ApiAAAHandler)(nil)
	_ caddyfile.Unmarshaler       = (*ApiAAAHandler)(nil)
)
