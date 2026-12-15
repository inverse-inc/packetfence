package apiaaa

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddytest"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/go-utils/sharedutils"
	"github.com/inverse-inc/packetfence/go/api-frontend/aaa"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/inverse-inc/packetfence/go/uiplugins"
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

// the URL of a request, parsed as the server parses the one of a client
func requestURL(t *testing.T, target string) *url.URL {
	t.Helper()
	u, err := url.ParseRequestURI(target)
	if err != nil {
		t.Fatal(err)
	}
	return u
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
			if got := h.isNoAuthPath(method, requestURL(t, p)); got != want {
				t.Errorf("isNoAuthPath(%s, %q) = %v, want %v", method, p, got, want)
			}
		}
	}
}

// withPluginsConfDir is an empty uiplugins.PluginsConfDir until the end of
// the test
func withPluginsConfDir(t testing.TB) string {
	t.Helper()
	saved := uiplugins.PluginsConfDir
	uiplugins.PluginsConfDir = t.TempDir()
	t.Cleanup(func() { uiplugins.PluginsConfDir = saved })
	return uiplugins.PluginsConfDir
}

// writePluginNoAuth installs the file of the public paths of a plugin, as a
// package does: moved in place in its folder
func writePluginNoAuth(t testing.TB, name, content string) string {
	t.Helper()
	dir := filepath.Join(uiplugins.PluginsConfDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, ".api-no-auth.conf.tmp")
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, PluginNoAuthFileName)
	if err := os.Rename(tmp, file); err != nil {
		t.Fatal(err)
	}
	return file
}

