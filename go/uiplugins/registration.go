package uiplugins

// Where the service of a plugin is reached: the host and the port of the
// plugin.conf of its folder (see folder.go). There is no registry: a plugin
// is installed on a server when its folder is there.

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// keep in sync with $NAME_RE in lib/pf/ui_plugins.pm. No "_": the actions of
// a plugin are PLUGIN_<NAME>_<VERB> with "-" written "_", two names that
// differ by them would share their actions.
var nameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// keep in sync with %RESERVED_NAMES in lib/pf/ui_plugins.pm: the icon
// namespaces of the admin UI (vue-awesome), the icons of a plugin are
// registered as "<name>/<icon>" and would replace core icons
var reservedNames = map[string]bool{"regular": true, "brands": true}

// keep in sync with $HOST_RE in lib/pf/ui_plugins.pm: a hostname (RFC 1123)
var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

// ValidName tells if a name is one of a plugin
func ValidName(name string) bool {
	return nameRe.MatchString(name) && !reservedNames[name]
}

// Registration tells core how to reach a plugin service:
// /api/v1/plugin/<name>/<path> is proxied to <scheme>://<host>:<port>/<path>.
//
// The scheme follows the host: http for a loopback host (127.0.0.0/8, ::1,
// localhost: the same host or pod, no network in between), https otherwise,
// with a certificate valid for the host (see RootCAs).
type Registration struct {
	Name string `json:"name"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

// IsLoopback tells if a host is the loopback of the host or pod core runs on
func IsLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// plainHTTP tells if a plugin is reached over plain HTTP, a variable for the
// tests
var plainHTTP = IsLoopback

// Scheme is http for a loopback host, https otherwise
func (r Registration) Scheme() string {
	if plainHTTP(r.Host) {
		return "http"
	}
	return "https"
}

// BaseURL is the URL the plugin service is reached at
func (r Registration) BaseURL() string {
	return r.Scheme() + "://" + net.JoinHostPort(r.Host, strconv.Itoa(r.Port))
}

// Validate checks where a plugin is reached:
//   - name: ^[a-z][a-z0-9-]{0,62}$ (a URL segment), not regular nor brands
//   - host: a hostname or an IP address
//   - port: 1 to 65535
func (r Registration) Validate() error {
	if !ValidName(r.Name) {
		return fmt.Errorf("invalid name %q", r.Name)
	}
	if net.ParseIP(r.Host) == nil && (len(r.Host) > 253 || !hostRe.MatchString(r.Host)) {
		return fmt.Errorf("invalid host %q", r.Host)
	}
	if r.Port < 1 || r.Port > 65535 {
		return fmt.Errorf("invalid port %d", r.Port)
	}
	return nil
}
