package uiplugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Error answers a JSON error like the PacketFence API
func Error(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(struct {
		Message string `json:"message"`
		Status  int    `json:"status"`
	}{message, status})
}

// ProxyMethods are the HTTP methods routed to the proxy: the verbs of the
// catalog API methods, and PUT for the bundle plugins (api-aaa authorizes no
// other). Allowed refuses the ones a manifest does not declare
var ProxyMethods = []string{http.MethodGet, http.MethodOptions, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// the methods that change something on a bundle plugin
var writeMethods = map[string]bool{
	http.MethodPost:   true,
	http.MethodPut:    true,
	http.MethodPatch:  true,
	http.MethodDelete: true,
}

// ErrReadOnly refuses a write while the database is read-only (a cluster
// member that lost the quorum, a read-only replica), like the PacketFence API
var ErrReadOnly = errors.New("the database is read-only, changes are not allowed")

// IsWrite tells if a request changes something on the plugin: for a bundle
// the write methods, for a manifest page create, update and delete (a POST
// search is a read)
func IsWrite(m *Manifest, method, path string) bool {
	if m.IsBundle() {
		return writeMethods[method]
	}
	switch APIMethodOf(m, method, path) {
	case "create", "update", "delete":
		return true
	}
	return false
}

// the manifest API methods a request can be, by HTTP method (the fixed verbs
// of the catalog)
var apiMethodsByVerb = map[string][]string{
	http.MethodGet:     {"list", "item"},
	http.MethodOptions: {"listOptions", "itemOptions"},
	http.MethodPost:    {"search", "create"},
	http.MethodPatch:   {"update"},
	http.MethodDelete:  {"delete"},
}

// ProxyPath is the path of a request to a plugin, on the plugin service:
// what follows /api/v1/plugin/<name>, still URL encoded (an item id the UI
// encoded can hold a "/", eg: items/site%2Fa). false when the request is not
// for that plugin. The name is the router's, decoded: it is compared with the
// decoded name segment (acm%65 is acme).
func ProxyPath(r *http.Request, name string) (string, bool) {
	const prefix = "/api/v1/plugin/"
	escaped := r.URL.EscapedPath()
	if !strings.HasPrefix(escaped, prefix) {
		return "", false
	}
	rest := escaped[len(prefix):]
	end := strings.Index(rest, "/")
	if end < 0 {
		return "", false
	}
	if segment, err := url.PathUnescape(rest[:end]); err != nil || segment != name {
		return "", false
	}
	return rest[end:], true
}

// a decoded path, or a decoded {id}, that cannot move out of where it is
// sent: none of its "/" separated parts is "." or "..", nor empty unless
// allowEmpty. The plugin gets the decoded path too, and a router or a
// path.Clean of it must not land on another endpoint than the one allowed.
func safeDecoded(decoded string, allowEmpty bool) bool {
	for _, part := range strings.Split(decoded, "/") {
		if part == "." || part == ".." || (part == "" && !allowEmpty) {
			return false
		}
	}
	return true
}

// does a request path (URL encoded) match a manifest API path, segment by
// segment: a literal segment is compared with the raw text, as the plugin
// gets it (items/%73earch is not items/search); {id} is one raw segment that
// decodes to a safe value: it may hold a "/" (site%2Fa), no empty, "." or ".."
// part (x%2F..%2F..)
func pathMatches(template, path string) bool {
	t := strings.Split(strings.TrimPrefix(template, "/"), "/")
	s := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(t) != len(s) {
		return false
	}
	for i := range t {
		if t[i] != "{id}" {
			if t[i] != s[i] {
				return false
			}
			continue
		}
		id, err := url.PathUnescape(s[i])
		if err != nil || !safeDecoded(id, false) {
			return false
		}
	}
	return true
}

// APIMethodOf is the manifest API method a request is, "" when the manifest
// does not declare it
func APIMethodOf(m *Manifest, method, path string) string {
	for _, name := range apiMethodsByVerb[method] {
		if a, found := m.API[name]; found && pathMatches(a.Path, path) {
			return name
		}
	}
	return ""
}

// Allowed checks a request against the manifest: it must be one of the API
// methods the manifest declares (path and verb), the admin must satisfy
// menu.can, and the can of the method for create, update and delete.
func Allowed(m *Manifest, method, path string, actions map[string]bool) error {
	actions = m.Effective(actions)
	if !m.Menu.Can.Allowed(actions) {
		return errors.New("the admin roles do not satisfy menu.can")
	}
	apiMethod := APIMethodOf(m, method, path)
	if apiMethod == "" {
		return fmt.Errorf("%s %s is not an API method of the manifest", method, path)
	}
	if a := m.API[apiMethod]; !a.Can.Allowed(actions) {
		return fmt.Errorf("the admin roles do not satisfy api.%s.can", apiMethod)
	}
	return nil
}

// RouteOf is the route of a bundle a request is for: the first one whose
// methods and path match the decoded path, nil when there is none
func RouteOf(m *Manifest, method, decoded string) *BundleRoute {
	return routeOf(m, method, decoded, false)
}

// the first route whose methods and path match, with the case of the path
// ignored when fold
func routeOf(m *Manifest, method, decoded string, fold bool) *BundleRoute {
	if m.Bundle == nil {
		return nil
	}
	if !strings.HasPrefix(decoded, "/") {
		decoded = "/" + decoded
	}
	for i := range m.Bundle.Routes {
		if m.Bundle.Routes[i].matches(method, decoded, fold) {
			return &m.Bundle.Routes[i]
		}
	}
	return nil
}

// withoutPathParameters is a decoded path without the ";parameters" of its
// parts (/write;x/do is /write/do), which some routers ignore
func withoutPathParameters(decoded string) string {
	if !strings.Contains(decoded, ";") {
		return decoded
	}
	parts := strings.Split(decoded, "/")
	for i, part := range parts {
		parts[i], _, _ = strings.Cut(part, ";")
	}
	return strings.Join(parts, "/")
}

// segmented is a path (URL encoded) as a router that splits it before
// decoding reads it: decoded, but for an encoded "/" or "\", which stay
// encoded inside their part (/public%2Fsecret is the part "public%2Fsecret",
// not /public/secret). false when the path does not decode.
func segmented(path string) (string, bool) {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		decoded, err := url.PathUnescape(part)
		if err != nil {
			return "", false
		}
		parts[i] = strings.NewReplacer("/", "%2F", "\\", "%5C").Replace(decoded)
	}
	return strings.Join(parts, "/"), true
}

