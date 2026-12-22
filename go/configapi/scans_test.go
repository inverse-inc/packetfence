package configapi

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// The fixtures in testdata/scans are the responses of the Perl API
// (see replayScenarios).

const scansFixtures = "testdata/scans"

func newScansEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	pointStore(t, rolesStore, scansFixtures, "roles.conf", "roles.conf.defaults")
	pointStore(t, profilesStore, scansFixtures, "profiles.conf", "profiles.conf.defaults")
	fingerbankFixture(t)
	return newFixtureEnv(t, NewScans(nil), scansFixtures, "", content)
}

// scansDivergences are the scenarios where Go does not do what Perl does,
// and why
var scansDivergences = map[string]string{
	"bulk_import":       "Perl answers the items as it writes them (#9940): the lists flattened in place; Go answers the validated values",
	"bulk_update":       "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
	"put_required_only": "Perl writes HASH(0x...) for the Duration field missing from the request; Go leaves it out, as the other missing fields (the stored value is kept)",
	"rapid7_put":        "Perl writes HASH(0x...) for the Duration field missing from the request; Go leaves it out, as the other missing fields (the stored value is kept)",
}

func TestScansScenarios(t *testing.T) {
	replayScenarios(t, scansFixtures, scansDivergences, newScansEnv)
}

// TestScansRapid7API checks the options of the Rapid7 fields read from the
// Rapid7 API of the scan engine: a list read gives the options (the id as
// the API gives it) and the field is validated, a list that cannot be read
// disables its field (its stored value kept)
func TestScansRapid7API(t *testing.T) {
	var auth []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, _ := r.BasicAuth()
		auth = append(auth, user+":"+pass)
		switch r.URL.RequestURI() {
		case "/api/3/scan_engines":
			fmt.Fprint(w, `{"resources":[{"id":3,"name":"Local"},{"id":4,"name":"Remote"}]}`)
		case "/api/3/scan_templates":
			fmt.Fprint(w, `{"resources":[{"id":"full-audit","name":"Full audit"}]}`)
		default:
			http.Error(w, "nope", http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	saved := rapid7Client
	rapid7Client = func(verifyHostname bool) *http.Client {
		if verifyHostname {
			t.Error("verify_hostname is disabled")
		}

		return server.Client()
	}
	t.Cleanup(func() { rapid7Client = saved })

	u, _ := url.Parse(server.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	env := newScansEnv(t, "[r7]\ntype=rapid7\nusername=u\npassword=p\nhost="+host+"\nport="+port+"\nverify_hostname=disabled\nengine_id=3\ntemplate_id=full-audit\nsite_id=2\n")

	code, body, _ := env.do("GET", "/api/v1/config/scan/r7", "")
	if code != 200 || len(auth) != 0 {
		t.Fatalf("GET: %d %v, the Rapid7 API was called %d times", code, body, len(auth))
	}

	code, body, _ = env.do("OPTIONS", "/api/v1/config/scan/r7", "")
	meta := body["meta"].(map[string]any)
	if code != 200 || asJSON(meta["engine_id"].(map[string]any)["allowed"]) != `[{"text":"Local","value":3},{"text":"Remote","value":4}]` {
		t.Errorf("engine_id: %d %s", code, asJSON(meta["engine_id"]))
	}

	if asJSON(meta["template_id"].(map[string]any)["allowed"]) != `[{"text":"Full audit","value":"full-audit"}]` {
		t.Errorf("template_id: %s", asJSON(meta["template_id"]))
	}

	if asJSON(meta["site_id"].(map[string]any)["allowed"]) != `[{"text":"","value":null}]` {
		t.Errorf("site_id: %s", asJSON(meta["site_id"]))
	}

	if len(auth) != 3 || auth[0] != "u:p" {
		t.Errorf("the Rapid7 API calls: %v", auth)
	}

	code, body, _ = env.do("PATCH", "/api/v1/config/scan/r7", `{"engine_id":"99"}`)
	if code != 422 || asJSON(body["errors"]) != `[{"field":"engine_id","message":"'99' is not a valid value"}]` {
		t.Errorf("PATCH engine_id 99: %d %v", code, body)
	}

	code, body, _ = env.do("PATCH", "/api/v1/config/scan/r7", `{"engine_id":"4","site_id":"7"}`)
	if code != 200 {
		t.Fatalf("PATCH: %d %v", code, body)
	}

	_, body, _ = env.do("GET", "/api/v1/config/scan/r7", "")
	item := body["item"].(map[string]any)
	if item["engine_id"] != "4" || item["site_id"] != "2" {
		t.Errorf("after the PATCH: engine_id %v (want 4), site_id %v (want the stored 2: disabled)", item["engine_id"], item["site_id"])
	}
}
