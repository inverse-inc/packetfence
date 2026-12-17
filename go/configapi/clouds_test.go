package configapi

import "testing"

// The fixtures in testdata/clouds are the responses of the Perl API
// (see replayScenarios).

const cloudsFixtures = "testdata/clouds"

func newCloudsEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, NewClouds(nil), cloudsFixtures, "", content)
}

// cloudsDivergences are the scenarios where Go does not do what Perl does,
// and why
var cloudsDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent, the client_secret in clear; Go writes the validated values, encrypted",
	"bulk_update": "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
}

func TestCloudsScenarios(t *testing.T) {
	replayScenarios(t, cloudsFixtures, cloudsDivergences, newCloudsEnv)
}