// safeReading tells if a decoded path, as a router may read it, holds no "."
// or ".." part, nor an empty part before its end
func safeReading(decoded string) bool {
	rest := strings.TrimPrefix(decoded, "/")
	if !safeDecoded(rest, true) {
		return false
	}
	parts := strings.Split(rest, "/")
	return !slices.Contains(parts[:len(parts)-1], "")
}

// RoutesOf are the routes of a bundle a request is checked with, path is the
// one of the request, URL encoded. The first is the route of the path as it
// is matched, decoded (RouteOf). The others are the routes the path gives
// when it is read as the router of the plugin may read it, in any
// combination of:
//   - an encoded "/" (%2F) kept inside its part, not a separator
//   - a "\" (%5C) as a separator
//   - its case ignored
//   - without the ";parameters" of its parts
//   - without the "/" at its end
//   - with a "/" added at its end
//
// The plugin gets the path as the admin wrote it and routes it with its own
// router: a Go ServeMux keeps an encoded "/" in one part (GET /public%2Fsecret
// is the file "public/secret" of /{file}, not under /public/), Express
// ignores the case and the "/" at the end (/WRITE/do and /admin reach the
// handlers of /write/do and /admin/), Tomcat removes the ";parameters" then
// cleans the path (/public/..;/admin is /admin).
//
// The answer is a single nil, a request to refuse, when the path cannot be
// read, when one of these readings holds a "." or ".." part or an empty one
// before its end, and when one of them has no route: the handler such a
// router would give it to is one no route opens. Only the reading with a "/"
// added may be without a route, it is the same handler for such a router.
func RoutesOf(m *Manifest, method, path string) []*BundleRoute {
	refused := []*BundleRoute{nil}
	decoded, err := url.PathUnescape(path)
	if err != nil {
		return refused
	}
	if !strings.HasPrefix(decoded, "/") {
		decoded = "/" + decoded
	}
	first := RouteOf(m, method, decoded)
	if first == nil {
		return refused
	}
	routes := []*BundleRoute{first}
	bases := []string{decoded}
	if kept, ok := segmented(path); ok && kept != decoded {
		bases = append(bases, kept)
	}
	if strings.Contains(decoded, "\\") {
		bases = append(bases, strings.ReplaceAll(decoded, "\\", "/"))
	}
	for _, base := range bases {
		for _, path := range []string{base, withoutPathParameters(base)} {
			if !safeReading(path) {
				return refused
			}
			// the readings that need a route, then the one that may not
			readings := []string{path}
			if trimmed := strings.TrimRight(path, "/"); trimmed != path && trimmed != "" {
				readings = append(readings, trimmed)
			}
			required := len(readings)
			if !strings.HasSuffix(path, "/") {
				readings = append(readings, path+"/")
			}
			for i, reading := range readings {
				for _, fold := range []bool{false, true} {
					route := routeOf(m, method, reading, fold)
					if route == nil {
						if i < required {
							return refused
						}
						continue
					}
					if !slices.Contains(routes, route) {
						routes = append(routes, route)
					}
				}
			}
		}
	}
	return routes
}

