package configapi

import "testing"

// The fixtures in testdata/provisioning_filters are the responses of the
// Perl API (see replayScenarios), with provisioning_filters.conf.defaults
// and provisioning_filters_meta.conf(.defaults) of that server.

const filterEnginesProvisioningFiltersFixtures = "testdata/provisioning_filters"

func newFilterEnginesProvisioningFiltersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fakeNodeCategories(t, filterEnginesProvisioningFiltersFixtures)
	pointStore(t, rolesStore, filterEnginesProvisioningFiltersFixtures, "roles.conf", "roles.conf.defaults")
	pointStore(t, provisioningFiltersMetaStore, filterEnginesProvisioningFiltersFixtures, "provisioning_filters_meta.conf", "provisioning_filters_meta.conf.defaults")
	return newFixtureEnv(t, NewFilterEnginesProvisioningFilters(nil), filterEnginesProvisioningFiltersFixtures, "provisioning_filters.conf.defaults", content)
}

func init() {
	hashOrderFixtures[filterEnginesProvisioningFiltersFixtures] = sortFilterEngineHashOrder
}

// filterEnginesProvisioningFiltersDivergences are the scenarios where Go
// does not do what Perl does, and why
var filterEnginesProvisioningFiltersDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent (#9940); Go writes the validated values",
	"bulk_update": "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
}

func TestFilterEnginesProvisioningFiltersScenarios(t *testing.T) {
	replayScenarios(t, filterEnginesProvisioningFiltersFixtures, filterEnginesProvisioningFiltersDivergences, newFilterEnginesProvisioningFiltersEnv)
}
