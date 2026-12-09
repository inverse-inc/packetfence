package maint

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/inverse-inc/go-utils/mac"
)

func TestMatcher(t *testing.T) {
	tests := []struct {
		in  string
		out Matcher
		err error
	}{
		{

			in: "permit tcp any any",
			out: Matcher{

				Action: "permit",
				Proto:  IpProtocol("tcp"),
				Port:   0,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "",
			},
		},
		{

			in: "permit tcp any any #Supports comments",
			out: Matcher{

				Action: "permit",
				Proto:  IpProtocol("tcp"),
				Port:   0,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "",
			},
		},
		{

			in: "permit tcp any any #Supports #comments",
			out: Matcher{

				Action: "permit",
				Proto:  IpProtocol("tcp"),
				Port:   0,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "",
			},
		},
		{

			in: "permit tcp any any eq 18",
			out: Matcher{

				Action: "permit",
				Proto:  IpProtocol("tcp"),
				Port:   18,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{

			in: "permit udp any any eq 18",
			out: Matcher{
				Action: "permit",
				Proto:  IpProtocol("udp"),
				Port:   18,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "permit tcp any any eq 113",
			out: Matcher{
				Action: "permit",
				Proto:  IpProtocol("tcp"),
				Port:   113,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "permit udp any any eq 113",
			out: Matcher{
				Action: "permit",
				Proto:  IpProtocol("udp"),
				Port:   113,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any any eq 28",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   28,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny udp any any eq 28",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   28,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any host 8.8.8.8 eq 10",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   10,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("8.8.8.8" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny udp any host 8.8.8.8 eq 10",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   10,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("8.8.8.8" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any host 8.8.8.8 eq 11",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   11,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("8.8.8.8" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny udp any host 8.8.8.8 eq 11",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   11,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("8.8.8.8" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any host 8.8.8.8 eq 12",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   12,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("8.8.8.8" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny udp any host 8.8.8.8 eq 12",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   12,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("8.8.8.8" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any any eq 91",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   91,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny udp any any eq 91",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   91,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any any eq 99",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   99,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny udp any any eq 99",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   99,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any any eq 85",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   85,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny udp any any eq 85",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   85,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "permit tcp any any eq 156",
			out: Matcher{
				Action: "permit",
				Proto:  IpProtocol("tcp"),
				Port:   156,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "permit udp any any eq 156",
			out: Matcher{
				Action: "permit",
				Proto:  IpProtocol("udp"),
				Port:   156,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any any eq 55",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   55,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny udp any any eq 55",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   55,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any any eq 83",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   83,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny udp any any eq 83",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   83,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any host 172.17.0.71 eq 789",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   789,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("172.17.0.71" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny udp any host 172.17.0.71 eq 789",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   789,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("172.17.0.71" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any host 100.100.100.71 eq 789",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   789,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("100.100.100.71" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny udp any host 100.100.100.71 eq 789",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   789,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("100.100.100.71" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny tcp any host 200.200.200.71 eq 789",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("tcp"),
				Port:   789,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("200.200.200.71" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny udp any host 200.200.200.71 eq 789",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   789,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("200.200.200.71" + "/32"),
				Op:     "eq",
			},
		},
		{
			in: "deny udp any 200.200.201.0 0.0.0.255 eq 789",
			out: Matcher{
				Action: "deny",
				Proto:  IpProtocol("udp"),
				Port:   789,
				SrcNet: AnyPrefix,
				DstNet: netip.MustParsePrefix("200.200.201.0" + "/24"),
				Op:     "eq",
			},
		},
		{
			in: "#deny udp any host 11:11:11:11:11:11 eq 789",
			out: Matcher{
				Action: "deny",
				DstMac: mac.Mac{0x11, 0x11, 0x11, 0x11, 0x11, 0x11},
				Proto:  IpProtocol("udp"),
				Port:   789,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in: "#deny udp any host 11:11:11:11:11:11 eq 789 # Comment",
			out: Matcher{
				Action: "deny",
				DstMac: mac.Mac{0x11, 0x11, 0x11, 0x11, 0x11, 0x11},
				Proto:  IpProtocol("udp"),
				Port:   789,
				SrcNet: AnyPrefix,
				DstNet: AnyPrefix,
				Op:     "eq",
			},
		},
		{
			in:  "#deny udp any host 11:11:11:11:11:11 eq ",
			err: fmt.Errorf("Invalid Syntax: '#deny udp any host 11:11:11:11:11:11 eq '"),
		},
		{
			in:  "#deny",
			err: fmt.Errorf("Invalid Syntax: '#deny'"),
		},
		{
			in:  "",
			err: fmt.Errorf("Invalid Syntax: ''"),
		},
		{
			in: "permit udp any any range 8000 9000",
			out: Matcher{
				Action:  "permit",
				DstMac:  mac.Mac{},
				Proto:   IpProtocol("udp"),
				Port:    8000,
				EndPort: 9000,
				SrcNet:  AnyPrefix,
				DstNet:  AnyPrefix,
				Op:      "range",
			},
		},
		{
			in: "permit tcp any any range 8000 8000",
			out: Matcher{
				Action:  "permit",
				DstMac:  mac.Mac{},
				Proto:   IpProtocol("tcp"),
				Port:    8000,
				EndPort: 8000,
				SrcNet:  AnyPrefix,
				DstNet:  AnyPrefix,
				Op:      "range",
			},
		},
		{
			in:  "permit udp any any range 9000 8000",
			err: fmt.Errorf("Invalid port range '%s': start port is greater than end port", "permit udp any any range 9000 8000"),
		},
		{
			in:  "permit udp any any range 8000",
			err: fmt.Errorf("Invalid Syntax: 'permit udp any any range 8000'"),
		},
	}

	for _, test := range tests {
		matcher, err := ParseAcl(test.in)
		if err != nil {
			if test.err == nil {
				t.Errorf("Parse error acl '%s': %s", test.in, err.Error())
			} else if err.Error() != test.err.Error() {
				t.Errorf("Parse acl '%s' error is '%s' expected '%s'", test.in, err.Error(), test.err.Error())
			}

			continue
		}

		if test.err != nil {
			t.Errorf("Parse acl '%s' succeeded expected error '%s'", test.in, test.err.Error())
			continue
		}

		if diff := cmp.Diff(
			matcher,
			test.out,
			cmp.Comparer(
				func(a, b netip.Prefix) bool {
					return a.String() == b.String()
				},
			),
		); diff != "" {
			t.Fatalf("Matcher does not match %s", diff)
		}
	}
}

func TestMatchNetworkEvent(t *testing.T) {

	tests := []struct {
		acl     string
		event   NetworkEvent
		matches bool
	}{
		{
			"permit tcp any host 10.0.0.3 eq 18",
			NetworkEvent{
				DestPort:   18,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolTcp,
			},
			true,
		},
		{
			"permit tcp any any eq 18",
			NetworkEvent{
				DestPort:   18,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolTcp,
			},
			true,
		},
		{
			"permit tcp any any",
			NetworkEvent{
				DestPort:   12,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolTcp,
			},
			true,
		},
		{
			"permit tcp any 10.0.0.0 0.0.0.255 eq 18",
			NetworkEvent{
				DestPort:   18,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolTcp,
			},
			true,
		},
		{
			"permit tcp any 10.0.0.0 0.0.0.255 eq 18",
			NetworkEvent{
				DestPort:   19,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolTcp,
			},
			false,
		},
		{
			"permit udp any 10.0.0.0 0.0.0.255 eq 19",
			NetworkEvent{
				DestPort:   19,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolUdp,
			},
			true,
		},
		{
			"#permit udp any host 11:11:11:11:11:11 eq 19",
			NetworkEvent{
				DestPort:   19,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolUdp,
				DestInventoryitem: &InventoryItem{
					ExternalIDS: []string{"11:11:11:11:11:11"},
				},
			},
			true,
		},
		{
			"#permit udp any host 11:11:11:11:11:11 eq 19",
			NetworkEvent{
				DestPort:   19,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolUdp,
				DestInventoryitem: &InventoryItem{
					ExternalIDS: []string{"11:11:11:11:11:12"},
				},
			},
			false,
		},
		{
			"#permit udp any host aa:bb:cc:dd:ee:ff eq 19",
			NetworkEvent{
				DestPort:   19,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolUdp,
				DestInventoryitem: &InventoryItem{
					ExternalIDS: []string{"AA:BB:CC:DD:EE:FF"},
				},
			},
			true,
		},
		{
			"#permit udp any host AA:BB:CC:DD:EE:FF eq 19",
			NetworkEvent{
				DestPort:   19,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolUdp,
				DestInventoryitem: &InventoryItem{
					ExternalIDS: []string{"aa:bb:cc:dd:ee:ff"},
				},
			},
			true,
		},
		{
			"permit tcp any any eq 0",
			NetworkEvent{
				DestPort:   22,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolTcp,
			},
			false,
		},
		{
			"deny tcp any any",
			NetworkEvent{
				DestPort:   22,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolTcp,
			},
			false,
		},
		{
			"permit tcp any any range 8000 9000",
			NetworkEvent{
				DestPort:   22,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolTcp,
			},
			false,
		},
		{
			"permit tcp any any range 8000 9000",
			NetworkEvent{
				DestPort:   8000,
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
				IpProtocol: IpProtocolTcp,
			},
			true,
		},
	}

	for _, test := range tests {
		matcher, err := ParseAcl(test.acl)
		if err != nil {
			t.Fatalf("Error parsing acl %s", err.Error())
		}

		if matcher.Matches(&test.event) != test.matches {
			t.Fatalf("Acl did not match network event: Matcher %v", matcher)
		}
	}

	ne := NetworkEvent{
		DestPort:   18,
		SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
		DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
		IpProtocol: IpProtocolTcp,
	}

	matcher, _ := ParseAcl("permit tcp any host 10.0.0.3 eq 18")
	if !matcher.Matches(&ne) {
		t.Fatalf("Acl did not match network event")
	}

	matcher, _ = ParseAcl("permit tcp any 10.0.0.0 0.0.0.255 eq 18")
	if !matcher.Matches(&ne) {
		t.Fatalf("Acl did not match network event")
	}

	// A catch-all deny must not attribute the flow to its policy.
	policies := []Policy{
		{
			EnforcementInfo: []EnforcementInfo{{RuleID: "AAAA", Verdict: "allow"}},
			Acls:            []string{"permit tcp any any eq 443", "deny tcp any any"},
		},
		{
			EnforcementInfo: []EnforcementInfo{{RuleID: "BBBB", Verdict: "block"}},
			Acls:            []string{"permit tcp any any eq 22"},
		},
	}
	for i := range policies {
		policies[i].UpdateMatchers()
	}

	ne.DestPort = 22
	ei := matchEnforcementInfo(policies, &ne)
	if ei == nil || ei.RuleID != "BBBB" {
		t.Fatalf("Expected rule-id BBBB, got %v", ei)
	}

}

const RolesPoliciesMapJSON = `
{
  "ByRoles": {
    "IoT-Lighting": [
      {
        "enforcement_info": [
          {
            "policy-revision": 3,
            "verdict": "allow",
            "dc-inventory-revision": 1725462233,
            "rule-id": "0455792c-257b-46dd-95fd-12d5fcec26f0/"
          }
        ],
        "acls": [
          "permit tcp any any eq 22",
          "permit udp any any eq 22",
          "permit tcp any any eq 80",
          "permit udp any any eq 80",
          "permit tcp any any eq 443",
          "permit udp any any eq 443"
        ]
      },
      {
        "enforcement_info": [
          {
            "policy-revision": 3,
            "verdict": "allow",
            "dc-inventory-revision": 1725462233,
            "rule-id": "28477cf7-234e-4751-8ced-542464017b1c/"
          }
        ],
        "acls": [
          "permit tcp any 10.15.1.0 0.0.0.255 eq 3389",
          "permit udp any 10.15.1.0 0.0.0.255 eq 3389"
        ]
      },
      {
        "enforcement_info": [
          {
            "policy-revision": 3,
            "verdict": "allow",
            "dc-inventory-revision": 1725462233,
            "rule-id": "28477cf7-234e-4751-8ced-542464017b1c/"
          }
        ],
        "acls": [
          "permit tcp any 10.15.1.0 0.0.0.255 eq 3389",
          "permit udp any 10.15.1.0 0.0.0.255 eq 3389"
        ]
      },
      {
        "enforcement_info": [
          {
            "policy-revision": 66,
            "verdict": "allow",
            "dc-inventory-revision": 1727715416,
            "rule-id": "d2cdcbd9-5acd-4021-ba96-fdecbbf77473/"
          }
        ],
        "acls": [
          "#permit tcp any host 00:50:56:9d:44:ca eq 222",
          "#permit udp any host 00:50:56:9d:44:ca eq 222",
          "#permit tcp any host 00:50:56:9d:44:ca eq 333",
          "#permit udp any host 00:50:56:9d:44:ca eq 333"
        ]
      }
    ]
  },
  "ImplictPolices": [
    {
      "enforcement_info": [
        {
          "policy-revision": 3,
          "verdict": "allow",
          "dc-inventory-revision": 1725462233,
          "rule-id": "IOT IMPLICIT DNS/IOT IMPLICIT RULES"
        }
      ],
      "acls": [
        "permit udp any host 8.8.8.8 eq 53",
        "permit tcp any host 8.8.8.8 eq 53",
        "permit udp any host 8.8.4.4 eq 53",
        "permit tcp any host 8.8.4.4 eq 53"
      ]
    },
    {
      "enforcement_info": [
        {
          "policy-revision": 3,
          "verdict": "allow",
          "dc-inventory-revision": 1725462233,
          "rule-id": "IOT IMPLICIT DHCP/IOT IMPLICIT RULES"
        }
      ],
      "acls": [
        "permit udp any any eq 67",
        "permit udp any any eq 68"
      ]
    }
  ]
}
`

const RolesPoliciesMapJSON2 = `
{
  "ByRoles": {
    "Camera": [
      {
        "enforcement_info": [
          {
            "policy-revision": 5,
            "verdict": "allow",
            "dc-inventory-revision": 1789490934,
            "rule-id": "87eefb01-d99f-4e16-81c9-8b81e94b7cb1/rule1"
          }
        ],
        "acls": [
          "permit tcp any any",
          "permit udp any any"
        ]
      },
      {
        "enforcement_info": [
          {
            "policy-revision": 5,
            "verdict": "allow",
            "dc-inventory-revision": 1789490934,
            "rule-id": "e15f009c-7179-4ad4-a759-e0d8846d90a6/rule2"
          }
        ],
        "acls": [
          "permit tcp any any eq 443",
          "permit udp any any eq 443"
        ]
      }
    ]
  },
  "ImplictPolices": [
    {
      "enforcement_info": [
        {
          "policy-revision": 5,
          "verdict": "allow",
          "dc-inventory-revision": 1789490934,
          "rule-id": "implicit IOT DNS/IMPLICIT IOT RULES"
        }
      ],
      "acls": [
        "permit udp any host 8.8.8.8 eq 53",
        "permit tcp any host 8.8.8.8 eq 53",
        "permit udp any host 8.8.4.4 eq 53",
        "permit tcp any host 8.8.4.4 eq 53"
      ]
    },
    {
      "enforcement_info": [
        {
          "policy-revision": 5,
          "verdict": "allow",
          "dc-inventory-revision": 1789490934,
          "rule-id": "implicit IOT DHCP/IMPLICIT IOT RULES"
		 }
      ],
      "acls": [
        "permit udp any any eq 67",
        "permit udp any any eq 68"
      ]
    }
  ],
  "NodesPolicies": {}
}
`

func TestPolicyLoad(t *testing.T) {
	lookup := PolicyLookup{}
	err := json.Unmarshal([]byte(RolesPoliciesMapJSON), &lookup)
	if err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	lookup.UpdateMatchers()
	ne := NetworkEvent{
		DestPort:   222,
		SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
		DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
		IpProtocol: IpProtocolUdp,
		DestInventoryitem: &InventoryItem{
			ExternalIDS: []string{"00:50:56:9d:44:ca"},
		},
	}

	ei, found := lookup.LookupByRoles("IoT-Lighting", &ne)
	if !found {
		t.Fatalf("LookupByRoles found no policies for IoT-Lighting")
	}

	if diff := cmp.Diff(
		ei,
		&EnforcementInfo{
			RuleID:              "d2cdcbd9-5acd-4021-ba96-fdecbbf77473/",
			Verdict:             "allow",
			PolicyRevision:      66,
			DcInventoryRevision: 1727715416,
		},
	); diff != "" {
		t.Fatalf("LookupByRoles does not match %s", diff)
	}

}

/*
func TestPolicyLookup(t *testing.T) {
	lookup := PolicyLookup{}
	err := json.Unmarshal([]byte(RolesPoliciesMapJSON2), &lookup)
	if err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	lookup.UpdateMatchers()
	ne := NetworkEvent{
		DestPort:   222,
		SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
		DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 3}),
		IpProtocol: IpProtocolUdp,
		DestInventoryitem: &InventoryItem{
			ExternalIDS: []string{"00:50:56:9d:44:ca"},
		},
	}

	if diff := cmp.Diff(
		lookup.LookupByRoles("IoT-Lighting", &ne),
		&EnforcementInfo{
			RuleID:              "d2cdcbd9-5acd-4021-ba96-fdecbbf77473/",
			Verdict:             "allow",
			PolicyRevision:      66,
			DcInventoryRevision: 1727715416,
		},
	); diff != "" {
		t.Fatalf("LookupByRoles does not match %s", diff)
	}

}
*/

func TestRoleKeyIsCaseInsensitive(t *testing.T) {
	// node.mac is compared case-insensitively by MariaDB but a Go map is not;
	// MACs filled in from ip4log keep whatever case the writer used.
	if macKey("AA:BB:CC:DD:EE:FF") != macKey("aa:bb:cc:dd:ee:ff") {
		t.Fatal("macKey must normalize case")
	}
	if macKey("aa:bb:cc:dd:ee:ff") != "aa:bb:cc:dd:ee:ff" {
		t.Fatal("macKey must leave a lower-case MAC unchanged")
	}
}

func TestUpdateNetworkEventsWithoutDatabase(t *testing.T) {
	// No database: roles resolve to "" and the lookup must still run (and not
	// panic) so that MAC/implicit policies keep applying.
	StorePolicyLookup(&PolicyLookup{}) // no pfconfig in unit tests
	ne := &NetworkEvent{
		SourceInventoryItem: &InventoryItem{ExternalIDS: []string{"AA:BB:CC:DD:EE:01"}},
		DestInventoryitem:   &InventoryItem{ExternalIDS: []string{"aa:bb:cc:dd:ee:02"}},
	}
	UpdateNetworkEvents(context.Background(), nil, []*NetworkEvent{ne})
	if ne.EnforcementInfo != nil {
		t.Fatalf("no policies loaded: expected no enforcement info, got %+v", ne.EnforcementInfo)
	}
}

// TestApplyEnforcementOrder covers the order applyEnforcement checks
// policies in: implicit first (when the event has a source MAC), then MAC,
// then role. When a node-role chunk query failed (rolesComplete false),
// implicit and MAC policies still apply but role-based policies do not, since
// the role that would select them may simply be missing from the map.
func TestApplyEnforcementOrder(t *testing.T) {
	policy := func(ruleID, acl string) Policy {
		return Policy{
			EnforcementInfo: []EnforcementInfo{{RuleID: ruleID, Verdict: "allow"}},
			Acls:            []string{acl},
		}
	}
	const (
		macSrc  = "aa:bb:cc:dd:ee:01" // has MAC policies
		macRole = "aa:bb:cc:dd:ee:02" // has the IoT role only
		macNone = "aa:bb:cc:dd:ee:03" // has neither
	)
	lookup := &PolicyLookup{
		ByRoles:        map[string][]Policy{"IoT": {policy("role", "permit tcp any any")}},
		NodesPolicies:  map[string][]Policy{macSrc: {policy("mac", "permit tcp any any")}},
		ImplictPolices: []Policy{policy("implicit", "permit udp any any eq 53")},
	}
	lookup.UpdateMatchers()
	roles := map[string]string{macRole: "IoT"}

	event := func(srcMac string, proto IpProtocol, port int) *NetworkEvent {
		ne := &NetworkEvent{
			SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
			DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 2}),
			IpProtocol: proto,
			DestPort:   port,
		}
		if srcMac != "" {
			ne.SourceInventoryItem = &InventoryItem{ExternalIDS: []string{srcMac}}
		}
		return ne
	}

	tests := []struct {
		name          string
		srcMac        string
		proto         IpProtocol
		port          int
		rolesComplete bool
		want          string // RuleID, "" for no enforcement info
	}{
		{"implicit beats MAC policies", macSrc, IpProtocolUdp, 53, true, "implicit"},
		{"implicit beats role policies", macRole, IpProtocolUdp, 53, true, "implicit"},
		{"implicit applies without MAC or role policies", macNone, IpProtocolUdp, 53, true, "implicit"},
		{"no implicit without a source MAC", "", IpProtocolUdp, 53, true, ""},
		{"MAC policies when implicit does not match", macSrc, IpProtocolTcp, 80, true, "mac"},
		{"role policies when implicit does not match", macRole, IpProtocolTcp, 80, true, "role"},
		{"incomplete roles: implicit still applies", macRole, IpProtocolUdp, 53, false, "implicit"},
		{"incomplete roles: MAC policies still apply", macSrc, IpProtocolTcp, 80, false, "mac"},
		{"incomplete roles: role policies are skipped", macRole, IpProtocolTcp, 80, false, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ne := event(tt.srcMac, tt.proto, tt.port)
			r := roles
			if !tt.rolesComplete {
				r = map[string]string{}
			}
			applyEnforcement(lookup, []*NetworkEvent{ne}, r, tt.rolesComplete)
			got := ""
			if ne.EnforcementInfo != nil {
				got = ne.EnforcementInfo.RuleID
			}
			if got != tt.want {
				t.Fatalf("applyEnforcement: got rule %q, want %q", got, tt.want)
			}
		})
	}
}

// TestLookupWithRolesLevels checks the MAC then role order of LookupWithRoles,
// and that MAC policies are authoritative per side: when a node's MAC has
// policies but none match the event, that node's role policies are not
// checked, while the other node's role policies still are.
func TestLookupWithRolesLevels(t *testing.T) {
	policy := func(ruleID, acl string) Policy {
		return Policy{
			EnforcementInfo: []EnforcementInfo{{RuleID: ruleID, Verdict: "allow"}},
			Acls:            []string{acl},
		}
	}
	const (
		matching    = "permit tcp any any"
		notMatching = "permit udp any any"
	)
	lookup := &PolicyLookup{
		ByRoles: map[string][]Policy{
			"match":   {policy("role-match", matching)},
			"match2":  {policy("role-match2", matching)},
			"nomatch": {policy("role-nomatch", notMatching)},
		},
		NodesPolicies: map[string][]Policy{
			"aa:bb:cc:dd:ee:01": {policy("mac-match", matching)},
			"aa:bb:cc:dd:ee:02": {policy("mac-nomatch", notMatching)},
			"aa:bb:cc:dd:ee:04": {policy("mac-match2", matching)},
			"aa:bb:cc:dd:ee:05": {},
		},
		// LookupWithRoles must ignore implicit policies.
		ImplictPolices: []Policy{policy("implicit", matching)},
	}
	lookup.UpdateMatchers()

	const (
		macMatch   = "aa:bb:cc:dd:ee:01"
		macNoMatch = "aa:bb:cc:dd:ee:02"
		macNone    = "aa:bb:cc:dd:ee:03"
		macMatch2  = "aa:bb:cc:dd:ee:04"
		macEmpty   = "aa:bb:cc:dd:ee:05" // empty policy list
	)
	tests := []struct {
		name                             string
		srcMac, srcRole, dstMac, dstRole string
		want                             string // RuleID, "" for no enforcement info
	}{
		{"src MAC match wins over roles", macMatch, "match", macNone, "match", "mac-match"},
		{"src MAC checked before dst MAC", macMatch, "", macMatch2, "", "mac-match"},
		{"dst MAC match when src MAC has none", macNone, "match", macMatch, "match", "mac-match"},
		{"dst MAC match after src MAC no match", macNoMatch, "match", macMatch, "match", "mac-match"},
		{"src MAC no match skips src role", macNoMatch, "match", macNone, "", ""},
		{"src MAC no match still checks dst role", macNoMatch, "match", macNone, "match2", "role-match2"},
		{"dst MAC no match skips dst role", macNone, "", macNoMatch, "match", ""},
		{"dst MAC no match still checks src role", macNone, "match", macNoMatch, "match2", "role-match"},
		{"both MACs no match skip both roles", macNoMatch, "match", macNoMatch, "match2", ""},
		{"src role match without MAC policies", macNone, "match", macNone, "", "role-match"},
		{"empty src MAC policy list does not stop roles", macEmpty, "match", macNone, "", "role-match"},
		{"empty dst MAC policy list does not stop roles", macNone, "match", macEmpty, "", "role-match"},
		{"src role checked before dst role", macNone, "match", macNone, "match2", "role-match"},
		{"dst role match when src role has none", macNone, "", macNone, "match", "role-match"},
		{"dst role match after src role no match", macNone, "nomatch", macNone, "match", "role-match"},
		{"role no match gives no enforcement", macNone, "nomatch", macNone, "nomatch", ""},
		{"no MAC or role policies gives no enforcement", macNone, "", macNone, "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ne := &NetworkEvent{
				SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
				DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 2}),
				IpProtocol: IpProtocolTcp,
			}
			ei := lookup.LookupWithRoles(ne, tt.srcMac, tt.srcRole, tt.dstMac, tt.dstRole)
			got := ""
			if ei != nil {
				got = ei.RuleID
			}
			if got != tt.want {
				t.Fatalf("LookupWithRoles: got rule %q, want %q", got, tt.want)
			}
		})
	}
}

// TestLookupByMacIgnoresCase checks that MAC policies are found whatever the
// case of the event MAC or of the policy map key: MACs filled in from ip4log
// keep the case their writer used, and a missed MAC policy would let the role
// policies of that node apply instead.
func TestLookupByMacIgnoresCase(t *testing.T) {
	policy := func(ruleID string) Policy {
		return Policy{
			EnforcementInfo: []EnforcementInfo{{RuleID: ruleID, Verdict: "allow"}},
			Acls:            []string{"permit tcp any any"},
		}
	}
	lookup := &PolicyLookup{
		ByRoles: map[string][]Policy{"IoT": {policy("role")}},
		NodesPolicies: map[string][]Policy{
			"aa:bb:cc:dd:ee:01": {policy("lower-key")},
			"AA:BB:CC:DD:EE:02": {policy("upper-key")},
		},
	}
	lookup.UpdateMatchers()
	ne := &NetworkEvent{
		SourceIp:   netip.AddrFrom4([4]byte{10, 0, 0, 1}),
		DestIp:     netip.AddrFrom4([4]byte{10, 0, 0, 2}),
		IpProtocol: IpProtocolTcp,
	}

	tests := []struct {
		mac, want string
	}{
		{"aa:bb:cc:dd:ee:01", "lower-key"},
		{"AA:BB:CC:DD:EE:01", "lower-key"},
		{"aa:bb:cc:dd:ee:02", "upper-key"},
		{"Aa:Bb:Cc:Dd:Ee:02", "upper-key"},
	}
	for _, tt := range tests {
		ei, found := lookup.LookupByMac(tt.mac, ne)
		if !found || ei == nil || ei.RuleID != tt.want {
			t.Fatalf("LookupByMac(%q): got %+v found=%v, want rule %q", tt.mac, ei, found, tt.want)
		}
		if ei := lookup.LookupWithRoles(ne, tt.mac, "IoT", "", ""); ei == nil || ei.RuleID != tt.want {
			t.Fatalf("LookupWithRoles(%q): got %+v, want MAC rule %q over the role policy", tt.mac, ei, tt.want)
		}
	}
}

// TestLookupDestMacIgnoresCase checks that a "#permit ... host <mac>" line of
// a node's MAC policy matches whatever the case of the destination MAC in the
// inventory: MAC policies are authoritative, so a miss here also skips the
// node's role policies.
func TestLookupDestMacIgnoresCase(t *testing.T) {
	lookup := &PolicyLookup{
		ByRoles: map[string][]Policy{"IoT": {{
			EnforcementInfo: []EnforcementInfo{{RuleID: "role", Verdict: "block"}},
			Acls:            []string{"permit udp any any eq 19"},
		}}},
		NodesPolicies: map[string][]Policy{
			"aa:bb:cc:dd:ee:01": {{
				EnforcementInfo: []EnforcementInfo{{RuleID: "bypass", Verdict: "allow"}},
				Acls:            []string{"#permit udp any host aa:bb:cc:dd:ee:02 eq 19"},
			}},
		},
	}
	lookup.UpdateMatchers()

	for _, dstMac := range []string{"aa:bb:cc:dd:ee:02", "AA:BB:CC:DD:EE:02"} {
		ne := &NetworkEvent{
			DestPort:          19,
			SourceIp:          netip.AddrFrom4([4]byte{10, 0, 0, 1}),
			DestIp:            netip.AddrFrom4([4]byte{10, 0, 0, 2}),
			IpProtocol:        IpProtocolUdp,
			DestInventoryitem: &InventoryItem{ExternalIDS: []string{dstMac}},
		}
		if ei := lookup.LookupWithRoles(ne, "aa:bb:cc:dd:ee:01", "IoT", dstMac, ""); ei == nil || ei.RuleID != "bypass" {
			t.Fatalf("LookupWithRoles(dst %q): got %+v, want the bypass rule", dstMac, ei)
		}
	}
}

// TestUpdateMatchersMergesMacKeysByCase checks that policy map keys that only
// differ by case end up under one key, their policies appended in sorted key
// order so the merge is deterministic.
func TestUpdateMatchersMergesMacKeysByCase(t *testing.T) {
	policy := func(ruleID string) Policy {
		return Policy{
			EnforcementInfo: []EnforcementInfo{{RuleID: ruleID, Verdict: "allow"}},
			Acls:            []string{"permit tcp any any"},
		}
	}
	lookup := &PolicyLookup{
		NodesPolicies: map[string][]Policy{
			"aa:bb:cc:dd:ee:01": {policy("lower")},
			"AA:BB:CC:DD:EE:01": {policy("upper")},
		},
	}
	lookup.UpdateMatchers()
	if len(lookup.NodesPolicies) != 1 {
		t.Fatalf("expected one normalized key, got %v", lookup.NodesPolicies)
	}
	got := lookup.NodesPolicies["aa:bb:cc:dd:ee:01"]
	if len(got) != 2 || got[0].EnforcementInfo[0].RuleID != "upper" || got[1].EnforcementInfo[0].RuleID != "lower" {
		t.Fatalf("unexpected merged policies: %+v", got)
	}
}