// AllowedPassthrough checks a request to a bundle plugin: the admin must
// satisfy menu.can and the can of the route of the request (RouteOf), a
// request without a route is refused. The path, once decoded, cannot hold a
// "." or ".." part, even from an encoded "/" (x%2F..%2Fother), nor an empty
// part before its end (a//b): a plugin that cleans such a path would land on
// another route than the one checked here.
//
// The plugin gets the path as the admin wrote it and routes it with its own
// router, which may not read it as it is matched here. So the admin needs
// the can of every route the path gives when it is read as such a router may
// read it (RoutesOf), not only of the first one: a reader reaches neither
// the handler of /write/do with /WRITE/do, nor a file of /{file} with
// /public%2Fsecret because /public/* is open to the readers. And a request
// one of these readings of which has no route is refused, as one without a
// route.
func AllowedPassthrough(m *Manifest, method, path string, actions map[string]bool) error {
	actions = m.Effective(actions)
	if !m.Menu.Can.Allowed(actions) {
		return errors.New("the admin roles do not satisfy menu.can")
	}
	if !slices.Contains(ProxyMethods, method) {
		return fmt.Errorf("%s is not allowed", method)
	}
	decoded, err := url.PathUnescape(path)
	if err != nil || !safeDecoded(strings.TrimPrefix(decoded, "/"), true) {
		return fmt.Errorf("invalid path %s", path)
	}
	if parts := strings.Split(strings.TrimPrefix(decoded, "/"), "/"); slices.Contains(parts[:len(parts)-1], "") {
		return fmt.Errorf("invalid path %s", path)
	}
	routes := RoutesOf(m, method, path)
	if routes[0] == nil {
		return fmt.Errorf("%s %s is not a route of the manifest, as written or as a router may read it", method, path)
	}
	for _, route := range routes {
		if !route.Can.Allowed(actions) {
			return fmt.Errorf("the admin roles do not satisfy the can of the route %s", route.Path)
		}
	}
	return nil
}

// AllowedPublic checks a request to a public path of a plugin, one api-aaa
// lets through without authentication: there is no admin, so no can to
// satisfy. What does not depend on the admin still holds: a manifest page
// answers only the API methods it declares (path and verb), a bundle plugin
// only the methods of the proxy (ProxyMethods), on a path with no "." or ".."
// part. A public path is written with nothing encoded and api-aaa compares it
// with the path as the client wrote it: a path with a "%" is not one, and the
// plugin, which gets the path still encoded, could route it elsewhere than
// the path made public (items%2Fpublic is one segment for a router).
func AllowedPublic(m *Manifest, method, path string) error {
	if strings.Contains(path, "%") {
		return fmt.Errorf("invalid path %s", path)
	}
	if !m.IsBundle() {
		if APIMethodOf(m, method, path) == "" {
			return fmt.Errorf("%s %s is not an API method of the manifest", method, path)
		}
		return nil
	}
	// the methods of the proxy, not the table of the actions of a method:
	// there is no admin and no action here
	if !proxyMethod(method) {
		return fmt.Errorf("%s is not allowed", method)
	}
	decoded, err := url.PathUnescape(path)
	if err != nil || !safeDecoded(strings.TrimPrefix(decoded, "/"), true) {
		return fmt.Errorf("invalid path %s", path)
	}
	return nil
}

// proxyMethod reports whether a method is one of the proxy (ProxyMethods)
func proxyMethod(method string) bool {
	for _, known := range ProxyMethods {
		if method == known {
			return true
		}
	}
	return false
}

// AdminRoles are the admin roles api-aaa sets in X-PacketFence-Admin-Roles
// (the names of the roles, eg: ALL, not their actions)
func AdminRoles(r *http.Request) []string {
	roles := []string{}
	for _, role := range strings.Split(r.Header.Get("X-PacketFence-Admin-Roles"), ",") {
		if role = strings.TrimSpace(role); role != "" {
			roles = append(roles, role)
		}
	}
	return roles
}

