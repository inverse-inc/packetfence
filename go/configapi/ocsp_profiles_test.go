package configapi

import "testing"

// The fixtures in testdata/ocsp_profiles are the responses of the Perl API
// (see replayScenarios), with ocsp.conf.defaults of that server.

const radiusdOCSPProfilesFixtures = "testdata/ocsp_profiles"

func newRadiusdOCSPProfilesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, NewRadiusdOCSPProfiles(nil), radiusdOCSPProfilesFixtures, "ocsp.conf.defaults", content)
}

// radiusdOCSPProfilesDivergences are the scenarios where Go does not do what Perl does,
// and why
var radiusdOCSPProfilesDivergences = map[string]string{}

func TestRadiusdOCSPProfilesScenarios(t *testing.T) {
	replayScenarios(t, radiusdOCSPProfilesFixtures, radiusdOCSPProfilesDivergences, newRadiusdOCSPProfilesEnv)
}
