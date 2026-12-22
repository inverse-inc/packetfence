package configapi

import "testing"

// The fixtures in testdata/realms are the responses of the Perl API
// (see replayScenarios), with realm.conf.defaults of that server.

const realmsFixtures = "testdata/realms"

func newRealmsEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	pointStore(t, authenticationStore, realmsFixtures, "authentication.conf", "")
	pointStore(t, domainsStore, realmsFixtures, "domain.conf", "")
	pointStore(t, eapProfilesStore, realmsFixtures, "eap.conf", "eap.conf.defaults")
	return newFixtureEnv(t, NewRealms(nil), realmsFixtures, "realm.conf.defaults", content)
}

// realmsDivergences are the scenarios where Go does not do what Perl does,
// and why
var realmsDivergences = map[string]string{
	"bulk_import": "Perl answers and writes the items as sent (#9940): the lists flattened in place, the empty selects as empty values; Go answers them as sent and writes the validated values",
}

func TestRealmsScenarios(t *testing.T) {
	hashOrderFixtures[realmsFixtures] = sortAllowed
	replayScenarios(t, realmsFixtures, realmsDivergences, newRealmsEnv)
}
