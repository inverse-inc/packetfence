package apiaaa

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddytest"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/go-utils/sharedutils"
	"github.com/inverse-inc/packetfence/go/api-frontend/aaa"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/julienschmidt/httprouter"
)

var ctx = log.LoggerNewContext(context.Background())
var apiAAA = buildApiAAAHandler(ctx)

func buildApiAAAHandler(ctx context.Context) *ApiAAAHandler {
	a := ApiAAAHandler{}
	a.buildApiAAAHandler(ctx)
	return &a
}

func TestApiAAALogin(t *testing.T) {
	ctx := context.Background()
	webservices := pfconfigdriver.GetStruct(ctx, "PfConfWebservices").(*pfconfigdriver.PfConfWebservices)
	req, _ := http.NewRequest(
		"POST",
		"/login",
		bytes.NewBuffer([]byte(fmt.Sprintf(`{"username":"%s", "password":"%s"}`, webservices.User, webservices.Pass))),
	)

	recorder := httptest.NewRecorder()
	apiAAA.handleLogin(recorder, req, httprouter.Params{})

	if recorder.Code != http.StatusOK {
		t.Error("Wrong status code from handleStart")
	}

	req, _ = http.NewRequest(
		"POST",
		"/login",
		bytes.NewBuffer([]byte(fmt.Sprintf(`{"username":"%s", "password":"badPwd"}`, webservices.User))),
	)

	recorder = httptest.NewRecorder()
	apiAAA.handleLogin(recorder, req, httprouter.Params{})

	if recorder.Code != http.StatusUnauthorized {
		t.Error("Wrong status code from handleStart")
	}

}

func TestApiAAATokenInfo(t *testing.T) {
	webservices := pfconfigdriver.GetStruct(ctx, "PfConfWebservices").(*pfconfigdriver.PfConfWebservices)
	_, token, _ := apiAAA.authentication.Login(ctx, webservices.User, webservices.Pass.String())
	tokenInfo, _ := apiAAA.authorization.GetTokenInfo(ctx, token)

	req, _ := http.NewRequest("GET", "/api/v1/token_info", nil)
	req.Header.Add("Authorization", "Bearer "+token)

	recorder := httptest.NewRecorder()
	apiAAA.handleTokenInfo(recorder, req, httprouter.Params{})

	if recorder.Code != http.StatusOK {
		t.Error("Wrong status code from HandleAAA")
	}

	prettyInfo := &PrettyTokenInfo{}
	respMap := struct {
		Item *PrettyTokenInfo
	}{Item: prettyInfo}
	b, _ := ioutil.ReadAll(recorder.Body)
	err := json.Unmarshal(b, &respMap)
	sharedutils.CheckError(err)

	for _, r := range respMap.Item.AdminRoles {
		if _, ok := tokenInfo.AdminRoles[r]; !ok {
			t.Errorf("Missing admin role %s in token info response", r)
		}
	}

	if respMap.Item.Username != webservices.User {
		t.Error("Username in token info isn't valid:", respMap.Item.Username)
	}
}

func TestApiAAAHandleAAA(t *testing.T) {
	webservices := pfconfigdriver.GetStruct(ctx, "PfConfWebservices").(*pfconfigdriver.PfConfWebservices)
	// The webservices credentials should have access to everything
	req, _ := http.NewRequest(
		"POST",
		"/login",
		bytes.NewBuffer([]byte(fmt.Sprintf(`{"username":"%s", "password":"%s"}`, webservices.User, webservices.Pass))),
	)

	recorder := httptest.NewRecorder()
	apiAAA.handleLogin(recorder, req, httprouter.Params{})

	if recorder.Code != http.StatusOK {
		t.Error("Wrong status code from handleStart")
	}

	var tokenResp map[string]string
	json.Unmarshal([]byte(recorder.Body.String()), &tokenResp)

	token := tokenResp["token"]

	if token == "" {
		t.Error("Unable to get token to validate AAA")
	}

	req, _ = http.NewRequest("GET", "/something-that-will-hopefuly-never-exist", nil)
	req.Header.Add("Authorization", "Bearer "+token)

	recorder = httptest.NewRecorder()
	apiAAA.HandleAAA(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Error("Wrong status code from HandleAAA")
	}

}

func TestApiAAAContentType(t *testing.T) {

	webservices := pfconfigdriver.GetStruct(ctx, "PfConfWebservices").(*pfconfigdriver.PfConfWebservices)
	req, _ := http.NewRequest(
		"POST",
		"/login",
		bytes.NewBuffer([]byte(fmt.Sprintf(`{"username":"%s", "password":"%s"}`, webservices.User, webservices.Pass))),
	)

	recorder := httptest.NewRecorder()
	apiAAA.ServeHTTP(recorder, req, nil)

	if recorder.Header().Get("Content-Type") != "application/json" {
		t.Error("Wrong Content-Type for the request")
	}

}

