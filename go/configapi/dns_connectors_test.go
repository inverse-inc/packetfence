package configapi

import "testing"

// The fixtures in testdata/dns_connectors are the responses of the Perl API
// (see replayScenarios), with the domains connectors of domains_connectors.conf
// (in place of the server's during the capture) and the RADIUS source of the
// server (authentication.conf, its pfconnector_port 7898). Capture with the
// config::DnsConnectors namespace: the port check reads it from pfconfig.

const connectorsDnsConnectorsFixtures = "testdata/dns_connectors"

func newConnectorsDnsConnectorsEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	// the domains of the options, the RADIUS sources of the port check
	pointStore(t, domainsConnectorsStore, connectorsDnsConnectorsFixtures, "domains_connectors.conf", "")
	pointStore(t, authenticationStore, connectorsDnsConnectorsFixtures, "authentication.conf", "")
	return newFixtureEnv(t, NewConnectorsDnsConnectors(nil), connectorsDnsConnectorsFixtures, "", content)
}

// connectorsDnsConnectorsDivergences are the scenarios where Go does not do what Perl does,
// and why
var connectorsDnsConnectorsDivergences = map[string]string{
	"bulk_import":          "Perl answers the items as flattened in place by the store (domains \"dom1,dom2\", #9940): Go answers them as sent",
	"patch_domains_object": "Perl gives the address of the reference, 'HASH(0x...)' is not a valid value: Go gives the JSON of the value",
}

func TestConnectorsDnsConnectorsScenarios(t *testing.T) {
	replayScenarios(t, connectorsDnsConnectorsFixtures, connectorsDnsConnectorsDivergences, newConnectorsDnsConnectorsEnv)
}
