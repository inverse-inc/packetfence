package configapi

import "testing"

// The fixtures in testdata/domains_connectors are the responses of the Perl API
// (see replayScenarios).

const connectorsDomainsConnectorsFixtures = "testdata/domains_connectors"

func newConnectorsDomainsConnectorsEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	// the connectors of the options, the connectors.conf of the capture
	pointStore(t, connectorsStore, connectorsDomainsConnectorsFixtures, "connectors.conf", "")
	return newFixtureEnv(t, NewConnectorsDomainsConnectors(nil), connectorsDomainsConnectorsFixtures, "", content)
}

// connectorsDomainsConnectorsDivergences are the scenarios where Go does not do what Perl does,
// and why
var connectorsDomainsConnectorsDivergences = map[string]string{}

func TestConnectorsDomainsConnectorsScenarios(t *testing.T) {
	replayScenarios(t, connectorsDomainsConnectorsFixtures, connectorsDomainsConnectorsDivergences, newConnectorsDomainsConnectorsEnv)
}