// Identity is the admin a request to a plugin is made for, as api-aaa checked
// it
type Identity struct {
	// Recheck gives the actions of the admin as api-aaa would find them now,
	// false when the session the request was made with is over (logged out,
	// expired). An open WebSocket is checked again with it, see Proxy. nil:
	// the one of the Fetcher (Fetcher.Recheck), if any.
	Recheck func(ctx context.Context) (actions map[string]bool, ok bool)

	Username string
	Roles    []string
	Actions  map[string]bool
	// Anonymous is a request to a public path of the plugin (no_auth in
	// api-aaa): nobody was identified, the rest is empty
	Anonymous bool
}

// IdentityOf is the identity api-aaa set on a request, with the actions of its
// roles
func IdentityOf(r *http.Request, actions map[string]bool) Identity {
	return Identity{Username: r.Header.Get("X-PacketFence-Username"), Roles: AdminRoles(r), Actions: actions}
}

// the identity headers passed to a plugin
const (
	UsernameHeader = "X-PacketFence-Username"
	RolesHeader    = "X-PacketFence-Admin-Roles"
	ActionsHeader  = "X-PacketFence-Admin-Actions"
)

// isIdentityLike tells if a request header could be read as an identity
// header by a plugin: X-PacketFence-* in any case, with "_" for "-" (CGI and
// WSGI servers map both to HTTP_X_PACKETFENCE_*)
func isIdentityLike(name string) bool {
	n := strings.ReplaceAll(strings.ToLower(name), "_", "-")
	return strings.HasPrefix(n, "x-packetfence-")
}

// the headers of the admin request that are not passed to a plugin: the admin
// token never is
var pluginDroppedHeaders = []string{"Authorization", "Cookie", "Proxy-Authorization", "Accept-Encoding"}

// limits of a request to a plugin
const (
	maxProxyBody     = 10 << 20
	maxProxyDuration = 60 * time.Second
)

// the headers of a plugin answer: only its JSON content, under the PacketFence
// origin it cannot be a page, set cookies or open CORS
func answerHeaders(contentLength int64) http.Header {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; sandbox")
	h.Set("Cache-Control", "no-store")
	if contentLength >= 0 {
		h.Set("Content-Length", strconv.FormatInt(contentLength, 10))
	}
	return h
}

// errPluginAnswer is a plugin answer that is not passed to the admin
type errPluginAnswer struct{ reason string }

func (e errPluginAnswer) Error() string { return e.reason }

// checkAnswer replaces the headers of a plugin answer: a redirect, an
// authentication challenge (which the UI would read as the end of the admin
// session) or anything else than JSON is refused
func checkAnswer(resp *http.Response) error {
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return errPluginAnswer{fmt.Sprintf("answered a redirect (%d)", resp.StatusCode)}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusProxyAuthRequired:
		return errPluginAnswer{fmt.Sprintf("answered %d", resp.StatusCode)}
	case resp.ContentLength > maxProxyBody:
		return errPluginAnswer{fmt.Sprintf("answer larger than %d bytes", maxProxyBody)}
	}
	// the answer is read whole (up to the limit) and checked as JSON before
	// anything is sent to the admin
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyBody+1))
	resp.Body.Close()
	if err != nil {
		return err
	}
	if len(data) > maxProxyBody {
		return errPluginAnswer{fmt.Sprintf("answer larger than %d bytes", maxProxyBody)}
	}
	if len(data) > 0 {
		mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if err != nil || (mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json")) {
			return errPluginAnswer{fmt.Sprintf("answered %q, not JSON", resp.Header.Get("Content-Type"))}
		}
		if !json.Valid(data) {
			return errPluginAnswer{"answered invalid JSON"}
		}
	}
	resp.Header = answerHeaders(int64(len(data)))
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	return nil
}

// checkPassthroughAnswer replaces the headers of the answer of a bundle
// plugin. Redirects and authentication challenges are refused, as for a
// manifest page. A JSON answer is passed as JSON; anything else is passed as
// a download (Content-Disposition: attachment, its own media type), never as
// a page of the PacketFence origin.
func checkPassthroughAnswer(resp *http.Response) error {
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return errPluginAnswer{fmt.Sprintf("answered a redirect (%d)", resp.StatusCode)}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusProxyAuthRequired:
		return errPluginAnswer{fmt.Sprintf("answered %d", resp.StatusCode)}
	case resp.ContentLength > maxProxyBody:
		return errPluginAnswer{fmt.Sprintf("answer larger than %d bytes", maxProxyBody)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyBody+1))
	resp.Body.Close()
	if err != nil {
		return err
	}
	if len(data) > maxProxyBody {
		return errPluginAnswer{fmt.Sprintf("answer larger than %d bytes", maxProxyBody)}
	}
	h := answerHeaders(int64(len(data)))
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	isJSON := err == nil && (mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"))
	if len(data) > 0 && !isJSON {
		if err != nil || mediaType == "" {
			mediaType = "application/octet-stream"
		}
		h.Set("Content-Type", mediaType)
		disposition := "attachment"
		if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
			disposition = mime.FormatMediaType("attachment", map[string]string{"filename": params["filename"]})
		}
		h.Set("Content-Disposition", disposition)
	}
	resp.Header = h
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	return nil
}

