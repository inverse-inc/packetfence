package aaa

import (
	"context"
	"net/http"
)

type noAuthKey struct{}

// WithNoAuth marks a request api-aaa let through without authentication (a
// no_auth path): nobody was identified. The mark is in the context of the
// request, a client cannot set it.
func WithNoAuth(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), noAuthKey{}, true))
}

// IsNoAuth tells if api-aaa let the request through without authentication.
// Nothing a request of this kind says about who sent it (its Authorization,
// its X-PacketFence-* headers) was checked.
func IsNoAuth(r *http.Request) bool {
	marked, _ := r.Context().Value(noAuthKey{}).(bool)
	return marked
}
