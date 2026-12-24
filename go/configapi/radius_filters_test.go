package configapi

import "testing"

// The fixtures in testdata/radius_filters are the responses of the Perl API
// (see replayScenarios), with radius_filters.conf.defaults of that server.

const filterEnginesRADIUSFiltersFixtures = "testdata/radius_filters"

func newFilterEnginesRADIUSFiltersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fakeNodeCategories(t, filterEnginesRADIUSFiltersFixtures)
	fakeRadiusAttributes(t, filterEnginesRADIUSFiltersFixtures)
	return newFixtureEnv(t, NewFilterEnginesRADIUSFilters(nil), filterEnginesRADIUSFiltersFixtures, "radius_filters.conf.defaults", content)
}

func init() {
	hashOrderFixtures[filterEnginesRADIUSFiltersFixtures] = sortFilterEngineHashOrder
}

// filterEnginesRADIUSFiltersDivergences are the scenarios where Go does not do what Perl does,
// and why
var filterEnginesRADIUSFiltersDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent (#9940); Go writes the validated values",
}

func TestFilterEnginesRADIUSFiltersScenarios(t *testing.T) {
	replayScenarios(t, filterEnginesRADIUSFiltersFixtures, filterEnginesRADIUSFiltersDivergences, newFilterEnginesRADIUSFiltersEnv)
}
