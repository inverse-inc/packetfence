package pfconfigdriver

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestConnectorConfigSiteNetwork(t *testing.T) {
	vlan := ConnectorInterface{Parent: "eth0", Vlan: 100, CIDR: "10.10.100.1/24", Dhcp: "enabled", DnsServer: "enabled",
		DhcpStart: "10.10.100.10", DhcpEnd: "10.10.100.250", DhcpDefaultLeaseTime: "300", DhcpMaxLeaseTime: "600",
		Dns: "8.8.8.8,8.8.4.4", Gateway: "10.10.100.254", DomainName: "site.example"}
	plain := ConnectorInterface{Parent: "ens192", CIDR: "192.168.50.1/24", Dhcp: "disabled", DnsServer: "disabled"}
	routes := []ConnectorRoute{
		{Destination: "10.20.0.0/16", Gateway: "10.10.100.254", Interface: "eth0.100"},
		{Destination: "192.168.50.0/24", Interface: "eth0.101"},
	}
	vlanLine := `eth0.100 10.10.100.1/24 dhcp dns start=10.10.100.10 end=10.10.100.250 lease=300 max_lease=600 dns=8.8.8.8,8.8.4.4 gateway=10.10.100.254 domain=site.example`

	for name, doc := range map[string]string{
		// a PacketFence that does not know the lists: the stored lines
		"lines": `{"secret":"s","networks":["10.10.0.0/16"],
			"interfaces":"` + vlanLine + `\n  ens192 192.168.50.1/24 \n\nnot.an.interface\neth1 10.0.0.1/24 unknown",
			"routes":"10.20.0.0/16 via 10.10.100.254 dev eth0.100\n192.168.50.0/24 dev eth0.101\n10.0.0.0/8 via\n10.0.0.0/8 to 10.0.0.1"}`,
		"list of lines": `{"secret":"s","networks":["10.10.0.0/16"],
			"interfaces":["` + vlanLine + `","ens192 192.168.50.1/24"],
			"routes":["10.20.0.0/16 via 10.10.100.254 dev eth0.100","192.168.50.0/24 dev eth0.101"]}`,
		// a PacketFence that knows them: the structures
		"structures": `{"secret":"s","networks":["10.10.0.0/16"],
			"interfaces":[{"parent":"eth0","vlan":100,"cidr":"10.10.100.1/24","dhcp":"enabled","dns_server":"enabled",
				"dhcp_start":"10.10.100.10","dhcp_end":"10.10.100.250","dhcp_default_lease_time":"300","dhcp_max_lease_time":"600",
				"dns":"8.8.8.8,8.8.4.4","gateway":"10.10.100.254","domain_name":"site.example"},
				{"parent":"ens192","vlan":null,"cidr":"192.168.50.1/24","dhcp":"disabled","dns_server":"disabled"}],
			"routes":[{"destination":"10.20.0.0/16","gateway":"10.10.100.254","interface":"eth0.100"},
				{"destination":"192.168.50.0/24","gateway":"","interface":"eth0.101"}]}`,
	} {
		var c ConnectorConfig
		if err := json.Unmarshal([]byte(doc), &c); err != nil {
			t.Fatalf("%s: %s", name, err)
		}
		if c.Secret != "s" || !reflect.DeepEqual(c.Networks, []string{"10.10.0.0/16"}) {
			t.Errorf("%s: the other settings are lost: %+v", name, c)
		}
		if want := []ConnectorInterface{vlan, plain}; !reflect.DeepEqual(c.Interfaces, want) {
			t.Errorf("%s: interfaces\n got %+v\nwant %+v", name, c.Interfaces, want)
		}
		if !reflect.DeepEqual(c.Routes, routes) {
			t.Errorf("%s: routes\n got %+v\nwant %+v", name, c.Routes, routes)
		}
	}

	// none, and in the map of the namespace
	var all map[string]ConnectorConfig
	if err := json.Unmarshal([]byte(`{"a":{"secret":"s"},"b":{"interfaces":null,"routes":""},"c":{"interfaces":"ens18.22 10.22.0.1/24"}}`), &all); err != nil {
		t.Fatal(err)
	}
	if len(all["a"].Interfaces) != 0 || len(all["b"].Interfaces) != 0 || len(all["b"].Routes) != 0 {
		t.Errorf("lists of a connector without any: %+v", all)
	}
	if got := all["c"].Interfaces; len(got) != 1 || got[0].Name() != "ens18.22" || got[0].CIDR != "10.22.0.1/24" {
		t.Errorf("interfaces of c: %+v", got)
	}
}
