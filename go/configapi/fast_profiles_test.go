package configapi

import "testing"

// The fixtures in testdata/fast_profiles are the responses of the Perl API
// (see replayScenarios), with fast.conf.defaults of that server, and its TLS
// profiles: an empty tls.conf and its tls.conf.defaults.

const radiusdFastProfilesFixtures = "testdata/fast_profiles"

func newRadiusdFastProfilesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	// the TLS profiles of the options
	pointStore(t, tlsProfilesStore, radiusdFastProfilesFixtures, "tls.conf", "tls.conf.defaults")
	return newFixtureEnv(t, NewRadiusdFastProfiles(nil), radiusdFastProfilesFixtures, "fast.conf.defaults", content)
}

// radiusdFastProfilesDivergences are the scenarios where Go does not do what Perl does,
// and why
var radiusdFastProfilesDivergences = map[string]string{}

func TestRadiusdFastProfilesScenarios(t *testing.T) {
	replayScenarios(t, radiusdFastProfilesFixtures, radiusdFastProfilesDivergences, newRadiusdFastProfilesEnv)
}
