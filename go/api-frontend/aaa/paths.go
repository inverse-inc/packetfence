package aaa

import (
	"net/http"
	"strings"
)

var publicPaths = []string{
	apiPrefix + "/translations",
	apiPrefix + "/translation/",
	apiPrefix + "/configurator/",
}

func IsPathPublic(path string) bool {
	for _, s := range publicPaths {
		if strings.HasPrefix(path, s) {
			return true
		}
	}
	return false
}

// the headers api-aaa and the plugin proxy set on a request for what comes
// after them (the Perl API, pfpki, the UI plugins): who the admin is, what
// they may do, their token, the signature of the proxy
var identityHeaders = map[string]bool{
	"x-packetfence-username":         true,
	"x-packetfence-admin-roles":      true,
	"x-packetfence-admin-actions":    true,
	"x-packetfence-admin-token":      true,
	"x-packetfence-plugin-timestamp": true,
	"x-packetfence-plugin-signature": true,
}

// DropIdentityHeaders removes the identity headers a client sent, whatever
// their case, with "_" for "-" too (CGI and WSGI servers read both as the
// same header). Only api-aaa sets them, once it has identified the admin: on
// a path that needs no login (no_auth, IsPathPublic) nothing overwrites them,
// and a client would otherwise pass for the admin, with the roles, it names.
func DropIdentityHeaders(header http.Header) {
	for name := range header {
		if identityHeaders[strings.ReplaceAll(strings.ToLower(name), "_", "-")] {
			delete(header, name)
		}
	}
}
