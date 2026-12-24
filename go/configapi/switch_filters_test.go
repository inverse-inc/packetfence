package configapi

import "testing"

// The fixtures in testdata/switch_filters are the responses of the Perl API
// (see replayScenarios).

const filterEnginesSwitchFiltersFixtures = "testdata/switch_filters"

func newFilterEnginesSwitchFiltersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fakeNodeCategories(t, filterEnginesSwitchFiltersFixtures)
	fakeRadiusAttributes(t, filterEnginesSwitchFiltersFixtures)
	pointStore(t, templateSwitchesStore, filterEnginesSwitchFiltersFixtures, "template_switches.conf", "template_switches.conf.defaults")
	return newFixtureEnv(t, NewFilterEnginesSwitchFilters(nil), filterEnginesSwitchFiltersFixtures, "", content)
}

func init() {
	hashOrderFixtures[filterEnginesSwitchFiltersFixtures] = sortFilterEngineHashOrder
}

// filterEnginesSwitchFiltersDivergences are the scenarios where Go does not do what Perl does,
// and why
var filterEnginesSwitchFiltersDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent (#9940); Go writes the validated values",
}

func TestFilterEnginesSwitchFiltersScenarios(t *testing.T) {
	replayScenarios(t, filterEnginesSwitchFiltersFixtures, filterEnginesSwitchFiltersDivergences, newFilterEnginesSwitchFiltersEnv)
}