// IsWebSocket tells if a request opens a WebSocket
func IsWebSocket(r *http.Request) bool {
	return r.Method == http.MethodGet &&
		strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		headerHasToken(r.Header, "Connection", "upgrade")
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, value := range h.Values(name) {
		for _, t := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

// SameOrigin tells if a request was sent by a page of the origin it is sent
// to (the Origin header the browser sets): the scheme, and the host with its
// port, the admin reached PacketFence with. The host is the Host of the
// request, nothing else: a reverse proxy in front of PacketFence must pass
// the Host of the admin (X-Forwarded-Host is a header any client can send).
// The scheme is https when the request came over TLS, as it does through
// haproxy-admin, or through a proxy that says so (X-Forwarded-Proto): a page
// loaded without TLS is not of the origin of the admin UI.
func SameOrigin(r *http.Request) bool {
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.Host == "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil || headerHasToken(r.Header, "X-Forwarded-Proto", "https") {
		scheme = "https"
	}
	return strings.EqualFold(origin.Scheme, scheme) && strings.EqualFold(origin.Host, r.Host)
}

// the headers of the answer of a plugin accepting a WebSocket
var webSocketAnswerHeaders = []string{"Upgrade", "Connection", "Sec-WebSocket-Accept", "Sec-WebSocket-Protocol", "Sec-WebSocket-Extensions"}

// checkWebSocketAnswer passes the answer of a plugin to a WebSocket request:
// the switch to the WebSocket protocol with only its own headers (no cookie),
// anything else as checkPassthroughAnswer
func checkWebSocketAnswer(resp *http.Response) error {
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return checkPassthroughAnswer(resp)
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") {
		return errPluginAnswer{fmt.Sprintf("switched to %q, not a WebSocket", resp.Header.Get("Upgrade"))}
	}
	h := http.Header{}
	for _, name := range webSocketAnswerHeaders {
		if values := resp.Header.Values(name); len(values) > 0 {
			h[http.CanonicalHeaderKey(name)] = values
		}
	}
	resp.Header = h
	return nil
}

// the limits of the WebSockets of a Fetcher, when it does not set its own
const (
	// DefaultMaxWebSockets is the most WebSockets open at once through a
	// Fetcher, DefaultMaxWebSocketsPerAdmin for one admin. Each holds, as
	// long as it lasts, one of the connections haproxy-admin allows to the
	// API (maxconn 100 on the servers of its backend api): the rest is left
	// to the calls of the API.
	DefaultMaxWebSockets         = 50
	DefaultMaxWebSocketsPerAdmin = 10
	// DefaultMaxWebSocketDuration is how long a WebSocket lasts at most: the
	// code of the plugin opens another one, checked as the first
	DefaultMaxWebSocketDuration = 12 * time.Hour
	// DefaultWebSocketRecheckInterval is how often an open WebSocket is
	// checked again: the session, the can of its route, the read-only state
	DefaultWebSocketRecheckInterval = 30 * time.Second
)

// WebSocketLimits are the limits of the WebSockets of a Fetcher, a zero
// value is the default one
type WebSocketLimits struct {
	Max, PerAdmin     int
	Duration, Recheck time.Duration
}

// webSocketLimits are the limits of the Fetcher, with the defaults
func (f *Fetcher) webSocketLimits() WebSocketLimits {
	f.lock.Lock()
	limits := f.WebSockets
	f.lock.Unlock()
	if limits.Max <= 0 {
		limits.Max = DefaultMaxWebSockets
	}
	if limits.PerAdmin <= 0 {
		limits.PerAdmin = DefaultMaxWebSocketsPerAdmin
	}
	if limits.Duration <= 0 {
		limits.Duration = DefaultMaxWebSocketDuration
	}
	if limits.Recheck <= 0 {
		limits.Recheck = DefaultWebSocketRecheckInterval
	}
	return limits
}

