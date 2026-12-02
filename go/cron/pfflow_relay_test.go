package maint

// The datagrams pfudpproxy forwards with the exporter's address (flowrelay),
// through a real receiver socket.

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/inverse-inc/packetfence/go/common/flowrelay"
)

func startTestReceiver(t *testing.T) (*flowReceiver, *net.UDPAddr, chan *PfFlows) {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()

	got := make(chan *PfFlows, 100)
	addr := "127.0.0.1:" + strconv.Itoa(port)
	r, err := newFlowReceiver(nil, []string{addr}, func(p *PfFlows) bool { got <- p; return true })
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	if r.start(ctx) != 1 {
		cancel()
		t.Fatalf("receiver not started on %s", addr)
	}
	t.Cleanup(func() { cancel(); r.stop() })
	return r, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port}, got
}

func receive(t *testing.T, got chan *PfFlows) *PfFlows {
	t.Helper()
	select {
	case p := <-got:
		return p
	case <-time.After(3 * time.Second):
		t.Fatal("nothing received")
		return nil
	}
}

func sendRelayed(t *testing.T, to *net.UDPAddr, exporter string, datagram []byte) {
	t.Helper()
	b, err := flowrelay.Wrap(nil, netip.MustParseAddrPort(exporter), datagram)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.DialUDP("udp", nil, to)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(b); err != nil {
		t.Fatal(err)
	}
}

func TestReceiverRelayedFromTrustedProxy(t *testing.T) {
	r, addr, got := startTestReceiver(t)
	r.setRelays([]netip.Addr{netip.MustParseAddr("127.0.0.1")}) // the "member" running pfudpproxy

	tmpl := set(0, templateBody(256, testTemplate))
	// exporter A: template + data
	sendRelayed(t, addr, "192.0.2.1:2055", netflowV9Datagram(7, 2, tmpl, set(256, dataBody(recordHTTPS))))
	p := receive(t, got)
	if p.Header.AgentAddr != netip.MustParseAddr("192.0.2.1") || p.Flows == nil || len(*p.Flows) != 1 {
		t.Fatalf("exporter A: header %+v flows %+v", p.Header, p.Flows)
	}
	checkRecord(t, "exporter A", (*p.Flows)[0], recordHTTPS)

	// exporter B, same source ID and template ID, no template sent: its
	// datagram must not be decoded with A's template
	sendRelayed(t, addr, "192.0.2.2:2055", netflowV9Datagram(7, 1, set(256, dataBody(recordDNS))))
	// then a datagram of A again, to know B's was processed
	sendRelayed(t, addr, "192.0.2.1:2055", netflowV9Datagram(7, 1, set(256, dataBody(recordDNS))))
	for {
		p = receive(t, got)
		if p.Header.AgentAddr == netip.MustParseAddr("192.0.2.1") {
			break
		}

		// B: no template of its own yet, a decoding error and no flow
		if p.Header.AgentAddr != netip.MustParseAddr("192.0.2.2") || p.Errors != 1 || (p.Flows != nil && len(*p.Flows) != 0) {
			t.Fatalf("exporter B's data was decoded with exporter A's template: %+v %+v", p.Header, p.Flows)
		}
	}
}

func TestReceiverRejectsRelayedFromUntrusted(t *testing.T) {
	_, addr, got := startTestReceiver(t) // no relay: not in a cluster
	sendRelayed(t, addr, "192.0.2.1:2055", netflowV5Datagram())
	p := receive(t, got)
	if p.Errors != 1 || p.Flows == nil || len(*p.Flows) != 0 {
		t.Fatalf("want one decoding error, got %+v %+v", p.Header, p.Flows)
	}
	if p.Header.AgentAddr != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("the error is counted for the sender %s, not the claimed exporter", p.Header.AgentAddr)
	}
}

func TestRelayAddresses(t *testing.T) {
	got := relayAddresses([]string{"10.0.0.11", " 10.0.0.12", "bogus", "10.0.0.11"},
		map[netip.Addr]bool{netip.MustParseAddr("10.0.0.10"): true},
		[]netip.Addr{netip.MustParseAddr("::ffff:10.0.0.11"), netip.MustParseAddr("127.0.0.1")})
	want := map[string]bool{"10.0.0.11": true, "10.0.0.12": true, "10.0.0.10": true, "127.0.0.1": true}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for _, a := range got {
		if !want[a.String()] {
			t.Errorf("unexpected %s in %v", a, got)
		}
	}
}
