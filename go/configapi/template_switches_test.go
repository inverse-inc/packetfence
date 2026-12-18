package configapi

import "testing"

// The fixtures in testdata/template_switches are the responses of the Perl API
// (see replayScenarios), with template_switches.conf.defaults of that server.

const templateSwitchesFixtures = "testdata/template_switches"

func newTemplateSwitchesEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	return newFixtureEnv(t, NewTemplateSwitches(nil), templateSwitchesFixtures, "template_switches.conf.defaults", content)
}

// templateSwitchesDivergences are the scenarios where Go does not do what Perl does,
// and why
var templateSwitchesDivergences = map[string]string{
	"bulk_import":                     "Perl writes the RADIUS attributes as sent, HASH(0x...) lines (#9940): Go writes their validated lines",
	"patch_acceptVlan_string_element": "Perl writes a string element of RADIUS attributes as \"=\", read back as an empty attribute: Go reads it as a stored \"<type> = <value>\" line",
	"bulk_update_partial":             "Perl merges the stored lines of the RADIUS attributes and writes each as \"=\": Go keeps them",
}

func TestTemplateSwitchesScenarios(t *testing.T) {
	replayScenarios(t, templateSwitchesFixtures, templateSwitchesDivergences, newTemplateSwitchesEnv)
}