// a public path of a plugin skips authentication for its methods only, and
// is exact
func TestIsNoAuthPathByMethod(t *testing.T) {
	withPluginsConfDir(t)
	writePluginNoAuth(t, "reports", "/api/v1/plugin/reports/health\nPOST /api/v1/plugin/reports/hook\nPUT /api/v1/plugin/reports/hook\n")
	h := &ApiAAAHandler{
		NoAuthPaths: map[string]bool{"/api/v1/pki/acme/*": true},
	}
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/v1/plugin/reports/health", true},
		{"POST", "/api/v1/plugin/reports/health", false},
		{"DELETE", "/api/v1/plugin/reports/health", false},
		{"OPTIONS", "/api/v1/plugin/reports/health", false},
		{"get", "/api/v1/plugin/reports/health", false},
		{"GET", "/api/v1/plugin/reports/health/", false},
		{"GET", "/api/v1/plugin/reports/health/x", false},
		{"GET", "/api/v1/plugin/reports/x/../health", false},
		{"POST", "/api/v1/plugin/reports/hook", true},
		{"PUT", "/api/v1/plugin/reports/hook", true},
		{"GET", "/api/v1/plugin/reports/hook", false},
		// compared as the client wrote it: an encoded path is another one
		{"GET", "/api/v1/plugin/reports%2Fhealth", false},
		{"GET", "/api/v1/plugin/reports/%68ealth", false},
		{"POST", "/api/v1/plugin/reports/hook%2F", false},
		{"GET", "/api/v1/plugin/reports/health?x=1", true},
		{"GET", "/api/v1/plugin/reports/other", false},
		// the no_auth entries are not narrowed
		{"POST", "/api/v1/pki/acme/new-order", true},
	} {
		if got := h.isNoAuthPath(c.method, requestURL(t, c.path)); got != c.want {
			t.Errorf("isNoAuthPath(%s, %q) = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

func TestReadBarePathsFile_HappyPath(t *testing.T) {
	withPluginsConfDir(t)
	file := writePluginNoAuth(t, "reports", "# a path alone: GET\n/api/v1/plugin/reports/health\n  POST /api/v1/plugin/reports/hook  \n\n# trailing blank + comment OK\nOPTIONS\t/api/v1/plugin/reports/hook\r\n")

	got, err := readBarePathsFile(file)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := map[noAuthEntry]bool{
		{"GET", "/api/v1/plugin/reports/health"}:   true,
		{"POST", "/api/v1/plugin/reports/hook"}:    true,
		{"OPTIONS", "/api/v1/plugin/reports/hook"}: true,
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

func TestReadBarePathsFile_MissingFileIsNotError(t *testing.T) {
	got, err := readBarePathsFile(filepath.Join(t.TempDir(), "does-not-exist", PluginNoAuthFileName))
	if err != nil {
		t.Fatalf("missing file should NOT be an error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("missing file should yield zero paths; got %v", got)
	}
}

func TestReadBarePathsFile_BadLineRefused(t *testing.T) {
	withPluginsConfDir(t)
	for _, line := range []string{
		"/api/v1/plugin/x/foo bar",             // not a method
		"GET /api/v1/plugin/x/foo # a comment", // more words
		"post /api/v1/plugin/x/foo",            // a method is upper case
		"HEAD /api/v1/plugin/x/foo",            // not a method of a no_auth path
		"POST api/v1/plugin/x/foo",             // not a path
		"api/v1/plugin/x/foo",                  // not a path
		"GET,POST /api/v1/plugin/x/foo",        // one method a line
		// only a path of a plugin, never one of core
		"POST /api/v1/users",
		"/api/v1/config/base/general",
		"/api/v1/plugins/x/bundle.js",
		"/api/v1/plugin/x",
		"/api/v1/plugin/x/",
		"/api/v1/plugin//health",
		"/api/v1/plugin/x/../../users",
		"/api/v1/plugin/x/./health",
		"/api/v1/plugin/x//health",
		"/api/v1/plugin/x/health/",
		// exact: no pattern, no query, nothing encoded
		"/api/v1/plugin/x/*",
		"/api/v1/plugin/x/health?probe",
		"/api/v1/plugin/x/health#top",
		"/api/v1/plugin/x/items%2Fpublic",
		"/api/v1/plugin/x/a\\b",
	} {
		file := writePluginNoAuth(t, "x", "# valid\n/api/v1/plugin/x/ok\n"+line+"\n")
		_, err := readBarePathsFile(file)
		if err == nil {
			t.Errorf("%q: expected an error", line)
			continue
		}
		if !strings.Contains(err.Error(), PluginNoAuthFileName+":3") {
			t.Errorf("%q: the error does not name the file and the line: %v", line, err)
		}
		// and the file opens no path at all, not even its valid ones
		h := &ApiAAAHandler{}
		if h.isNoAuthPath("GET", requestURL(t, "/api/v1/plugin/x/ok")) {
			t.Errorf("%q: a path of a refused file is public", line)
		}
	}
	// a file whose last line is not ended: being written
	file := writePluginNoAuth(t, "x", "/api/v1/plugin/x/ok\n/api/v1/plugin/x/he")
	if _, err := readBarePathsFile(file); err == nil {
		t.Error("a file whose last line is not ended is accepted")
	}
}

// the public paths of the plugins are not a matter of the Caddyfile: the
// directive that read them from a directory when api-frontend started is gone
func TestNoAuthFromDirRefused(t *testing.T) {
	for input, valid := range map[string]bool{
		"api-aaa {\n\tno_auth /api/v1/pki/acme/*\n}\n":                               true,
		"api-aaa {\n\tno_auth /api/v1/pki/acme/*\n\tno_auth_from_dir no-auth.d\n}\n": false,
	} {
		tokens, err := caddyfile.Tokenize([]byte(input), filepath.Join(t.TempDir(), "api.conf"))
		if err != nil {
			t.Fatal(err)
		}
		h := &ApiAAAHandler{}
		err = h.UnmarshalCaddyfile(caddyfile.NewDispenser(tokens))
		if (err == nil) != valid {
			t.Errorf("%q: %v", input, err)
		}
		// the error says what replaces the directive
		if err != nil && (!strings.Contains(err.Error(), "no_auth_from_dir is removed") || !strings.Contains(err.Error(), "api.conf.example") || !strings.Contains(err.Error(), PluginNoAuthFileName)) {
			t.Errorf("%q: the error does not say how to fix it: %v", input, err)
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

	// a public path of a plugin, for its method, as it is written
	withPluginsConfDir(t)
	writePluginNoAuth(t, "x", "/api/v1/plugin/x/items/public\n")
	called, marked = false, false
	req, _ = http.NewRequest("GET", "/api/v1/plugin/x/items/public", nil)
	if err := h.ServeHTTP(httptest.NewRecorder(), req, next); err != nil || !called || !marked {
		t.Fatalf("public path of a plugin not passed and marked: called %v, marked %v (%v)", called, marked, err)
	}
	// the same path once decoded, not as it is written: a login is asked
	for _, target := range []string{"/api/v1/plugin/x/items%2Fpublic", "/api/v1/plugin/x/items/%70ublic"} {
		called, marked = false, false
		req, _ = http.NewRequest("GET", target, nil)
		recorder := httptest.NewRecorder()
		if err := h.ServeHTTP(recorder, req, next); err != nil || called || recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s: passed without a login (called %v, status %d, %v)", target, called, recorder.Code, err)
		}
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

// The public paths of a plugin are the api-no-auth.conf of its folder, as it
// is when the request comes: the file is added, changed, broken and removed
// while the same handler (the same process) answers, nothing is restarted and
// the Caddyfile is not read again.
func TestPluginNoAuthWithoutRestart(t *testing.T) {
	withPluginsConfDir(t)

	h := *apiAAA
	h.NoAuthPaths = map[string]bool{}
	status := func(method, target string) int {
		t.Helper()
		passed := false
		next := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
			passed = aaa.IsNoAuth(r)
			return nil
		})
		req, _ := http.NewRequest(method, target, nil)
		recorder := httptest.NewRecorder()
		if err := h.ServeHTTP(recorder, req, next); err != nil {
			t.Fatal(err)
		}
		if passed {
			return http.StatusOK
		}
		return recorder.Code
	}
	expect := func(step, method, target string, want int) {
		t.Helper()
		if got := status(method, target); got != want {
			t.Errorf("%s: %s %s: got %d, expected %d", step, method, target, got, want)
		} else {
			t.Logf("%s: %s %s: %d", step, method, target, got)
		}
	}
	write := func(name, content string) { t.Helper(); writePluginNoAuth(t, name, content) }
	const health, hook, other = "/api/v1/plugin/acme/health", "/api/v1/plugin/acme/hook", "/api/v1/plugin/other/health"

	expect("no folder", "GET", health, http.StatusUnauthorized)

	write("acme", "# the public paths of acme\n"+health+"\n")
	expect("file added", "GET", health, http.StatusOK)
	expect("file added", "POST", health, http.StatusUnauthorized)
	expect("file added", "GET", hook, http.StatusUnauthorized)
	expect("file added", "GET", "/api/v1/plugin/acme/%68ealth", http.StatusUnauthorized)
	expect("file added", "GET", other, http.StatusUnauthorized)

	write("acme", health+"\nPOST "+hook+"\n")
	expect("file changed", "GET", health, http.StatusOK)
	expect("file changed", "POST", hook, http.StatusOK)
	expect("file changed", "GET", hook, http.StatusUnauthorized)

	// a path of another plugin, or of core: the whole file is ignored, the
	// handler still answers and the other plugins keep their paths
	write("other", other+"\n")
	write("acme", health+"\n"+other+"\n")
	expect("path of another plugin", "GET", health, http.StatusUnauthorized)
	expect("path of another plugin", "GET", other, http.StatusOK)
	write("acme", health+"\n/api/v1/config/roles\n")
	expect("path of core", "GET", health, http.StatusUnauthorized)
	expect("path of core", "GET", "/api/v1/config/roles", http.StatusUnauthorized)
	write("acme", health+"\nthis is not a line\n")
	expect("bad line", "GET", health, http.StatusUnauthorized)
	expect("bad line", "GET", other, http.StatusOK)

	// a file cut in the middle of its last path, as a copy in progress
	write("acme", health+"\n/api/v1/plugin/acme/hoo")
	expect("file cut", "GET", "/api/v1/plugin/acme/hoo", http.StatusUnauthorized)
	expect("file cut", "GET", health, http.StatusUnauthorized)

	write("acme", health+"\n")
	expect("file repaired", "GET", health, http.StatusOK)

	// replaced by a file of the same size and the same modification time (a
	// package, cp -p): the path that was removed is not public anymore
	file := filepath.Join(uiplugins.PluginsConfDir, "acme", PluginNoAuthFileName)
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	const healtz = "/api/v1/plugin/acme/healtz"
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, []byte(healtz+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, file); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(file); after == nil || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("the replacement has another size or time")
	}
	expect("same size and time", "GET", health, http.StatusUnauthorized)
	expect("same size and time", "GET", healtz, http.StatusOK)

	// not a regular file: never opened (a FIFO would block), no path
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(file, 0o644); err != nil {
		t.Fatal(err)
	}
	expect("a FIFO", "GET", healtz, http.StatusUnauthorized)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	write("acme", health+"\n")
	expect("file back", "GET", health, http.StatusOK)

	if err := os.RemoveAll(filepath.Join(uiplugins.PluginsConfDir, "acme")); err != nil {
		t.Fatal(err)
	}
	expect("folder removed", "GET", health, http.StatusUnauthorized)
	expect("folder removed", "POST", hook, http.StatusUnauthorized)
	expect("folder removed", "GET", other, http.StatusOK)

	// not a name of a plugin: no file is looked for
	expect("not a plugin name", "GET", "/api/v1/plugin/../acme/health", http.StatusUnauthorized)
	expect("not a plugin name", "GET", "/api/v1/plugin/%2e%2e/health", http.StatusUnauthorized)
}

// the cost of a request, with nothing restarted: a path of core (no file is
// looked at), a path of a plugin without a file, with one
func BenchmarkIsNoAuthPath(b *testing.B) {
	withPluginsConfDir(b)
	writePluginNoAuth(b, "acme", "/api/v1/plugin/acme/health\nPOST /api/v1/plugin/acme/hook\n")
	h := &ApiAAAHandler{NoAuthPaths: map[string]bool{"/api/v1/login": true, "/api/v1/pki/acme/*": true}}
	for _, c := range []struct{ name, path string }{
		{"core path", "/api/v1/config/roles"},
		{"plugin without a file", "/api/v1/plugin/other/items"},
		{"plugin with a file, public path", "/api/v1/plugin/acme/health"},
		{"plugin with a file, other path", "/api/v1/plugin/acme/items"},
	} {
		u, _ := url.Parse(c.path)
		b.Run(c.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				h.isNoAuthPath("GET", u)
			}
		})
	}
}
