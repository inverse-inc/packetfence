package main

// The receiver's ports end to end, with real sockets: the VIP on 127.0.0.1,
// two members on 127.0.0.2 and 127.0.0.3 (the whole 127/8 is local on Linux),
// each with a UDP "receiver" and a TCP health port.

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/inverse-inc/packetfence/go/common/flowrelay"
)

type testMember struct {
	ip     string
	udp    *net.UDPConn
	health net.Listener
	got    chan string // the source address of each datagram received
}

func freePort(t *testing.T, network string) int {
	t.Helper()
	switch network {
	case "udp":
		c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		return c.LocalAddr().(*net.UDPAddr).Port
	default:
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
}

func startMember(t *testing.T, ip string, udpPort, healthPort int) *testMember {
	t.Helper()
	m := &testMember{ip: ip, got: make(chan string, 100)}
	var err error
	m.udp, err = net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(ip), Port: udpPort})
	if err != nil {
		t.Skipf("cannot bind %s (needs the 127/8 loopback): %s", ip, err)
	}

	t.Cleanup(func() { m.udp.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, src, err := m.udp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			// what pfflow_receiver would see as the exporter
			if exporter, _, err := flowrelay.Unwrap(buf[:n]); err == nil {
				m.got <- "relayed " + exporter.String()
			} else {
				m.got <- "direct " + src.String()
			}
		}
	}()

	m.startHealth(t, healthPort)
	return m
}

func (m *testMember) startHealth(t *testing.T, port int) {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort(m.ip, strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}

	m.health = l
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
}

// sendUntil sends datagrams to the VIP until one arrives at want (and not
// elsewhere after the switch), returns the source address seen there.
func sendUntil(t *testing.T, sender *net.UDPConn, vip *net.UDPAddr, want *testMember, others []*testMember, within time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if _, err := sender.WriteToUDP([]byte("flow"), vip); err != nil {
			t.Fatal(err)
		}

		select {
		case src := <-want.got:
			for _, o := range others {
				for len(o.got) > 0 {
					<-o.got
				}
			}
			return src
		case <-time.After(50 * time.Millisecond):
		}
	}

	t.Fatalf("no datagram reached %s within %s", want.ip, within)
	return ""
}

func TestReceiverPortsFailoverEndToEnd(t *testing.T) {
	port := freePort(t, "udp")
	healthPort := freePort(t, "tcp")
	m1 := startMember(t, "127.0.0.2", port, healthPort)
	m2 := startMember(t, "127.0.0.3", port, healthPort)

	config := &ProxyConfig{
		VIPAddress:          "127.0.0.1",
		ReceiverPorts:       []int{port},
		ReceiverHealthPort:  healthPort,
		HealthCheckInterval: 100 * time.Millisecond,
		HealthCheckTimeout:  100 * time.Millisecond,
		Backends: []*Backend{
			{Host: "pf1", ManagementIP: m1.ip, Healthy: true},
			{Host: "pf2", ManagementIP: m2.ip, Healthy: true},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	collectorLB := NewLoadBalancer(config.Backends)
	p := NewUDPProxy(config, collectorLB)
	receiverLB := NewLoadBalancer(copyBackends(config.Backends))
	go NewReceiverHealthChecker(config, receiverLB).Start(ctx)
	p.SetReceiverLoadBalancer(receiverLB)
	p.Start(ctx)
	defer p.Stop(ctx)

	sender, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	vip := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port}

	// 1. both receivers up: the first member gets the flows
	src := sendUntil(t, sender, vip, m1, []*testMember{m2}, 3*time.Second)

	if want := "relayed " + sender.LocalAddr().String(); src != want {
		t.Errorf("seen by the member as %q, want %q", src, want)
	}

	// 2. the receiver of pf1 stops (health port closed): failover to pf2
	m1.health.Close()
	sendUntil(t, sender, vip, m2, []*testMember{m1}, 3*time.Second)

	// the collector's health is untouched by the receiver's checks
	if b := collectorLB.GetPrimary(); b == nil || b.Host != "pf1" {
		t.Errorf("collector primary %+v, want pf1", b)
	}

	// 3. pf1's receiver is back: failback (first healthy member)
	m1.startHealth(t, healthPort)
	sendUntil(t, sender, vip, m1, []*testMember{m2}, 3*time.Second)

	// 4. no receiver at all: dropped, nothing delivered
	m1.health.Close()
	m2.health.Close()
	time.Sleep(400 * time.Millisecond)
	for len(m1.got) > 0 {
		<-m1.got
	}
	for len(m2.got) > 0 {
		<-m2.got
	}
	for i := 0; i < 5; i++ {
		sender.WriteToUDP([]byte("flow"), vip)
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(m1.got) + len(m2.got); n != 0 {
		t.Errorf("%d datagrams delivered without a healthy receiver", n)
	}
}

// The members see each exporter's own address on the receiver's ports
// (flowrelay), the collector's ports are forwarded unchanged.
func TestReceiverPortsSourceAddress(t *testing.T) {
	port := freePort(t, "udp")
	collectorPort := freePort(t, "udp")
	healthPort := freePort(t, "tcp")
	m1 := startMember(t, "127.0.0.2", port, healthPort)
	collector, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.2"), Port: collectorPort})
	if err != nil {
		t.Fatal(err)
	}
	defer collector.Close()

	config := &ProxyConfig{
		VIPAddress: "127.0.0.1", Ports: []int{collectorPort}, ReceiverPorts: []int{port}, ReceiverHealthPort: healthPort,
		HealthCheckInterval: 100 * time.Millisecond, HealthCheckTimeout: 100 * time.Millisecond,
		Backends: []*Backend{{Host: "pf1", ManagementIP: m1.ip, Healthy: true}},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := NewUDPProxy(config, NewLoadBalancer(config.Backends))
	receiverLB := NewLoadBalancer(copyBackends(config.Backends))
	go NewReceiverHealthChecker(config, receiverLB).Start(ctx)
	p.SetReceiverLoadBalancer(receiverLB)
	p.Start(ctx)
	defer p.Stop(ctx)

	vip := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port}
	for _, ip := range []string{"127.0.0.4", "127.0.0.5"} {
		s, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(ip)})
		if err != nil {
			t.Skip(err)
		}
		defer s.Close()
		if got, want := sendUntil(t, s, vip, m1, nil, 3*time.Second), "relayed "+s.LocalAddr().String(); got != want {
			t.Errorf("seen as %q, want %q", got, want)
		}
	}

	// the collector's port: the datagram as sent
	s, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.4")})
	defer s.Close()
	s.WriteToUDP([]byte{0, 0, 0, 5, 1}, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: collectorPort})
	collector.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	n, _, err := collector.ReadFromUDP(buf)
	if err != nil || n != 5 || flowrelay.IsWrapped(buf[:n]) {
		t.Errorf("collector port: %v %x", err, buf[:n])
	}
}
