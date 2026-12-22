package configapi

import "testing"

// The fixtures in testdata/network_behavior_policies are the responses of the Perl API
// (see replayScenarios).

const networkBehaviorPoliciesFixtures = "testdata/network_behavior_policies"

func newNetworkBehaviorPoliciesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fingerbankFixture(t)
	return newFixtureEnv(t, NewNetworkBehaviorPolicies(nil), networkBehaviorPoliciesFixtures, "", content)
}

// networkBehaviorPoliciesDivergences are the scenarios where Go does not do what Perl does,
// and why
var networkBehaviorPoliciesDivergences = map[string]string{
	"bulk_import":                  "Perl writes the items as sent (#9940): HASH(0x...) for the Duration fields and the attribute weights, the lists not flattened; Go writes the validated values",
	"create_bad_values":            "a multiple FingerbankSelect with no_options reads a list of devices as one id: the Perl error shows ARRAY(0x...); Go shows the id",
	"create_devices":               "a multiple FingerbankSelect with no_options reads a list of devices as one id: Perl dies (a 500) on the list of devices; Go writes it",
	"create_minimal":               "Perl writes HASH(0x...) for the Duration fields missing from the request; Go writes nothing, their defaults are read",
	"create_single_device":         "Perl writes HASH(0x...) for the Duration fields missing from the request; Go writes nothing, their defaults are read",
	"put_required_only":            "Perl writes HASH(0x...) for the Duration fields missing from the request; Go writes nothing, their defaults are read",
	"patch_devices_excluded_empty": "a multiple FingerbankSelect with no_options reads a list of devices as one id: Perl dies (a 500) on the stored lists of devices; Go updates it",
	"patch_devices_excluded_null":  "a multiple FingerbankSelect with no_options reads a list of devices as one id: Perl dies (a 500) on the stored lists of devices; Go updates it",
	"patch_devices_excluded_value": "a multiple FingerbankSelect with no_options reads a list of devices as one id: Perl dies (a 500) on the stored lists of devices; Go updates it",
	"patch_devices_included_empty": "a multiple FingerbankSelect with no_options reads a list of devices as one id: Perl dies (a 500) on the stored lists of devices; Go updates it",
	"patch_devices_included_null":  "a multiple FingerbankSelect with no_options reads a list of devices as one id: Perl dies (a 500) on the stored lists of devices; Go updates it",
	"patch_devices_included_value": "a multiple FingerbankSelect with no_options reads a list of devices as one id: Perl dies (a 500) on the stored lists of devices; Go updates it",
}

func TestNetworkBehaviorPoliciesScenarios(t *testing.T) {
	replayScenarios(t, networkBehaviorPoliciesFixtures, networkBehaviorPoliciesDivergences, newNetworkBehaviorPoliciesEnv)
}
