package configapi

import "testing"

// The fixtures in testdata/firewalls are the responses of the Perl API
// (see replayScenarios), with the roles of that server.

const firewallsFixtures = "testdata/firewalls"

func newFirewallsEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	pointStore(t, rolesStore, firewallsFixtures, "roles.conf", "roles.conf.defaults")
	return newFixtureEnv(t, NewFirewalls(nil), firewallsFixtures, "", content)
}

// firewallsDivergences are the scenarios where Go does not do what Perl does,
// and why
var firewallsDivergences = map[string]string{
	"bulk_import": "Perl writes the items as sent (#9940): the categories not flattened in the response, the password not encrypted; Go writes the validated values",
	"bulk_update": "Perl answers 422 Unable to create form for every typed resource; Go validates each item with the schema of its type",
}

func TestFirewallsScenarios(t *testing.T) {
	replayScenarios(t, firewallsFixtures, firewallsDivergences, newFirewallsEnv)
}
