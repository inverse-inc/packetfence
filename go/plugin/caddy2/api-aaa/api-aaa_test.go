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
	"testing"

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
		if got := h.isNoAuthPath(p); got != want {
			t.Errorf("isNoAuthPath(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestReadBarePathsFromDir_HappyPath(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("pfconnector.conf", "# install.sh for the pfconnector plugin\n/api/v1/plugin/pfconnector/install.sh\n")
	write("example.conf", "/api/v1/plugin/example/health\n\n# trailing blank + comment OK\n")
	// Non-.conf file: ignored.
	write("README", "/api/v1/ignore/me\n")

	got, err := readBarePathsFromDir(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[string]bool{
		"/api/v1/plugin/pfconnector/install.sh": true,
		"/api/v1/plugin/example/health":         true,
	}
	if len(got) != len(want) {
		t.Fatalf("got %d paths, want %d; got=%v", len(got), len(want), got)
	}
	for _, p := range got {
		if !want[p] {
			t.Errorf("unexpected path %q", p)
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

func TestReadBarePathsFromDir_WhitespaceLineRefused(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bad.conf"),
		[]byte("# valid\n/api/v1/foo bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := readBarePathsFromDir(dir)
	if err == nil {
		t.Fatal("expected error on line with internal whitespace")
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
