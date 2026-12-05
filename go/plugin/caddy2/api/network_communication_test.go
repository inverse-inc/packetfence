package api

import (
	"strings"
	"testing"

	"github.com/inverse-inc/packetfence/go/common"
)

func TestColonMac(t *testing.T) {
	for in, want := range map[string]string{
		"02b752770567":      "02:b7:52:77:05:67", // as sent by the admin interface
		"02:B7:52:77:05:67": "02:b7:52:77:05:67",
		"02-b7-52-77-05-67": "02:b7:52:77:05:67",
		"02b7.5277.0567":    "02:b7:52:77:05:67",
		"02b75277056":       "",
		"zzb752770567":      "",
		"":                  "",
	} {
		if got := colonMac(in); got != want {
			t.Errorf("colonMac(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStoredCommunicationsQuery(t *testing.T) {
	q, args := storedCommunicationsQuery([]string{"02:00:00:00:00:01", "02:00:00:00:00:02"})
	if !strings.Contains(q, "WHERE src_mac IN (?, ?) OR dst_mac IN (?, ?)") || len(args) != 4 {
		t.Fatalf("query %s args %v", q, args)
	}
}

func TestProfileExpects(t *testing.T) {
	resolve := func(host string) []string {
		if host == "updates.example.com" {
			return []string{"192.0.2.80", "192.0.2.81"}
		}
		return nil
	}

	entries := []string{"updates.example.com:443", "*:123", "198.51.100.7:*", "bogus"}
	for _, tc := range []struct {
		ip   string
		port int
		want bool
	}{
		{"192.0.2.81", 443, true},    // a resolved name and its port
		{"192.0.2.81", 80, false},    // the name, another port
		{"203.0.113.9", 123, true},   // any host on 123 (NTP)
		{"198.51.100.7", 8080, true}, // any port of an address
		{"203.0.113.9", 443, false},  // nothing allows it
	} {
		if got := profileExpects(entries, tc.ip, tc.port, resolve); got != tc.want {
			t.Errorf("%s:%d: %v, want %v", tc.ip, tc.port, got, tc.want)
		}
	}
}

func newTestMerger(endpoints map[string]common.CollectorEndpointCommunications) *communicationsMerger {
	return &communicationsMerger{
		endpoints: endpoints,
		keys:      map[string]string{"02:b7:52:77:05:67": "02b752770567", "02:fb:71:bd:e5:d7": "02fb71bde5d7"},
		nodes: map[string]nodeInfo{
			"02:b7:52:77:05:67": {deviceType: "Axis Camera", deviceClass: "Video Surveillance"},
			"02:fb:71:bd:e5:d7": {deviceType: "Windows 11", deviceClass: "Windows OS"},
			"0c:fe:00:02:00:00": {deviceType: "Linux OS", deviceClass: "Linux OS"},
		},
		profiles: map[string]profile{
			"Axis Camera": {status: "ok", entries: []string{"*:123", "updates.axis.example:443"}},
			"Windows 11":  {status: "error 403: Insufficient permissions to access this API resource"},
		},
		resolve: func(string) []string { return []string{"192.0.2.80"} },
	}
}

func TestMergeStoredCommunications(t *testing.T) {
	endpoints := map[string]common.CollectorEndpointCommunications{
		// what the collector returned for the camera
		"02b752770567": {AllHostsCache: map[string]map[string]int{"www.example.com": {"tcp:443": 2}}},
	}
	m := newTestMerger(endpoints)
	m.markCollector()

	// the camera opens TCP 443 to its update server (expected) and to 203.0.113.9 (not expected)
	m.add(storedCommunication{srcMac: "02:b7:52:77:05:67", srcIP: "172.16.2.197", dstIP: "192.0.2.80", proto: "tcp", dstPort: 443,
		source: "listener", count: 3, packets: 3072, lastSeen: "2026-12-01 21:44:00"})
	m.add(storedCommunication{srcMac: "02:b7:52:77:05:67", srcIP: "172.16.2.197", dstIP: "203.0.113.9", proto: "tcp", dstPort: 443,
		source: "listener", count: 1})
	// the Windows PC pings the camera: inbound for the camera, outbound (profile refused) for the PC
	m.add(storedCommunication{srcMac: "02:fb:71:bd:e5:d7", dstMac: "02:b7:52:77:05:67", srcIP: "172.16.2.120", dstIP: "172.16.2.197",
		proto: "icmp", dstPort: 0, source: "kafka", count: 1})
	// a device not requested: ignored
	m.add(storedCommunication{srcMac: "02:00:00:00:00:99", srcIP: "10.0.0.1", dstIP: "10.0.0.2", proto: "udp", dstPort: 53, count: 9})

	camera := endpoints["02b752770567"]
	if camera.AllHostsCache["www.example.com"]["tcp:443"] != 2 || camera.AllHostsCache["192.0.2.80"]["tcp:443"] != 3 {
		t.Errorf("counts: %v", camera.AllHostsCache)
	}

	if d := camera.FlowDetails["www.example.com"]["tcp:443"]; d == nil || len(d.Sources) != 1 || d.Sources[0] != "collector" {
		t.Errorf("the collector's own entry: %+v", d)
	}

	update := camera.FlowDetails["192.0.2.80"]["tcp:443"]
	if update == nil || update.Direction != "out" || update.Expected == nil || !*update.Expected || update.Packets != 3072 || update.Sources[0] != "listener" {
		t.Errorf("update server: %+v", update)
	}

	if d := camera.FlowDetails["203.0.113.9"]["tcp:443"]; d == nil || d.Expected == nil || *d.Expected {
		t.Errorf("unexpected destination: %+v", d)
	}

	inbound := camera.FlowDetails["172.16.2.120"]["icmp:0"]
	if inbound == nil || inbound.Direction != "in" || inbound.PeerMac != "02:fb:71:bd:e5:d7" || inbound.PeerDeviceClass != "Windows OS" || inbound.Expected != nil {
		t.Errorf("inbound ping (the profile only judges outbound communications): %+v", inbound)
	}

	pc := endpoints["02fb71bde5d7"].FlowDetails["172.16.2.197"]["icmp:0"]
	if pc == nil || pc.PeerDeviceType != "Axis Camera" || pc.Expected != nil || !strings.Contains(pc.ProfileStatus, "Insufficient permissions") {
		t.Errorf("the PC, whose profile the account can't read: %+v", pc)
	}

	if len(endpoints) != 2 {
		t.Errorf("only the requested devices: %v", endpoints)
	}
}
