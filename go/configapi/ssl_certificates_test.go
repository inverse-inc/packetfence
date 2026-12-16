package configapi

import (
	"strings"
	"testing"
)

// The fixtures in testdata/ssl_certificates are the responses of the Perl
// API (see replayScenarios), with ssl.conf.defaults of that server.

const sslFixtures = "testdata/ssl_certificates"

func newSSLCertificatesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, NewSSLCertificates(nil), sslFixtures, "ssl.conf.defaults", content)
}

// sslDivergences are the scenarios where Go does not do what Perl does: none
var sslDivergences = map[string]string{}

func TestSSLCertificatesScenarios(t *testing.T) {
	replayScenarios(t, sslFixtures, sslDivergences, newSSLCertificatesEnv)
}

// The private key and its password are masked in the audit log, Perl only
// masks password
func TestSSLCertificatesAuditMasksKeys(t *testing.T) {
	env := newSSLCertificatesEnv(t, "")
	body := `{"id":"a","cert":"/c.crt","key":"-----BEGIN PRIVATE KEY-----\nsecret\n-----END PRIVATE KEY-----","intermediate":"/i","private_key_password":"pw"}`
	if code, got, _ := env.do("POST", "/api/v1/config/ssl_certificates", body); code != 201 {
		t.Fatalf("create: %d %v", code, got)
	}

	if code, got, _ := env.do("PATCH", "/api/v1/config/ssl_certificate/a", `{"private_key_password":"pw2"}`); code != 200 {
		t.Fatalf("update: %d %v", code, got)
	}

	if len(env.audits) != 2 {
		t.Fatalf("%d audit rows, want 2", len(env.audits))
	}

	for _, l := range env.audits {
		if strings.Contains(l.Request, "secret") || strings.Contains(l.Request, "pw") {
			t.Errorf("%s: request not masked: %s", l.Action, l.Request)
		}
	}

	if r := env.audits[0].Request; !strings.Contains(r, "/c.crt") || !strings.Contains(r, `"key":"************************"`) {
		t.Errorf("create: only the secrets are masked: %s", r)
	}
}

// A multi-line value is written as a here-doc and read back joined
func TestSSLCertificatesMultiLineValues(t *testing.T) {
	env := newSSLCertificatesEnv(t, "")
	body := `{"id":"a","cert":"l1\nl2\nl3","key":"/k","intermediate":"i1\ni2"}`
	if code, got, _ := env.do("POST", "/api/v1/config/ssl_certificates", body); code != 201 {
		t.Fatalf("create: %d %v", code, got)
	}

	if file := env.file(); !strings.Contains(file, "cert= <<EOT\nl1\nl2\nl3\nEOT\n") {
		t.Errorf("cert is not a here-doc:\n%s", file)
	}

	_, got, _ := env.do("GET", "/api/v1/config/ssl_certificate/a", "")
	item, _ := got["item"].(map[string]any)
	if item["cert"] != "l1\nl2\nl3" || item["intermediate"] != "i1\ni2" {
		t.Errorf("got %v", item)
	}
}
