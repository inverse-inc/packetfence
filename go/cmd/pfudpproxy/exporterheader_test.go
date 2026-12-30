package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestAppendExporterHeader(t *testing.T) {
	// The exact bytes of the PROXY v2 specification, since the collector
	// parses them with its own code.
	for _, tt := range []struct {
		name     string
		src, dst string
		want     string
	}{
		{
			"IPv4", "192.0.2.10:40000", "192.0.2.1:4739",
			"0d0a0d0a000d0a515549540a" + "21" + "12" + "000c" + "c000020a" + "c0000201" + "9c40" + "1283",
		},
		{
			"IPv6", "[2001:db8::10]:40000", "[2001:db8::1]:2055",
			"0d0a0d0a000d0a515549540a" + "21" + "22" + "0024" +
				"20010db8000000000000000000000010" + "20010db8000000000000000000000001" + "9c40" + "0807",
		},
		{
			"IPv4 mapped source", "[::ffff:192.0.2.10]:40000", "192.0.2.1:4739",
			"0d0a0d0a000d0a515549540a" + "21" + "12" + "000c" + "c000020a" + "c0000201" + "9c40" + "1283",
		},
	} {
		got, ok := appendExporterHeader(nil, netip.MustParseAddrPort(tt.src), netip.MustParseAddrPort(tt.dst))
		if !ok {
			t.Errorf("%s: no header", tt.name)
			continue
		}

		if hex.EncodeToString(got) != tt.want {
			t.Errorf("%s:\n got %x\nwant %s", tt.name, got, tt.want)
		}

		if len(got) > maxExporterHeaderSize {
			t.Errorf("%s: header of %d bytes, more than maxExporterHeaderSize", tt.name, len(got))
		}
	}

	prefix := []byte("kept")
	if got, ok := appendExporterHeader(prefix, netip.MustParseAddrPort("192.0.2.10:1"), netip.MustParseAddrPort("[2001:db8::1]:2")); ok || !bytes.Equal(got, prefix) {
		t.Errorf("addresses of different families: got %x, %v; want the buffer unchanged and false", got, ok)
	}

	if _, ok := appendExporterHeader(nil, netip.AddrPort{}, netip.MustParseAddrPort("192.0.2.1:2")); ok {
		t.Error("an invalid source address must not produce a header")
	}
}

func TestPortCarriesExporter(t *testing.T) {
	for port, want := range map[int]bool{PortSFlow: true, PortNetFlow: false, PortIPFIX: false} {
		if got := portCarriesExporter(port); got != want {
			t.Errorf("portCarriesExporter(%d) = %v, want %v", port, got, want)
		}
	}
}

// forwardTo runs forwardPacket toward a local UDP socket standing in for the
// collector of a backend, and returns the datagram that socket received.
func forwardTo(t *testing.T, vip string, exporterHeader bool, payload []byte, src *net.UDPAddr) []byte {
	t.Helper()
	collector, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer collector.Close()

	port := collector.LocalAddr().(*net.UDPAddr).Port
	lb := NewLoadBalancer([]*Backend{{Host: "node1", ManagementIP: "127.0.0.1", Healthy: true, ExporterHeader: exporterHeader}})
	p := NewUDPProxy(&ProxyConfig{VIPAddress: vip, Ports: []int{port}}, lb)
	fwd, err := net.ListenUDP("udp", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.Close()
	p.fwdConn = fwd

	p.forwardPacket(context.Background(), payload, src, vip, port)

	buf := make([]byte, MaxUDPPacketSize+maxExporterHeaderSize)
	collector.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := collector.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("nothing forwarded: %v", err)
	}

	return buf[:n]
}

