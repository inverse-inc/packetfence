package configapi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/inverse-inc/packetfence/go/configstore"
)

// The fixtures in testdata/routed_networks are the responses of the Perl
// API (see replayScenarios). The scenarios reach the private interfaces of
// the server of the capture (fakeRoutedNetworkHost); pf.conf holds the
// enforcement of its eth0.69 interface. Its domain is replaced by
// example.com in golden.json.

const routedNetworksFixtures = "testdata/routed_networks"

// fakeRoutedNetworkHost gives the interfaces, the pf.conf and the domain
// of the server of the capture
func fakeRoutedNetworkHost(t *testing.T) {
	t.Helper()
	savedIfaces, savedDomain := routedNetworkInterfaces, routedNetworkDomain
	routedNetworkInterfaces = func() []hostInterface {
		return []hostInterface{
			{Name: "eth0.69", IP: "192.168.0.1", Netmask: "255.255.255.0"},
			// br-2eb5945a20a5: Perl reads br, an interface without address
			{Name: "br"},
			{Name: "docker0", IP: "100.64.0.1", Netmask: "255.255.255.0"},
		}
	}
	routedNetworkDomain = func() string { return "example.com" }
	t.Cleanup(func() { routedNetworkInterfaces, routedNetworkDomain = savedIfaces, savedDomain })
	pointStore(t, pfConfStore, routedNetworksFixtures, "pf.conf", "")
}

func newRoutedNetworksEnv(t *testing.T, content string) *testEnv {
	t.Helper()
	fakeRoutedNetworkHost(t)
	return newFixtureEnv(t, NewRoutedNetworks(nil), routedNetworksFixtures, "", content)
}

// routedNetworksDivergences are the scenarios where Go does not do what
// Perl does, and why
var routedNetworksDivergences = map[string]string{}

func TestRoutedNetworksScenarios(t *testing.T) {
	replayScenarios(t, routedNetworksFixtures, routedNetworksDivergences, newRoutedNetworksEnv)
}

// TestRoutedNetworkInlineL3 checks the Inline Layer 3 networks behind an
// interface with the inlinel2 enforcement, which the server of the capture
// does not have (its eth0.69 is inlinel2,dhcp)
func TestRoutedNetworkInlineL3(t *testing.T) {
	fakeRoutedNetworkHost(t)
	for name, conf := range map[string]string{
		"inlinel2": "[interface eth0.69]\nenforcement=inlinel2\n",
		"inline":   "[interface eth0.69]\nenforcement=inline\n",
		"missing":  "",
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "pf.conf"), []byte(conf), 0o644); err != nil {
			t.Fatal(err)
		}

		pointStore(t, pfConfStore, dir, "pf.conf", "")
		var errs []string
		routedValidate(nil, "10.30.0.0")(configstore.Item{"type": "inlinel3", "next_hop": "192.168.0.254", "network": "10.30.0.0"}, func(field, message string) {
			errs = append(errs, field+": "+message)
		})

		want := 0
		if name == "missing" {
			want = 1
		}

		if len(errs) != want {
			t.Errorf("%s: got %v", name, errs)
		}
	}
}

func TestPerlInterfaceName(t *testing.T) {
	for name, want := range map[string]string{"eth0": "eth0", "eth0.69": "eth0.69", "br-2eb5945a20a5": "br", "veth1a2b": "veth1a2b", "wg-x": "wg"} {
		if got := perlInterfaceName(name); got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
}
