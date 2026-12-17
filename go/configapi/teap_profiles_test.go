package configapi

import "testing"

// The fixtures in testdata/teap_profiles are the responses of the Perl API
// (see replayScenarios), with teap.conf.defaults of that server, its TLS
// profiles (an empty tls.conf and its tls.conf.defaults), and its EAP profiles
// during the capture: eap_profiles.conf, where two profiles use the TEAP
// profile configapi_used, and its eap_profiles.conf.defaults.

const radiusdTeapProfilesFixtures = "testdata/teap_profiles"

func newRadiusdTeapProfilesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	// the TLS profiles of the options, the EAP profiles of canDelete
	pointStore(t, tlsProfilesStore, radiusdTeapProfilesFixtures, "tls.conf", "tls.conf.defaults")
	pointStore(t, eapProfilesStore, radiusdTeapProfilesFixtures, "eap_profiles.conf", "eap_profiles.conf.defaults")
	return newFixtureEnv(t, NewRadiusdTeapProfiles(nil), radiusdTeapProfilesFixtures, "teap.conf.defaults", content)
}

// radiusdTeapProfilesDivergences are the scenarios where Go does not do what Perl does,
// and why
var radiusdTeapProfilesDivergences = map[string]string{}

func TestRadiusdTeapProfilesScenarios(t *testing.T) {
	replayScenarios(t, radiusdTeapProfilesFixtures, radiusdTeapProfilesDivergences, newRadiusdTeapProfilesEnv)
}
