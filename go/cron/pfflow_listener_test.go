package maint

import (
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"testing"
	"time"
)

// An sFlow v5 datagram of Fabric Engine 9.4.0.0 (VOSS lab, agent 172.16.100.2,
// sequence 11016): 1 flow sample (an ICMP echo request of 02:b7:52:77:05:67,
// 172.16.2.197 -> 172.16.2.10, sampling rate 1024) and 5 counter samples.
const vossSFlowDatagram = "" +
	"0000000500000001ac1064020000000000002b0800490f200000000600000001000000b400000057020003e800000400" +
	"00015c0000000000000000060000000300000002000003e9000000100000000000000000000000020000000000000001" +
	"00000074000000010000006600000004000000620cfe0002000002b752770567080045000054aeb8400040012f01ac10" +
	"02c5ac10020a0800ef89241e05f51e010f6b00000000e7230b0000000000101112131415161718191a1b1c1d1e1f2021" +
	"22232425262728292a2b2c2d2e2f3031323334353637000000000002000000d0000001df000000860000000400000002" +
	"000000340000000000000000ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff" +
	"ffffffffffffffff000003ec0000000c00000000000000030000208e000003ed0000000c000000067665746834310000" +
	"0000000100000058000000860000000600000002540be400000000010000000300000000000088200000009000000000" +
	"ffffffff0000000000000000ffffffff00000000000001be00000005ffffffffffffffff000000000000000000000000" +
	"00000002000000d0000001df0000007c0000000400000002000000340000000000000000ffffffffffffffffffffffff" +
	"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff000003ec0000000c0000000000000003" +
	"00001b7b000003ed0000000c00000006706f72743335000000000001000000580000007c000000060000000005f5e100" +
	"000000000000000000000000000000000000000000000000ffffffff0000000000000000ffffffff0000000000000000" +
	"00000000ffffffffffffffff00000000000000000000000000000002000000d0000001df0000007b0000000400000002" +
	"000000340000000000000000ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff" +
	"ffffffffffffffff000003ec0000000c000000000000000300001b7a000003ed0000000c00000006706f727433340000" +
	"00000001000000580000007b000000060000000005f5e100000000000000000000000000000000000000000000000000" +
	"ffffffff0000000000000000ffffffff000000000000000000000000ffffffffffffffff000000000000000000000000" +
	"00000002000000d0000001df0000007a0000000400000002000000340000000000000000ffffffffffffffffffffffff" +
	"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff000003ec0000000c0000000000000003" +
	"00001b79000003ed0000000c00000006706f72743333000000000001000000580000007a000000060000000005f5e100" +
	"000000000000000000000000000000000000000000000000ffffffff0000000000000000ffffffff0000000000000000" +
	"00000000ffffffffffffffff00000000000000000000000000000002000000d0000001df000000700000000400000002" +
	"000000340000000000000000ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff" +
	"ffffffffffffffff000003ec0000000c000000000000000300001b6f000003ed0000000c00000006706f727432330000" +
	"000000010000005800000070000000060000000005f5e100000000000000000300000000000000000000000000000000" +
	"ffffffff0000000000000000ffffffff000000000000000000000000ffffffffffffffff000000000000000000000000"

func testReceiver(t *testing.T) *flowReceiver {
	t.Helper()
	r, err := newFlowReceiver(nil, nil, func(*PfFlows) bool { return true })
	if err != nil {
		t.Fatalf("newFlowReceiver: %v", err)
	}

	r.now = func() time.Time { return time.Unix(1796145400, 0) }
	return r
}

func TestFlowReceiverDecodesVossSFlow(t *testing.T) {
	payload, err := hex.DecodeString(vossSFlowDatagram)
	if err != nil {
		t.Fatal(err)
	}

	r := testReceiver(t)
	flows, err := r.decode(flowListenerSFlow, payload, netip.MustParseAddrPort("172.16.100.2:50000"))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	if flows == nil || flows.Flows == nil || len(*flows.Flows) != 1 {
		t.Fatalf("want 1 flow (the flow sample; the counter samples carry none), got %+v", flows)
	}

	h := flows.Header
	if h.AgentAddr != netip.MustParseAddr("172.16.100.2") || h.FlowType != flowTypeSFlow || h.FlowSeq != 11016 {
		t.Errorf("header: agent %s, type %d, seq %d", h.AgentAddr, h.FlowType, h.FlowSeq)
	}

	if flows.Source != FlowSourceListener {
		t.Errorf("source %q, want %q", flows.Source, FlowSourceListener)
	}

	f := (*flows.Flows)[0]
	want := PfFlow{SrcIp: netip.MustParseAddr("172.16.2.197"), DstIp: netip.MustParseAddr("172.16.2.10"),
		SrcMac: "02:b7:52:77:05:67", DstMac: "0c:fe:00:02:00:00", Proto: 1}
	if f.SrcIp != want.SrcIp || f.DstIp != want.DstIp || f.SrcMac != want.SrcMac || f.DstMac != want.DstMac || f.Proto != want.Proto {
		t.Errorf("flow %+v, want the addresses of %+v", f, want)
	}

	if f.SamplingRate != 1024 || !f.HasIcmpType || f.IcmpType != icmpEchoRequest {
		t.Errorf("sampling rate %d, ICMP type %d (known: %v): want 1024, an echo request", f.SamplingRate, f.IcmpType, f.HasIcmpType)
	}

	if c, ok := normalizeFlow(&f); !ok || c.clientMac != "02:b7:52:77:05:67" || c.serverIP != "172.16.2.10" {
		t.Errorf("stored as %+v: the client pings pf1", c)
	}

	if f.StartTime != 1796145400 || f.EndTime != 1796145400 {
		t.Errorf("sFlow samples are timed at reception: start %d, end %d", f.StartTime, f.EndTime)
	}

	// what the aggregator makes of it: an event with the source MAC, no ip4log needed
	ne := f.ToNetworkEvent()
	if ne == nil || inventoryMac(ne.SourceInventoryItem) != "02:b7:52:77:05:67" || ne.IpProtocol != IpProtocolIcmp {
		t.Errorf("network event %+v", ne)
	}
}

