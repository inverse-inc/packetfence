package aaa

import (
	"net/http/httptest"
	"testing"
)

func TestNoAuth(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/v1/pki/acme/directory", nil)
	// what a client can send does not mark a request
	r.Header.Set("X-PacketFence-No-Auth", "true")
	if IsNoAuth(r) {
		t.Error("a request is not marked before WithNoAuth")
	}
	marked := WithNoAuth(r)
	if !IsNoAuth(marked) {
		t.Error("WithNoAuth marks the request")
	}
	if IsNoAuth(r) {
		t.Error("WithNoAuth does not mark the request it was given")
	}
	if !IsNoAuth(marked.WithContext(marked.Context())) {
		t.Error("the mark follows the context of the request")
	}
}
