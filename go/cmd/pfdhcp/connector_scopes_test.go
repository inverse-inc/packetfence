package main

import (
	"encoding/json"
	"testing"

	"github.com/inverse-inc/go-utils/sharedutils"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
)

// The fingerprint changes with the DHCP-enabled connector interfaces and only
// with them, whatever their order.
func TestConnectorScopesFingerprint(t *testing.T) {
	scope := pfconfigdriver.ConnectorInterface{Parent: "ens19", CIDR: "192.0.2.1/24", Dhcp: "enabled", DhcpStart: "192.0.2.10", DhcpEnd: "192.0.2.254"}
	other := pfconfigdriver.ConnectorInterface{Parent: "ens20", Vlan: 30, CIDR: "198.51.100.1/24", Dhcp: "enabled", DhcpStart: "198.51.100.10", DhcpEnd: "198.51.100.20"}
	noDhcp := pfconfigdriver.ConnectorInterface{Parent: "ens21", CIDR: "203.0.113.1/24", Dhcp: "disabled"}
	conf := func(ifaces ...pfconfigdriver.ConnectorInterface) pfconfigdriver.Connectors {
		return pfconfigdriver.Connectors{Element: map[string]pfconfigdriver.ConnectorConfig{"c1": {Interfaces: ifaces, Description: "site"}}}
	}

	base := connectorScopesFingerprint(conf(scope, other))
	if connectorScopesFingerprint(conf(other, scope)) != base {
		t.Errorf("order must not matter")
	}
	if connectorScopesFingerprint(conf(scope, other, noDhcp)) != base {
		t.Errorf("an interface without DHCP must not matter")
	}
	changed := scope
	changed.DhcpEnd = "192.0.2.100"
	if connectorScopesFingerprint(conf(changed, other)) == base {
		t.Errorf("a changed range must change the fingerprint")
	}
	if connectorScopesFingerprint(conf(scope)) == base {
		t.Errorf("a removed scope must change the fingerprint")
	}
	if connectorScopesFingerprint(pfconfigdriver.Connectors{}) != connectorScopesFingerprint(conf(noDhcp)) {
		t.Errorf("no DHCP scope at all must fingerprint the same")
	}
}

// The connector interface is looked up apart from the local ones and can be
// swapped or removed at runtime.
func TestLookupConnectorInterface(t *testing.T) {
	intNametoInterface = map[string]*Interface{"eth1": {Name: "eth1"}}
	setConnectorInterface(nil)
	defer setConnectorInterface(nil)
	if _, ok := lookupInterface(ConnectorInterfaceName); ok {
		t.Fatalf("no connector interface expected")
	}
	if i, ok := lookupInterface("eth1"); !ok || i.Name != "eth1" {
		t.Fatalf("local interface lookup")
	}
	setConnectorInterface(&Interface{Name: ConnectorInterfaceName, InterfaceType: ConnectorInterfaceType})
	if i, ok := lookupInterface(ConnectorInterfaceName); !ok || i.InterfaceType != ConnectorInterfaceType {
		t.Fatalf("connector interface lookup")
	}
	DHCPConfig = newDHCPConfig()
	if n := len(servedInterfaces()); n != 1 {
		t.Errorf("served interfaces: %d", n)
	}
}

// A PacketFence without the connector's config model (the connector plugin
// writes connectors.conf) gives config::Connector the interfaces as the lines
// of connectors.conf: they still make the connector DHCP scopes.
func TestConnectorScopeFromConnectorsConfLines(t *testing.T) {
	var connectors pfconfigdriver.Connectors
	payload := `{"site1":{"secret":"s","networks":[],"interfaces":"ens19.30 192.0.2.1/24 dhcp start=192.0.2.10 end=192.0.2.250 lease=300 max_lease=600 dns=198.51.100.53 domain=site.example\nens20 203.0.113.1/24"}}`
	if err := json.Unmarshal([]byte(payload), &connectors.Element); err != nil {
		t.Fatalf("decoding the connectors.conf lines: %v", err)
	}
	ifaces := connectors.Element["site1"].Interfaces
	if len(ifaces) != 2 {
		t.Fatalf("interfaces: %d, want 2", len(ifaces))
	}
	scope := ifaces[0]
	if scope.Parent != "ens19" || scope.Vlan != 30 || !sharedutils.IsEnabled(scope.Dhcp) {
		t.Fatalf("VLAN interface with DHCP: %+v", scope)
	}
	conf, network, ip, err := connectorScopeConf(scope)
	if err != nil {
		t.Fatalf("connectorScopeConf: %v", err)
	}
	if network != "192.0.2.0" || ip.String() != "192.0.2.1" || conf.DhcpStart != "192.0.2.10" || conf.DhcpEnd != "192.0.2.250" || conf.Dns != "198.51.100.53" || conf.DomainName != "site.example" || conf.Gateway != "192.0.2.1" {
		t.Errorf("scope: network %s ip %s conf %+v", network, ip, conf)
	}
	if sharedutils.IsEnabled(ifaces[1].Dhcp) {
		t.Errorf("an interface without dhcp must not serve: %+v", ifaces[1])
	}
}