func TestRespond(t *testing.T) {
	// arrange
	tester := caddytest.NewTester(t)
	tester.InitServer(` 
  {
    admin localhost:2999
    http_port     9080
    https_port    9443
    grace_period  1ns
  }
  
  localhost:9080 {
	  route * {
		  api-aaa {
			  no_auth /api/v1/pfconnector/tunnel
		  }
	  }
    }
  `, "caddyfile")

	// act and assert
	tester.AssertGetResponse("http://localhost:9080/api/v1/pfconnector/tunnel", 200, "")

}

func TestIsNoAuthPath(t *testing.T) {
	h := &ApiAAAHandler{NoAuthPaths: map[string]bool{
		"/api/v1/pfconnector/tunnel": true,
		"/api/v1/pki/est/*":          true,
	}}
	for p, want := range map[string]bool{
		"/api/v1/pfconnector/tunnel":       true,
		"/api/v1/pfconnector/tunnel/x":     false,
		"/api/v1/pki/est/EST/cacerts":      true,
		"/api/v1/pki/est/":                 true,
		"/api/v1/pki/est":                  false,
		"/api/v1/pki/estimate":             false,
		"/api/v1/pki/est/../profiles":      false,
		"/api/v1/pki/est/x/../../profiles": false,
		"/api/v1/pki/est//cacerts":         false,
		"/api/v1/pki/profiles":             false,
	} {
		// a no_auth entry covers every method
		for _, method := range []string{"GET", "POST"} {
			if got := h.isNoAuthPath(method, p); got != want {
				t.Errorf("isNoAuthPath(%s, %q) = %v, want %v", method, p, got, want)
			}
		}
	}
}

