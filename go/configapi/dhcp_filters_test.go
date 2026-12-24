package configapi

import "testing"

// The fixtures in testdata/dhcp_filters are the responses of the Perl API
// (see replayScenarios).

const filterEnginesDHCPFiltersFixtures = "testdata/dhcp_filters"

func newFilterEnginesDHCPFiltersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fakeNodeCategories(t, filterEnginesDHCPFiltersFixtures)
	return newFixtureEnv(t, NewFilterEnginesDHCPFilters(nil), filterEnginesDHCPFiltersFixtures, "", content)
}

func init() {
	hashOrderFixtures[filterEnginesDHCPFiltersFixtures] = sortFilterEngineHashOrder
}

// filterEnginesDHCPFiltersDivergences are the scenarios where Go does not do what Perl does,
// and why
var filterEnginesDHCPFiltersDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent (#9940): HASH(0x...) for the actions and the answers, the condition and the lists not flattened; Go writes the validated values",
}

func TestFilterEnginesDHCPFiltersScenarios(t *testing.T) {
	replayScenarios(t, filterEnginesDHCPFiltersFixtures, filterEnginesDHCPFiltersDivergences, newFilterEnginesDHCPFiltersEnv)
}
