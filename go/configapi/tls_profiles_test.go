package configapi

import "testing"

// The fixtures in testdata/tls_profiles are the responses of the Perl API
// (see replayScenarios), with tls.conf.defaults of that server, and its SSL
// certificates and OCSP profiles: empty ssl.conf and ocsp.conf, and their
// .defaults.

const radiusdTLSProfilesFixtures = "testdata/tls_profiles"

func newRadiusdTLSProfilesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	// the certificate profiles and the OCSP profiles of the options
	pointStore(t, sslCertificatesStore, radiusdTLSProfilesFixtures, "ssl.conf", "ssl.conf.defaults")
	pointStore(t, ocspProfilesStore, radiusdTLSProfilesFixtures, "ocsp.conf", "ocsp.conf.defaults")
	return newFixtureEnv(t, NewRadiusdTLSProfiles(nil), radiusdTLSProfilesFixtures, "tls.conf.defaults", content)
}

// radiusdTLSProfilesDivergences are the scenarios where Go does not do what Perl does,
// and why
var radiusdTLSProfilesDivergences = map[string]string{}

func TestRadiusdTLSProfilesScenarios(t *testing.T) {
	replayScenarios(t, radiusdTLSProfilesFixtures, radiusdTLSProfilesDivergences, newRadiusdTLSProfilesEnv)
}