// acquireWebSocket counts a WebSocket an admin opens, false when there are
// too many: releaseWebSocket when it is closed
func (f *Fetcher) acquireWebSocket(username string) bool {
	limits := f.webSocketLimits()
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.webSockets >= limits.Max || f.webSocketsOf[username] >= limits.PerAdmin {
		return false
	}
	if f.webSocketsOf == nil {
		f.webSocketsOf = map[string]int{}
	}
	f.webSockets++
	f.webSocketsOf[username]++
	return true
}

func (f *Fetcher) releaseWebSocket(username string) {
	f.lock.Lock()
	defer f.lock.Unlock()
	f.webSockets--
	if f.webSocketsOf[username]--; f.webSocketsOf[username] <= 0 {
		delete(f.webSocketsOf, username)
	}
}

// webSocketOver tells why an open WebSocket must be closed, "" when it may
// go on: what was checked when it was opened is checked again. The session
// of the admin is over, the admin lost menu.can or the can of the route (the
// manifest is the current one), or the database became read-only and the
// route also takes writes.
func (f *Fetcher) webSocketOver(ctx context.Context, registration Registration, manifest *Manifest, path string, identity Identity, readOnly func(context.Context) bool) string {
	// the plugin as it is now: removed (its folder is gone) or refused, it
	// has no WebSocket
	current, found := f.Registration(ctx, registration.Name)
	if !found || current != registration {
		return "the plugin is not installed anymore, or is reached elsewhere"
	}
	if manifest = f.Manifest(ctx, registration); manifest == nil {
		return "the manifest of the plugin is refused"
	}
	if !manifest.IsBundle() || manifest.Bundle == nil || !manifest.Bundle.WebSockets {
		return "the plugin has no WebSockets anymore"
	}
	actions := identity.Actions
	if identity.Recheck != nil {
		current, ok := identity.Recheck(ctx)
		if !ok {
			return "the session is over"
		}
		actions = current
	}
	if err := AllowedPassthrough(manifest, http.MethodGet, path, actions); err != nil {
		return err.Error()
	}
	if readOnly != nil && webSocketWrites(manifest, path) && readOnly(ctx) {
		return ErrReadOnly.Error()
	}
	return ""
}

// webSocketWrites tells if what a WebSocket carries may change something on
// the plugin. The messages of a WebSocket are not requests, nothing tells a
// read from a write but its route: one for GET and OPTIONS only is declared
// as reading, any other (no methods, or a write method too) is taken as
// writing. Every route the path gives is looked at (RoutesOf), as when the
// request is allowed: the router of the plugin may give /TERM to the handler
// of a writing /term while /* only reads.
func webSocketWrites(m *Manifest, path string) bool {
	for _, route := range RoutesOf(m, http.MethodGet, path) {
		if route == nil || len(route.Methods) == 0 {
			return true
		}
		for _, method := range route.Methods {
			if writeMethods[method] {
				return true
			}
		}
	}
	return false
}

// watchWebSocket closes an open WebSocket (cancel) once it is over
// (webSocketOver), or after the longest duration of one (WebSocketLimits)
func (f *Fetcher) watchWebSocket(ctx context.Context, cancel context.CancelFunc, registration Registration, manifest *Manifest, path string, identity Identity, readOnly func(context.Context) bool) {
	limits := f.webSocketLimits()
	end := time.NewTimer(limits.Duration)
	defer end.Stop()
	recheck := time.NewTicker(limits.Recheck)
	defer recheck.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-end.C:
			f.log(ctx, fmt.Sprintf("UI plugin %q: WebSocket of %q closed after %s", registration.Name, identity.Username, limits.Duration))
			cancel()
			return
		case <-recheck.C:
			if reason := f.webSocketOver(ctx, registration, manifest, path, identity, readOnly); reason != "" {
				f.log(ctx, fmt.Sprintf("UI plugin %q: WebSocket of %q closed: %s", registration.Name, identity.Username, reason))
				cancel()
				return
			}
		}
	}
}

