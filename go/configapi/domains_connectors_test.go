package configapi

import (
	"path/filepath"
	"testing"
)

// The fixtures in testdata/domains_connectors are the responses of the Perl API
// (see replayScenarios).

const connectorsDomainsConnectorsFixtures = "testdata/domains_connectors"

func newConnectorsDomainsConnectorsEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	// the connectors of the options, the connectors.conf of the capture
	file, err := filepath.Abs(filepath.Join(connectorsDomainsConnectorsFixtures, "connectors.conf"))
	if err != nil {
		t.Fatal(err)
	}

	saved := connectorsStore.File
	connectorsStore.File = file
	t.Cleanup(func() { connectorsStore.File = saved })
	return newFixtureEnv(t, NewConnectorsDomainsConnectors(nil), connectorsDomainsConnectorsFixtures, "", content)
}

// connectorsDomainsConnectorsDivergences are the scenarios where Go does not do what Perl does,
// and why
var connectorsDomainsConnectorsDivergences = map[string]string{}

func TestConnectorsDomainsConnectorsScenarios(t *testing.T) {
	replayScenarios(t, connectorsDomainsConnectorsFixtures, connectorsDomainsConnectorsDivergences, newConnectorsDomainsConnectorsEnv)
}
