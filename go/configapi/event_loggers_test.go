package configapi

import "testing"

// The fixtures in testdata/event_loggers are the responses of the Perl API
// (see replayScenarios), with an empty event_loggers.conf on that server.

const eventLoggersFixtures = "testdata/event_loggers"

func newEventLoggersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, NewEventLoggers(nil), eventLoggersFixtures, "", content)
}

// eventLoggersDivergences are the scenarios where Go does not do what Perl does,
// and why
var eventLoggersDivergences = map[string]string{
	"bulk_import": "Perl answers the items as flattened in place by the store (namespaces \"auth_log,dns_audit_log\", #9940): Go answers them as sent",
	"bulk_update": "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
}

func TestEventLoggersScenarios(t *testing.T) {
	replayScenarios(t, eventLoggersFixtures, eventLoggersDivergences, newEventLoggersEnv)
}
