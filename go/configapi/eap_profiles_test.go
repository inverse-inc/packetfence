package configapi

import "testing"

// The fixtures in testdata/eap_profiles are the responses of the Perl API
// (see replayScenarios), with eap_profiles.conf.defaults of that server and
// the profiles of the options: its TLS, FAST and TEAP profiles (empty
// tls.conf, fast.conf, teap.conf and their .defaults).

const radiusdEAPProfilesFixtures = "testdata/eap_profiles"

func newRadiusdEAPProfilesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	pointStore(t, tlsProfilesStore, radiusdEAPProfilesFixtures, "tls.conf", "tls.conf.defaults")
	pointStore(t, fastProfilesStore, radiusdEAPProfilesFixtures, "fast.conf", "fast.conf.defaults")
	pointStore(t, teapProfilesStore, radiusdEAPProfilesFixtures, "teap.conf", "teap.conf.defaults")
	return newFixtureEnv(t, NewRadiusdEAPProfiles(nil), radiusdEAPProfilesFixtures, "eap_profiles.conf.defaults", content)
}

// radiusdEAPProfilesDivergences are the scenarios where Go does not do what Perl does,
// and why
var radiusdEAPProfilesDivergences = map[string]string{
	"bulk_import":            "Perl answers the items as flattened in place by the store (eap_authentication_types \"PEAP,TLS\", #9940): Go answers them as sent",
	"patch_eap_types_object": "Perl gives the address of the reference, 'HASH(0x...)' is not a valid value: Go gives the JSON of the value",
	"read_inherited":         "Perl matches a search on a list field against the address of its array, which never matches: Go matches the values joined by newlines",
}

func TestRadiusdEAPProfilesScenarios(t *testing.T) {
	replayScenarios(t, radiusdEAPProfilesFixtures, radiusdEAPProfilesDivergences, newRadiusdEAPProfilesEnv)
}
