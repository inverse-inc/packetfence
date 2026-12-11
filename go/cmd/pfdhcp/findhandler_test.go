package main

import (
	"net"
	"testing"
)

func newTestNetwork(t *testing.T, cidr string, layer2 bool) Network {
	t.Helper()
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		t.Fatalf("Failed to parse CIDR %s: %v", cidr, err)
	}
	return Network{
		network:     *ipnet,
		dhcpHandler: &DHCPHandler{layer2: layer2},
	}
}

func TestRoutedNetworkContains(t *testing.T) {
	iface := &Interface{
		network: []Network{
			newTestNetwork(t, "192.0.2.0/24", true),
			newTestNetwork(t, "198.51.100.0/24", false),
		},
	}

	if !iface.routedNetworkContains(net.IPv4(198, 51, 100, 65)) {
		t.Error("Expected 198.51.100.65 to be in a routed network")
	}
	if iface.routedNetworkContains(net.IPv4(192, 0, 2, 50)) {
		t.Error("Expected 192.0.2.50 not to be in a routed network")
	}
	if iface.routedNetworkContains(net.IPv4zero) {
		t.Error("Expected 0.0.0.0 not to be in a routed network")
	}
	if iface.routedNetworkContains(nil) {
		t.Error("Expected nil not to be in a routed network")
	}
}