func TestForwardPacket_ExporterHeader(t *testing.T) {
	payload := []byte{0x00, 0x05, 0x00, 0x01, 0xde, 0xad}
	src := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 40000}

	// The collector did not say it accepts the header: unchanged datagram.
	if got := forwardTo(t, "192.0.2.1", false, payload, src); !bytes.Equal(got, payload) {
		t.Errorf("backend without the capability: forwarded %x, want the datagram unchanged", got)
	}

	// It did: the header naming the exporter, then the datagram.
	got := forwardTo(t, "192.0.2.1", true, payload, src)
	if len(got) != 28+len(payload) || !bytes.Equal(got[:12], proxyV2Signature[:]) {
		t.Fatalf("backend with the capability: forwarded %x, want a 28 byte header then the datagram", got)
	}

	if !bytes.Equal(got[16:20], []byte{192, 0, 2, 10}) || !bytes.Equal(got[20:24], []byte{192, 0, 2, 1}) {
		t.Errorf("header addresses %x, want the exporter 192.0.2.10 then the virtual IP 192.0.2.1", got[16:24])
	}

	if !bytes.Equal(got[28:], payload) {
		t.Errorf("datagram after the header: %x, want %x", got[28:], payload)
	}

	// No header can be built (the virtual IP is IPv6, the exporter IPv4):
	// the datagram must still be forwarded, unchanged.
	if got := forwardTo(t, "2001:db8::1", true, payload, src); !bytes.Equal(got, payload) {
		t.Errorf("virtual IP of another family: forwarded %x, want the datagram unchanged", got)
	}

	// Two datagrams in a row must not share bytes through the buffer pool.
	second := []byte{0x00, 0x0a}
	if got := forwardTo(t, "192.0.2.1", true, second, src); !bytes.Equal(got[28:], second) {
		t.Errorf("second datagram: %x after the header, want %x", got[28:], second)
	}

	// A datagram too large to carry the header without exceeding the UDP
	// payload limit must be forwarded unchanged rather than dropped. At the
	// maximum send payload the plain datagram still goes through, but framing
	// it would overflow.
	oversized := make([]byte, maxUDPSendPayload)
	for i := range oversized {
		oversized[i] = byte(i)
	}
	if got := forwardTo(t, "192.0.2.1", true, oversized, src); !bytes.Equal(got, oversized) {
		t.Errorf("oversized datagram: forwarded %d bytes, want the %d byte datagram unchanged", len(got), len(oversized))
	}
}

func TestCheckBackend_ExporterHeaderCapability(t *testing.T) {
	capability := ""
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if capability != "" {
			w.Header().Set(exporterHeaderCapability, capability)
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	hc, lb := setupSingleBackend(t, server, http.StatusNotFound)
	check := func() bool {
		hc.checkBackend(context.Background(), lb.GetAllBackends()[0])
		return lb.GetAllBackends()[0].ExporterHeader
	}

	if check() {
		t.Error("a collector that does not advertise the capability must not get the header")
	}

	capability = exporterHeaderCapabilityValue
	if !check() {
		t.Error("the capability advertised by the collector was not recorded")
	}

	capability = "some-other-format"
	if check() {
		t.Error("an unknown capability value must not be taken as accepting the header")
	}
}

func TestUpdateBackends_PreservesExporterHeader(t *testing.T) {
	lb := NewLoadBalancer([]*Backend{
		{Host: "node1", ManagementIP: "10.0.0.1", Healthy: true},
		{Host: "node2", ManagementIP: "10.0.0.2", Healthy: true},
	})
	lb.SetExporterHeader("node1", true)
	lb.SetExporterHeader("unknown", true)
	lb.UpdateBackends([]*Backend{
		{Host: "node2", ManagementIP: "10.0.0.2"},
		{Host: "node1", ManagementIP: "10.0.0.1"},
		{Host: "node3", ManagementIP: "10.0.0.3"},
	})

	want := map[string]bool{"node1": true, "node2": false, "node3": false}
	for _, b := range lb.GetAllBackends() {
		if b.ExporterHeader != want[b.Host] {
			t.Errorf("%s: ExporterHeader %v, want %v", b.Host, b.ExporterHeader, want[b.Host])
		}
	}
}