// netflowV5Datagram builds a NetFlow v5 datagram with one TCP record.
func netflowV5Datagram() []byte {
	b := make([]byte, 24+48)
	binary.BigEndian.PutUint16(b[0:], 5)          // version
	binary.BigEndian.PutUint16(b[2:], 1)          // count
	binary.BigEndian.PutUint32(b[4:], 1000)       // sys uptime (ms)
	binary.BigEndian.PutUint32(b[8:], 1796145400) // unix secs
	binary.BigEndian.PutUint32(b[16:], 42)        // flow sequence
	r := b[24:]
	copy(r[0:4], []byte{10, 0, 0, 5})     // src
	copy(r[4:8], []byte{192, 0, 2, 80})   // dst
	binary.BigEndian.PutUint16(r[12:], 3) // input ifIndex
	binary.BigEndian.PutUint32(r[16:], 4) // packets
	binary.BigEndian.PutUint32(r[20:], 240)
	binary.BigEndian.PutUint32(r[24:], 500) // first
	binary.BigEndian.PutUint32(r[28:], 900) // last
	binary.BigEndian.PutUint16(r[32:], 51000)
	binary.BigEndian.PutUint16(r[34:], 443)
	r[37] = 0x12 // tcp flags
	r[38] = 6    // TCP
	return b
}

func TestFlowReceiverDecodesNetFlowV5(t *testing.T) {
	r := testReceiver(t)
	flows, err := r.decode(flowListenerNetFlow, netflowV5Datagram(), netip.MustParseAddrPort("192.0.2.1:2055"))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	if flows == nil || len(*flows.Flows) != 1 {
		t.Fatalf("want 1 flow, got %+v", flows)
	}

	if flows.Header.FlowType != flowTypeNetFlowV5 || flows.Header.AgentAddr != netip.MustParseAddr("192.0.2.1") {
		t.Errorf("header %+v: the exporter is the UDP source", flows.Header)
	}

	f := (*flows.Flows)[0]
	if f.SrcIp != netip.MustParseAddr("10.0.0.5") || f.DstIp != netip.MustParseAddr("192.0.2.80") ||
		f.SrcPort != 51000 || f.DstPort != 443 || f.Proto != 6 || f.PacketCount != 4 || f.SrcMac != "" {
		t.Errorf("flow %+v", f)
	}
}

func TestFlowReceiverRejectsGarbage(t *testing.T) {
	r := testReceiver(t)
	for kind, payload := range map[string][]byte{
		flowListenerSFlow:   {0, 0, 0, 4, 1, 2},
		flowListenerNetFlow: {0, 7, 0, 0},
	} {
		if _, err := r.decode(kind, payload, netip.MustParseAddrPort("192.0.2.1:9")); err == nil {
			t.Errorf("%s: garbage decoded without an error", kind)
		}
	}
}

func TestDecodeErrorFlows(t *testing.T) {
	from := netip.MustParseAddr("192.0.2.1")
	for _, tc := range []struct {
		kind    string
		payload []byte
		want    uint16
	}{
		{flowListenerSFlow, []byte{0, 0, 0, 4}, flowTypeSFlow},
		{flowListenerNetFlow, []byte{0, 9, 1}, flowTypeNetFlowV9},
		{flowListenerNetFlow, []byte{0, 7}, 0},
	} {
		p := decodeErrorFlows(tc.kind, tc.payload, from)
		if p.Errors != 1 || p.Flows == nil || len(*p.Flows) != 0 || p.Header.AgentAddr != from || p.Header.FlowType != tc.want || p.Source != FlowSourceListener {
			t.Errorf("%s %v: %+v", tc.kind, tc.payload, p)
		}
	}
}

func TestParseListenAddresses(t *testing.T) {
	for _, tc := range []struct {
		in   interface{}
		want []string
		err  bool
	}{
		{nil, nil, false},
		{"", nil, false},
		{"0.0.0.0:6344, 172.16.100.10:2056", []string{"0.0.0.0:6344", "172.16.100.10:2056"}, false},
		{[]interface{}{"[::]:6344", " "}, []string{"[::]:6344"}, false},
		{"6344", nil, true},
		{"host:6344", nil, true},
	} {
		got, err := parseListenAddresses(tc.in)
		if (err != nil) != tc.err {
			t.Errorf("%v: error %v, want error %v", tc.in, err, tc.err)
			continue
		}

		if len(got) != len(tc.want) {
			t.Errorf("%v: got %v, want %v", tc.in, got, tc.want)
			continue
		}

		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%v: got %v, want %v", tc.in, got, tc.want)
			}
		}
	}
}

func TestFormatMac(t *testing.T) {
	if got := formatMac(0x02b752770567); got != "02:b7:52:77:05:67" {
		t.Errorf("formatMac: %s", got)
	}

	if got := formatMac(0); got != "" {
		t.Errorf("formatMac(0): %q", got)
	}
}
