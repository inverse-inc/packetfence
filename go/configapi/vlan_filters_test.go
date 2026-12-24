package configapi

import "testing"

// The fixtures in testdata/vlan_filters are the responses of the Perl API
// (see replayScenarios), with vlan_filters.conf.defaults of that server.

const filterEnginesVlanFiltersFixtures = "testdata/vlan_filters"

func newFilterEnginesVlanFiltersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fakeNodeCategories(t, filterEnginesVlanFiltersFixtures)
	fakeRadiusAttributes(t, filterEnginesVlanFiltersFixtures)
	pointStore(t, rolesStore, filterEnginesVlanFiltersFixtures, "roles.conf", "roles.conf.defaults")
	return newFixtureEnv(t, NewFilterEnginesVlanFilters(nil), filterEnginesVlanFiltersFixtures, "vlan_filters.conf.defaults", content)
}

func init() {
	hashOrderFixtures[filterEnginesVlanFiltersFixtures] = sortFilterEngineHashOrder
}

// filterEnginesVlanFiltersDivergences are the scenarios where Go does not do what Perl does,
// and why
var filterEnginesVlanFiltersDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent (#9940); Go writes the validated values",
}

func TestFilterEnginesVlanFiltersScenarios(t *testing.T) {
	replayScenarios(t, filterEnginesVlanFiltersFixtures, filterEnginesVlanFiltersDivergences, newFilterEnginesVlanFiltersEnv)
}