// a path of no_auth_from_dir skips authentication for its methods only, and
// is exact
func TestIsNoAuthPathByMethod(t *testing.T) {
	h := &ApiAAAHandler{
		NoAuthPaths: map[string]bool{"/api/v1/pki/acme/*": true},
		NoAuthMethodPaths: map[string]map[string]bool{
			"/api/v1/reports/health": {"GET": true},
			"/api/v1/reports/hook":   {"POST": true, "PUT": true},
			"/api/v1/reports/all/*":  {"GET": true},
		},
	}
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/v1/reports/health", true},
		{"POST", "/api/v1/reports/health", false},
		{"DELETE", "/api/v1/reports/health", false},
		{"OPTIONS", "/api/v1/reports/health", false},
		{"get", "/api/v1/reports/health", false},
		{"GET", "/api/v1/reports/health/", false},
		{"GET", "/api/v1/reports/health/x", false},
		{"GET", "/api/v1/reports/x/../health", false},
		{"POST", "/api/v1/reports/hook", true},
		{"PUT", "/api/v1/reports/hook", true},
		{"GET", "/api/v1/reports/hook", false},
		// no pattern in a path of no_auth_from_dir
		{"GET", "/api/v1/reports/all/x", false},
		{"GET", "/api/v1/reports/other", false},
		// the no_auth entries are not narrowed
		{"POST", "/api/v1/pki/acme/new-order", true},
	} {
		if got := h.isNoAuthPath(c.method, c.path); got != c.want {
			t.Errorf("isNoAuthPath(%s, %q) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

func writeNoAuthFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadBarePathsFromDir_HappyPath(t *testing.T) {
	dir := t.TempDir()
	writeNoAuthFile(t, dir, "a.conf", "# a path alone: GET\n/api/v1/reports/health\n")
	writeNoAuthFile(t, dir, "b.conf", "  POST /api/v1/reports/hook  \n\n# trailing blank + comment OK\nOPTIONS\t/api/v1/reports/hook\r\n")
	// Non-.conf file: ignored.
	writeNoAuthFile(t, dir, "README", "/api/v1/ignore/me\n")

	got, err := readBarePathsFromDir(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[noAuthEntry]bool{
		{"GET", "/api/v1/reports/health"}:   true,
		{"POST", "/api/v1/reports/hook"}:    true,
		{"OPTIONS", "/api/v1/reports/hook"}: true,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d; got=%v", len(got), len(want), got)
	}
	for _, e := range got {
		if !want[e] {
			t.Errorf("unexpected entry %+v", e)
		}
	}
}

func TestReadBarePathsFromDir_MissingDirIsNotError(t *testing.T) {
	got, err := readBarePathsFromDir(filepath.Join(t.TempDir(), "does-not-exist"))
	if err != nil {
		t.Fatalf("missing dir should NOT be an error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("missing dir should yield zero paths; got %v", got)
	}
}

func TestReadBarePathsFromDir_BadLineRefused(t *testing.T) {
	for _, line := range []string{
		"/api/v1/foo bar",             // not a method
		"GET /api/v1/foo # a comment", // more words
		"post /api/v1/foo",            // a method is upper case
		"HEAD /api/v1/foo",            // not a method of a no_auth path
		"POST api/v1/foo",             // not a path
		"api/v1/foo",                  // not a path
		"GET,POST /api/v1/foo",        // one method a line
	} {
		dir := t.TempDir()
		writeNoAuthFile(t, dir, "bad.conf", "# valid\n/api/v1/ok\n"+line+"\n")
		_, err := readBarePathsFromDir(dir)
		if err == nil {
			t.Errorf("%q: expected an error", line)
			continue
		}
		if !strings.Contains(err.Error(), "bad.conf:3") {
			t.Errorf("%q: the error does not name the file and the line: %v", line, err)
		}
	}
}

// no_auth_from_dir: a relative directory is relative to the Caddyfile, not
// to the working directory of the process; the methods are kept
func TestNoAuthFromDirCaddyfile(t *testing.T) {
	conf := t.TempDir()
	if err := os.Mkdir(filepath.Join(conf, "no-auth.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNoAuthFile(t, filepath.Join(conf, "no-auth.d"), "a.conf", "/api/v1/reports/health\nPOST /api/v1/reports/hook\n")
	other := t.TempDir()
	if err := os.Mkdir(filepath.Join(other, "abs.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeNoAuthFile(t, filepath.Join(other, "abs.d"), "b.conf", "DELETE /api/v1/reports/old\n")

	caddyfilePath := filepath.Join(conf, "api.conf")
	input := "api-aaa {\n\tno_auth /api/v1/pki/acme/*\n\tno_auth_from_dir no-auth.d\n\tno_auth_from_dir " +
		filepath.Join(other, "abs.d") + "\n\tno_auth_from_dir missing.d\n}\n"
	tokens, err := caddyfile.Tokenize([]byte(input), caddyfilePath)
	if err != nil {
		t.Fatal(err)
	}
	h := &ApiAAAHandler{}
	if err := h.UnmarshalCaddyfile(caddyfile.NewDispenser(tokens)); err != nil {
		t.Fatal(err)
	}
	if !h.NoAuthPaths["/api/v1/pki/acme/*"] || len(h.NoAuthPaths) != 1 {
		t.Errorf("no_auth: %v", h.NoAuthPaths)
	}
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/v1/reports/health", true},
		{"POST", "/api/v1/reports/health", false},
		{"POST", "/api/v1/reports/hook", true},
		{"GET", "/api/v1/reports/hook", false},
		{"DELETE", "/api/v1/reports/old", true},
	} {
		if got := h.isNoAuthPath(c.method, c.path); got != c.want {
			t.Errorf("isNoAuthPath(%s, %q) = %v, want %v (%v)", c.method, c.path, got, c.want, h.NoAuthMethodPaths)
		}
	}
}

// a request let through on a no_auth path is marked for the handlers after
// api-aaa, an authenticated one is not
func TestApiAAAMarksNoAuth(t *testing.T) {
	h := *apiAAA
	h.NoAuthPaths = map[string]bool{"/api/v1/pki/acme/*": true}
	called, marked := false, false
	next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		called, marked = true, aaa.IsNoAuth(r)
		return nil
	})

	req, _ := http.NewRequest("GET", "/api/v1/pki/acme/directory", nil)
	if err := h.ServeHTTP(httptest.NewRecorder(), req, next); err != nil || !called {
		t.Fatalf("no_auth path not passed: %v", err)
	}
	if !marked {
		t.Error("no_auth path: the request is not marked")
	}
	if aaa.IsNoAuth(req) {
		t.Error("no_auth path: the request of the client itself is marked")
	}

	// no login, not a no_auth path: refused
	called, marked = false, false
	req, _ = http.NewRequest("GET", "/api/v1/something-that-will-hopefuly-never-exist", nil)
	recorder := httptest.NewRecorder()
	if err := h.ServeHTTP(recorder, req, next); err != nil || called {
		t.Fatalf("a request with no login was passed (%v)", err)
	}

	webservices := pfconfigdriver.GetStruct(ctx, "PfConfWebservices").(*pfconfigdriver.PfConfWebservices)
	login, _ := http.NewRequest("POST", "/login",
		bytes.NewBuffer([]byte(fmt.Sprintf(`{"username":"%s", "password":"%s"}`, webservices.User, webservices.Pass))))
	recorder = httptest.NewRecorder()
	h.handleLogin(recorder, login, httprouter.Params{})
	var tokenResp map[string]string
	json.Unmarshal(recorder.Body.Bytes(), &tokenResp)
	req, _ = http.NewRequest("GET", "/api/v1/something-that-will-hopefuly-never-exist", nil)
	req.Header.Set("Authorization", "Bearer "+tokenResp["token"])
	if err := h.ServeHTTP(httptest.NewRecorder(), req, next); err != nil || !called {
		t.Fatalf("authenticated request not passed: %v", err)
	}
	if marked {
		t.Error("an authenticated request is marked as no_auth")
	}
}
