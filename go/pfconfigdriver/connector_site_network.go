package pfconfigdriver

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// The interfaces and the static routes of a connector are stored in
// connectors.conf as one line per entry:
//
//	interfaces=<<EOT
//	eth0.100 10.10.100.1/24 dhcp dns start=10.10.100.10 end=10.10.100.250 lease=300 max_lease=600 dns=8.8.8.8,8.8.4.4 gateway=10.10.100.254 domain=site.example
//	ens192 192.168.50.1/24
//	EOT
//	routes=<<EOT
//	10.20.0.0/16 via 10.10.100.254 dev eth0.100
//	192.168.50.0/24 dev eth0.101
//	EOT
//
// The config::Connector namespace of a PacketFence that knows them gives the
// lists of structures, any other PacketFence the lines as they are stored:
// the connector reads both, it does not depend on the PacketFence it is
// installed next to. A line that cannot be read is dropped.

var (
	connectorVlanInterface  = regexp.MustCompile(`^(.+)\.(\d+)$`)
	connectorPlainInterface = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	connectorInterfaceWord  = regexp.MustCompile(`^([a-z_]+)=(.*)$`)
)

// ParseConnectorInterface reads a line of interfaces. A name
// "<parent>.<vlan>" is a VLAN interface, any other name the interface itself.
func ParseConnectorInterface(line string) (ConnectorInterface, bool) {
	words := strings.Fields(line)
	if len(words) < 2 {
		return ConnectorInterface{}, false
	}
	iface := ConnectorInterface{Parent: words[0], CIDR: words[1], Dhcp: "disabled", DnsServer: "disabled"}
	if m := connectorVlanInterface.FindStringSubmatch(words[0]); m != nil {
		vlan, err := strconv.Atoi(m[2])
		if err != nil {
			return ConnectorInterface{}, false
		}
		iface.Parent, iface.Vlan = m[1], vlan
	} else if !connectorPlainInterface.MatchString(words[0]) {
		return ConnectorInterface{}, false
	}
	for _, word := range words[2:] {
		if m := connectorInterfaceWord.FindStringSubmatch(word); m != nil {
			switch m[1] {
			case "start":
				iface.DhcpStart = m[2]
			case "end":
				iface.DhcpEnd = m[2]
			case "lease":
				iface.DhcpDefaultLeaseTime = m[2]
			case "max_lease":
				iface.DhcpMaxLeaseTime = m[2]
			case "dns":
				iface.Dns = m[2]
			case "gateway":
				iface.Gateway = m[2]
			case "domain":
				iface.DomainName = m[2]
			default:
				return ConnectorInterface{}, false
			}
			continue
		}
		switch word {
		case "dhcp":
			iface.Dhcp = "enabled"
		case "dns":
			iface.DnsServer = "enabled"
		default:
			return ConnectorInterface{}, false
		}
	}
	return iface, true
}

// ParseConnectorRoute reads a line of routes: "<destination> [via <gateway>]
// [dev <interface>]".
func ParseConnectorRoute(line string) (ConnectorRoute, bool) {
	words := strings.Fields(line)
	if len(words) == 0 || len(words)%2 == 0 {
		return ConnectorRoute{}, false
	}
	route := ConnectorRoute{Destination: words[0]}
	for i := 1; i < len(words); i += 2 {
		switch words[i] {
		case "via":
			route.Gateway = words[i+1]
		case "dev":
			route.Interface = words[i+1]
		default:
			return ConnectorRoute{}, false
		}
	}
	return route, true
}

// decodeConnectorList reads a list of connectors.conf either as structures or
// as lines (a string, one entry per line, or a list of lines).
func decodeConnectorList[T any](raw json.RawMessage, parse func(string) (T, bool)) ([]T, error) {
	var lines []string
	switch strings.TrimSpace(string(raw)) {
	case "", "null":
		return nil, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		lines = strings.Split(text, "\n")
	} else {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
		list := make([]T, 0, len(items))
		for _, item := range items {
			if err := json.Unmarshal(item, &text); err == nil {
				lines = append(lines, text)
				continue
			}
			var v T
			if err := json.Unmarshal(item, &v); err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		if len(lines) == 0 {
			return list, nil
		}
	}
	list := make([]T, 0, len(lines))
	for _, line := range lines {
		if v, ok := parse(line); ok {
			list = append(list, v)
		}
	}
	return list, nil
}

func (c *ConnectorConfig) UnmarshalJSON(b []byte) error {
	type plain ConnectorConfig
	aux := struct {
		*plain
		Interfaces json.RawMessage `json:"interfaces"`
		Routes     json.RawMessage `json:"routes"`
	}{plain: (*plain)(c)}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	var err error
	if c.Interfaces, err = decodeConnectorList(aux.Interfaces, ParseConnectorInterface); err != nil {
		return err
	}
	c.Routes, err = decodeConnectorList(aux.Routes, ParseConnectorRoute)
	return err
}
