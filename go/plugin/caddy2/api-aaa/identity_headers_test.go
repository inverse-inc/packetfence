package apiaaa

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/julienschmidt/httprouter"
)

// The identity headers are the ones api-aaa sets: what a client sends as
// X-PacketFence-Username or -Admin-Roles never reaches what comes after, on a
// path without a login (nothing would overwrite it) as on the others.
func TestApiAAADropsIdentityHeaders(t *testing.T) {
	h := *apiAAA
	h.NoAuthPaths = map[string]bool{"/api/v1/pki/acme/*": true}
	var got http.Header
	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		got = r.Header.Clone()
		return nil
	})
	forge := func(r *http.Request) {
		r.Header.Set("X-PacketFence-Username", "forged")
		r.Header.Set("X-PacketFence-Admin-Roles", "ALL")
		r.Header.Set("X-PacketFence-Admin-Actions", "SYSTEM_READ")
		r.Header.Set("X-PacketFence-Admin-Token", "forged")
		r.Header["x_packetfence_admin_roles"] = []string{"ALL"}
	}
	identity := func() string {
		return got.Get("X-PacketFence-Username") + "|" + got.Get("X-PacketFence-Admin-Roles") + "|" +
			got.Get("X-PacketFence-Admin-Actions") + "|" + got.Get("X-PacketFence-Admin-Token") + "|" +
			fmt.Sprint(got["x_packetfence_admin_roles"])
	}

	// no login: no identity
	req, _ := http.NewRequest("GET", "/api/v1/pki/acme/directory", nil)
	forge(req)
	if err := h.ServeHTTP(httptest.NewRecorder(), req, next); err != nil || got == nil {
		t.Fatalf("no_auth path not passed: %v", err)
	}
	if identity() != "||||[]" {
		t.Errorf("no_auth path: the identity of the client was passed: %s", identity())
	}

	// a login: the identity of the token
	webservices := pfconfigdriver.GetStruct(ctx, "PfConfWebservices").(*pfconfigdriver.PfConfWebservices)
	login, _ := http.NewRequest("POST", "/login",
		bytes.NewBuffer([]byte(fmt.Sprintf(`{"username":"%s", "password":"%s"}`, webservices.User, webservices.Pass))))
	recorder := httptest.NewRecorder()
	h.handleLogin(recorder, login, httprouter.Params{})
	var tokenResp map[string]string
	json.Unmarshal(recorder.Body.Bytes(), &tokenResp)
	got = nil
	req, _ = http.NewRequest("GET", "/api/v1/something-that-will-hopefuly-never-exist", nil)
	forge(req)
	req.Header.Set("Authorization", "Bearer "+tokenResp["token"])
	if err := h.ServeHTTP(httptest.NewRecorder(), req, next); err != nil || got == nil {
		t.Fatalf("authenticated request not passed: %v", err)
	}
	if got.Get("X-PacketFence-Username") != webservices.User || got.Get("X-PacketFence-Admin-Roles") == "" ||
		got.Get("X-PacketFence-Admin-Token") != "" || got.Get("X-PacketFence-Admin-Actions") != "" || got["x_packetfence_admin_roles"] != nil {
		t.Errorf("authenticated request: %s", identity())
	}
}

// A trailer is not a way around: what comes after api-aaa gets no trailer,
// announced or not, whatever the client sends after its body
func TestApiAAADropsTrailers(t *testing.T) {
	h := *apiAAA
	h.NoAuthPaths = map[string]bool{"/api/v1/pki/acme/*": true}
	var body string
	var trailer http.Header
	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		data, _ := io.ReadAll(r.Body)
		body, trailer = string(data), r.Trailer.Clone()
		return nil
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r, next)
	}))
	defer server.Close()

	for _, announce := range []string{"Trailer: X-PacketFence-Username, X-PacketFence-Admin-Roles\r\n", ""} {
		body, trailer = "", nil
		conn, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(conn, "POST /api/v1/pki/acme/new-order HTTP/1.1\r\nHost: pf\r\nTransfer-Encoding: chunked\r\n%sConnection: close\r\n\r\n"+
			"5\r\nhello\r\n0\r\nX-PacketFence-Username: forged\r\nX-PacketFence-Admin-Roles: ALL\r\n\r\n", announce)
		io.Copy(io.Discard, conn)
		conn.Close()
		if body != "hello" {
			t.Fatalf("announced %q: the request did not reach the next handler (body %q)", announce, body)
		}
		if len(trailer) != 0 {
			t.Errorf("announced %q: trailers passed: %v", announce, trailer)
		}
	}
}
