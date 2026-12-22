package configapi

import "testing"

// The fixtures in testdata/event_handlers are the responses of the Perl API
// (see replayScenarios).

const eventHandlersFixtures = "testdata/event_handlers"

func newEventHandlersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, NewEventHandlers(nil), eventHandlersFixtures, "", content)
}

// eventHandlersDivergences are the scenarios where Go does not do what Perl does,
// and why
var eventHandlersDivergences = map[string]string{
	"bulk_import":        "Perl writes the items as sent (#9940): HASH(0x...) for the Duration field; Go writes the validated values",
	"bulk_update":        "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
	"put_required_only":  "Perl writes HASH(0x...) for the Duration field missing from the request",
	"create_regex_rules": "Perl writes HASH(0x...) for the rate_limit missing from the request, of the handler and of a rule",
	"patch_regex_rules":  "Perl writes HASH(0x...) for the rate_limit missing from a rule",
}

func TestEventHandlersScenarios(t *testing.T) {
	replayScenarios(t, eventHandlersFixtures, eventHandlersDivergences, newEventHandlersEnv)
}
