package configapi

import "testing"

// The fixtures in testdata/billing_tiers are the responses of the Perl API
// (see replayScenarios).

const billingTiersFixtures = "testdata/billing_tiers"

func newBillingTiersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	pointStore(t, rolesStore, billingTiersFixtures, "roles.conf", "roles.conf.defaults")
	pointStore(t, profilesStore, billingTiersFixtures, "profiles.conf", "profiles.conf.defaults")
	return newFixtureEnv(t, NewBillingTiers(nil), billingTiersFixtures, "", content)
}

// billingTiersDivergences are the scenarios where Go does not do what Perl does,
// and why
var billingTiersDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent (#9940): HASH(0x...) for the Duration field and the price not formatted; Go writes the validated values",
}

func TestBillingTiersScenarios(t *testing.T) {
	replayScenarios(t, billingTiersFixtures, billingTiersDivergences, newBillingTiersEnv)
}
