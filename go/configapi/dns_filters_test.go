package configapi

import "testing"

// The fixtures in testdata/dns_filters are the responses of the Perl API
// (see replayScenarios), with dns_filters.conf.defaults of that server.

const filterEnginesDNSFiltersFixtures = "testdata/dns_filters"

func newFilterEnginesDNSFiltersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fakeNodeCategories(t, filterEnginesDNSFiltersFixtures)
	return newFixtureEnv(t, NewFilterEnginesDNSFilters(nil), filterEnginesDNSFiltersFixtures, "dns_filters.conf.defaults", content)
}

func init() {
	hashOrderFixtures[filterEnginesDNSFiltersFixtures] = sortFilterEngineHashOrder
}

// filterEnginesDNSFiltersDivergences are the scenarios where Go does not do what Perl does,
// and why
var filterEnginesDNSFiltersDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent (#9940); Go writes the validated values",
}

func TestFilterEnginesDNSFiltersScenarios(t *testing.T) {
	replayScenarios(t, filterEnginesDNSFiltersFixtures, filterEnginesDNSFiltersDivergences, newFilterEnginesDNSFiltersEnv)
}
