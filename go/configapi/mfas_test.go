package configapi

import "testing"

// The fixtures in testdata/mfas are the responses of the Perl API
// (see replayScenarios).

const mfasFixtures = "testdata/mfas"

func newMfasEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, NewMfas(nil), mfasFixtures, "", content)
}

// mfasDivergences are the scenarios where Go does not do what Perl does,
// and why
var mfasDivergences = map[string]string{
	"bulk_import":       "Perl writes the items as sent (#9940): HASH(0x...) for the Duration fields; Go writes the validated values",
	"bulk_update":       "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
	"put_required_only": "Perl writes HASH(0x...) for the Duration fields missing from the request",
}

func TestMfasScenarios(t *testing.T) {
	replayScenarios(t, mfasFixtures, mfasDivergences, newMfasEnv)
}