// Proxy passes a request to the service of an installed plugin: path is the
// path on the plugin service, URL encoded (ProxyPath), identity the admin
// api-aaa checked. The request is checked with Allowed against the manifest
// of the plugin (the manifest.json of its folder). A request to a public
// path of the plugin (an Anonymous identity) is checked with AllowedPublic
// instead: the plugin gets empty identity headers, signed, and never a
// token. The plugin gets the identity headers (its X-PacketFence-* headers
// are only these), never the admin token. Its answer must be JSON: it is
// passed with fixed headers. A plugin whose manifest is refused, that does
// not answer, or answers something else is a 502.
//
// A bundle plugin (template "bundle", with the bundle.js of its folder) is
// passed through: any path, checked
// with AllowedPassthrough, any content type, for up to its bundle.timeout. A
// write (IsWrite) is refused while readOnly says the database is read-only.
//
// A bundle plugin whose manifest sets bundle.websockets also gets the
// WebSockets its code opens (IsWebSocket, from a page of the same origin):
// checked and signed as a GET, its answer is the switch to the WebSocket
// protocol (checkWebSocketAnswer), which the plugin gives within the timeout
// of the calls. Once open it has no such timeout, and what was checked to
// open it does not hold forever: it is checked again at an interval
// (webSocketOver: the session of the admin with identity.Recheck, the can of
// the route, the read-only state) and closed when it fails, or after its
// longest duration. There are only so many of them at once, in all and for
// an admin (429 above): the WebSocketLimits of the Fetcher. While the
// database is read-only, one is only opened, and kept, on a route that takes
// no write (webSocketWrites).
func (f *Fetcher) Proxy(w http.ResponseWriter, r *http.Request, registration Registration, path string, identity Identity, readOnly func(context.Context) bool) {
	name := registration.Name
	// why there is none is logged (ManifestOrError), not answered
	manifest := f.Manifest(r.Context(), registration)
	if manifest == nil {
		Error(w, http.StatusBadGateway, fmt.Sprintf("The plugin %q is unavailable", name))
		return
	}
	timeout := maxProxyDuration
	allowed, answer, rt := Allowed, checkAnswer, roundTripper{name: name}
	if manifest.IsBundle() {
		timeout = manifest.PassthroughTimeout()
		allowed, answer = AllowedPassthrough, checkPassthroughAnswer
	}
	webSocket := IsWebSocket(r)
	if webSocket {
		// the browser authenticates a WebSocket with the token cookie: it is
		// sent whatever page opened it, only one of the admin UI may
		if !manifest.IsBundle() || manifest.Bundle == nil || !manifest.Bundle.WebSockets {
			Error(w, http.StatusBadRequest, fmt.Sprintf("Plugin %q: no WebSockets", name))
			return
		}
		if !SameOrigin(r) {
			Error(w, http.StatusForbidden, fmt.Sprintf("Plugin %q: cross-origin WebSocket refused", name))
			return
		}
	}
	var ctx context.Context
	// the context of the admin's request, before the timeouts added below:
	// canceled only when the admin left
	client := r.Context()
	clientGone := func() bool { return errors.Is(client.Err(), context.Canceled) }
	var cancel context.CancelFunc
	if webSocket {
		// the connection lasts as long as the admin keeps it open, canceling
		// the context closes it: no timeout, but for the answer of the
		// plugin to the request that opens it
		ctx, cancel = context.WithCancel(r.Context())
		opening := time.AfterFunc(timeout, cancel)
		defer opening.Stop()
		answer = func(resp *http.Response) error {
			if err := checkWebSocketAnswer(resp); err != nil {
				return err
			}
			if resp.StatusCode == http.StatusSwitchingProtocols && opening.Stop() {
				go f.watchWebSocket(ctx, cancel, registration, manifest, path, identity, readOnly)
			}
			return nil
		}
	} else {
		ctx, cancel = context.WithTimeout(r.Context(), timeout)
	}
	defer cancel()
	r = r.WithContext(ctx)
	if identity.Anonymous {
		// nothing of an admin reaches the plugin: no name, no role, no
		// action, and no token (the Authorization of the request was not
		// checked)
		identity = Identity{Anonymous: true}
		r.Header.Del("Authorization")
		allowed = func(m *Manifest, method, path string, _ map[string]bool) error {
			return AllowedPublic(m, method, path)
		}
	}
	if err := allowed(manifest, r.Method, path, identity.Actions); err != nil {
		Error(w, http.StatusForbidden, fmt.Sprintf("Plugin %q: %s", name, err))
		return
	}
	if IsWrite(manifest, r.Method, path) && readOnly != nil && readOnly(ctx) {
		Error(w, http.StatusForbidden, fmt.Sprintf("Plugin %q: %s", name, ErrReadOnly))
		return
	}
	if webSocket {
		// only for an identified admin: what keeps a WebSocket open is the
		// session of its admin, checked again while it is open, and the
		// number an admin may open. A request nobody is identified on (a
		// path open without a login) has neither.
		if identity.Username == "" {
			Error(w, http.StatusForbidden, fmt.Sprintf("Plugin %q: a WebSocket needs an identified admin", name))
			return
		}
		// a GET, but its messages may write: not on a read-only member
		// unless its route only reads
		if readOnly != nil && webSocketWrites(manifest, path) && readOnly(ctx) {
			Error(w, http.StatusForbidden, fmt.Sprintf("Plugin %q: %s", name, ErrReadOnly))
			return
		}
		if identity.Recheck == nil && f.Recheck != nil {
			identity.Recheck = f.Recheck(r, identity)
		}
		if !f.acquireWebSocket(identity.Username) {
			Error(w, http.StatusTooManyRequests, fmt.Sprintf("Plugin %q: too many WebSockets are open", name))
			return
		}
		defer f.releaseWebSocket(identity.Username)
	}
	// Allowed and AllowedPassthrough decoded it: the whole path decodes
	decoded, err := url.PathUnescape(path)
	if err != nil {
		Error(w, http.StatusBadRequest, fmt.Sprintf("Plugin %q: invalid path", name))
		return
	}
	if r.ContentLength > maxProxyBody {
		Error(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("A request to a plugin is limited to %d bytes", maxProxyBody))
		return
	}
	// read whole (at most maxProxyBody): the signature covers its SHA-256
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxProxyBody))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			Error(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("A request to a plugin is limited to %d bytes", maxProxyBody))
			return
		}
		Error(w, http.StatusBadRequest, fmt.Sprintf("Plugin %q: the request body could not be read", name))
		return
	}
	bodySHA256 := BodySHA256(body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	if len(body) == 0 {
		r.Body = http.NoBody
	}
	target, err := url.Parse(registration.BaseURL())
	if err != nil {
		Error(w, http.StatusBadGateway, err.Error())
		return
	}
	actions := strings.Join(manifest.ActionsFor(f.Catalog, identity.Actions), ",")
	proxy := &httputil.ReverseProxy{
		Transport: rt,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = target.Scheme
			pr.Out.URL.Host = target.Host
			// the encoding of the admin request is kept (an id with a "/")
			pr.Out.URL.Path = decoded
			pr.Out.URL.RawPath = path
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery
			pr.Out.Host = target.Host
			for _, header := range pluginDroppedHeaders {
				pr.Out.Header.Del(header)
			}
			// the origin of a WebSocket is checked here (SameOrigin): the
			// plugin, reached at another host, would refuse it
			if webSocket {
				pr.Out.Header.Del("Origin")
			}
			// only the identity set here: not the client's, whatever their
			// spelling, and not lost to a Connection header listing them
			for header := range pr.Out.Header {
				if isIdentityLike(header) {
					delete(pr.Out.Header, header)
				}
			}
			pr.Out.Header.Set(UsernameHeader, identity.Username)
			pr.Out.Header.Set(RolesHeader, strings.Join(identity.Roles, ","))
			pr.Out.Header.Set(ActionsHeader, actions)
			// a bundle plugin is the code of a package installed on the
			// server: its own calls to the PacketFence API run with the token,
			// and the rights, of the admin. Not without an admin: on a path
			// that needs no login, Authorization is whatever the client sent
			// Not on a WebSocket either: api-aaa passes the token of its
			// cookie as Authorization, and the plugin would keep it for
			// as long as the WebSocket lasts
			if manifest.IsBundle() && identity.Username != "" && !webSocket {
				if token := pr.In.Header.Get("Authorization"); token != "" {
					pr.Out.Header.Set(AdminTokenHeader, token)
				}
			}
			// the plugin checks that the request comes from PacketFence
			signed := SignedRequest{
				Method:     pr.Out.Method,
				Path:       pr.Out.URL.EscapedPath(),
				Query:      pr.Out.URL.RawQuery,
				Username:   identity.Username,
				Roles:      strings.Join(identity.Roles, ","),
				Actions:    actions,
				BodySHA256: bodySHA256,
			}
			if ts, sig := signHeaders(name, signed, time.Now()); sig != "" {
				pr.Out.Header.Set(TimestampHeader, ts)
				pr.Out.Header.Set(SignatureHeader, sig)
			}
			pr.SetXForwarded()
		},
		ModifyResponse: answer,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			msg := fmt.Sprintf("UI plugin %q: %s %s failed: %s%s", name, r.Method, path, err, errorHint(name, err))
			if clientGone() {
				// the admin left (closed the page, stopped the request): says
				// nothing of the plugin, not an error
				f.log(ctx, msg)
			} else {
				f.logWith(f.LogError, ctx, msg)
			}
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				Error(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("A request to a plugin is limited to %d bytes", maxProxyBody))
				return
			}
			Error(w, http.StatusBadGateway, fmt.Sprintf("The plugin %q is unavailable", name))
		},
	}
	proxy.ServeHTTP(w, r)
}
