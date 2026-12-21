package configapi

import "testing"

// The fixtures in testdata/syslog_forwarders are the responses of the Perl API
// (see replayScenarios), with syslog.conf.defaults of that server.

const syslogForwardersFixtures = "testdata/syslog_forwarders"

func newSyslogForwardersEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, NewSyslogForwarders(nil), syslogForwardersFixtures, "syslog.conf.defaults", content)
}

// syslogForwardersDivergences are the scenarios where Go does not do what Perl does,
// and why
var syslogForwardersDivergences = map[string]string{
	"bulk_import": "Perl answers the items as changed in place by the store (#9940): logs \"ALL\" without all_logs; Go answers them as sent",
	"bulk_update": "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
}

func TestSyslogForwardersScenarios(t *testing.T) {
	replayScenarios(t, syslogForwardersFixtures, syslogForwardersDivergences, newSyslogForwardersEnv)
}
