package configapi

import "testing"

// The fixtures in testdata/self_services are the responses of the Perl API
// (see replayScenarios), with self_service.conf.defaults of that server.

const selfServicesFixtures = "testdata/self_services"

func newSelfServicesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fingerbankFixture(t)
	pointStore(t, rolesStore, selfServicesFixtures, "roles.conf", "roles.conf.defaults")
	pointStore(t, profilesStore, selfServicesFixtures, "profiles.conf", "profiles.conf.defaults")
	return newFixtureEnv(t, NewSelfServices(nil), selfServicesFixtures, "self_service.conf.defaults", content)
}

// selfServicesDivergences are the scenarios where Go does not do what Perl does,
// and why
var selfServicesDivergences = map[string]string{
	"bulk_import":         "Perl answers and writes the items as sent (#9940): the lists flattened in place, HASH(0x...) for the Duration field; Go writes the validated values",
	"create_trim_devices": "Perl writes HASH(0x...) for the Duration field missing from the request (its static default); Go leaves it unset, read as its default",
	"put_required_only":   "Perl writes HASH(0x...) for the Duration field missing from the request (its static default); Go leaves it unset, read as its default",
}

func TestSelfServicesScenarios(t *testing.T) {
	replayScenarios(t, selfServicesFixtures, selfServicesDivergences, newSelfServicesEnv)
}
