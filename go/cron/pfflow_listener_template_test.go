package maint

// NetFlow v9 and IPFIX: template based, the templates are kept per exporter
// (UDP source address) and observation domain.

import (
	"encoding/binary"
	"encoding/hex"
	"net/netip"
	"testing"
)

type templateField struct{ typ, length uint16 }

// src, dst, src port, dst port, protocol, packets, bytes (IANA IE / v9 types)
var testTemplate = []templateField{{8, 4}, {12, 4}, {7, 2}, {11, 2}, {4, 1}, {2, 4}, {1, 4}}

type testRecord struct {
	src, dst        netip.Addr
	sport, dport    uint16
	proto           uint8
	packets, octets uint32
}

func (r testRecord) bytes() []byte {
	b := make([]byte, 0, 21)
	b = append(b, r.src.AsSlice()...)
	b = append(b, r.dst.AsSlice()...)
	b = binary.BigEndian.AppendUint16(b, r.sport)
	b = binary.BigEndian.AppendUint16(b, r.dport)
	b = append(b, r.proto)
	b = binary.BigEndian.AppendUint32(b, r.packets)
	b = binary.BigEndian.AppendUint32(b, r.octets)
	return b
}

func set(id uint16, body []byte) []byte {
	for len(body)%4 != 0 {
		body = append(body, 0)
	}
	b := binary.BigEndian.AppendUint16(nil, id)
	b = binary.BigEndian.AppendUint16(b, uint16(4+len(body)))
	return append(b, body...)
}

func templateBody(id uint16, fields []templateField) []byte {
	b := binary.BigEndian.AppendUint16(nil, id)
	b = binary.BigEndian.AppendUint16(b, uint16(len(fields)))
	for _, f := range fields {
		b = binary.BigEndian.AppendUint16(b, f.typ)
		b = binary.BigEndian.AppendUint16(b, f.length)
	}
	return b
}

func dataBody(records ...testRecord) []byte {
	var b []byte
	for _, r := range records {
		b = append(b, r.bytes()...)
	}
	return b
}

// netflowV9Datagram: header and the given flowsets (count = number of
// records, templates included, as exporters do)
func netflowV9Datagram(sourceID uint32, count uint16, sets ...[]byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, 9)
	b = binary.BigEndian.AppendUint16(b, count)
	b = binary.BigEndian.AppendUint32(b, 360000)     // sysUptime
	b = binary.BigEndian.AppendUint32(b, 1796145400) // unix secs
	b = binary.BigEndian.AppendUint32(b, 1)          // sequence
	b = binary.BigEndian.AppendUint32(b, sourceID)
	for _, s := range sets {
		b = append(b, s...)
	}
	return b
}

func ipfixDatagram(domain uint32, sets ...[]byte) []byte {
	var body []byte
	for _, s := range sets {
		body = append(body, s...)
	}
	b := binary.BigEndian.AppendUint16(nil, 10)
	b = binary.BigEndian.AppendUint16(b, uint16(16+len(body)))
	b = binary.BigEndian.AppendUint32(b, 1796145400) // export time
	b = binary.BigEndian.AppendUint32(b, 1)          // sequence
	b = binary.BigEndian.AppendUint32(b, domain)
	return append(b, body...)
}

var (
	recordHTTPS = testRecord{netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("192.0.2.80"), 51000, 443, 6, 4, 400}
	recordDNS   = testRecord{netip.MustParseAddr("10.0.0.6"), netip.MustParseAddr("192.0.2.53"), 40000, 53, 17, 1, 70}
)

func checkRecord(t *testing.T, what string, f PfFlow, want testRecord) {
	t.Helper()
	if f.SrcIp != want.src || f.DstIp != want.dst || f.SrcPort != want.sport || f.DstPort != want.dport ||
		f.Proto != want.proto || f.PacketCount != uint64(want.packets) {
		t.Errorf("%s: flow %+v, want %+v", what, f, want)
	}
}

func TestFlowReceiverDecodesNetFlowV9(t *testing.T) {
	r := testReceiver(t)
	exporter := netip.MustParseAddrPort("192.0.2.1:2055")

	// data before its template: nothing decoded, no flow invented
	early := netflowV9Datagram(7, 1, set(256, dataBody(recordHTTPS)))
	if flows, _ := r.decode(flowListenerNetFlow, early, exporter); flows != nil && len(*flows.Flows) != 0 {
		t.Errorf("data without its template decoded: %+v", *flows.Flows)
	}

	// template and data in one datagram
	d := netflowV9Datagram(7, 3, set(0, templateBody(256, testTemplate)), set(256, dataBody(recordHTTPS, recordDNS)))
	flows, err := r.decode(flowListenerNetFlow, d, exporter)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if flows == nil || len(*flows.Flows) != 2 {
		t.Fatalf("want 2 flows, got %+v", flows)
	}
	if flows.Header.FlowType != flowTypeNetFlowV9 || flows.Header.AgentAddr != exporter.Addr() {
		t.Errorf("header %+v", flows.Header)
	}
	checkRecord(t, "v9 #1", (*flows.Flows)[0], recordHTTPS)
	checkRecord(t, "v9 #2", (*flows.Flows)[1], recordDNS)

	// later data only: the template is remembered
	flows, err = r.decode(flowListenerNetFlow, netflowV9Datagram(7, 1, set(256, dataBody(recordDNS))), exporter)
	if err != nil || flows == nil || len(*flows.Flows) != 1 {
		t.Fatalf("data after the template: %v %+v", err, flows)
	}
	checkRecord(t, "v9 later", (*flows.Flows)[0], recordDNS)

	// another exporter has its own templates
	if flows, _ := r.decode(flowListenerNetFlow, netflowV9Datagram(7, 1, set(256, dataBody(recordDNS))), netip.MustParseAddrPort("192.0.2.2:2055")); flows != nil && len(*flows.Flows) != 0 {
		t.Errorf("the template of 192.0.2.1 was used for 192.0.2.2")
	}

	// so has another source ID of the same address (exporters behind
	// pfudpproxy all come from its address: see docs/installation/kafka.asciidoc)
	if flows, _ := r.decode(flowListenerNetFlow, netflowV9Datagram(8, 1, set(256, dataBody(recordDNS))), exporter); flows != nil && len(*flows.Flows) != 0 {
		t.Errorf("the template of source ID 7 was used for source ID 8")
	}
}

func TestFlowReceiverDecodesIPFIX(t *testing.T) {
	r := testReceiver(t)
	exporter := netip.MustParseAddrPort("192.0.2.1:4739")
	d := ipfixDatagram(1, set(2, templateBody(300, testTemplate)), set(300, dataBody(recordHTTPS)))
	flows, err := r.decode(flowListenerNetFlow, d, exporter)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if flows == nil || len(*flows.Flows) != 1 {
		t.Fatalf("want 1 flow, got %+v", flows)
	}
	if flows.Header.FlowType != flowTypeIPFIX || flows.Header.AgentAddr != exporter.Addr() {
		t.Errorf("header %+v", flows.Header)
	}
	checkRecord(t, "ipfix", (*flows.Flows)[0], recordHTTPS)

	// another observation domain of the same exporter: its own templates
	if flows, _ := r.decode(flowListenerNetFlow, ipfixDatagram(2, set(300, dataBody(recordHTTPS))), exporter); flows != nil && len(*flows.Flows) != 0 {
		t.Errorf("the template of domain 1 was used for domain 2")
	}
}

// sFlow carries the agent address: the exporter is known even when the
// datagram comes from another address (pfudpproxy forwards from its own).
func TestFlowReceiverSFlowAgentFromDatagram(t *testing.T) {
	payload, _ := hex.DecodeString(vossSFlowDatagram)
	flows, err := testReceiver(t).decode(flowListenerSFlow, payload, netip.MustParseAddrPort("10.0.0.11:40000"))
	if err != nil {
		t.Fatal(err)
	}
	if flows.Header.AgentAddr != netip.MustParseAddr("172.16.100.2") {
		t.Errorf("agent %s, want 172.16.100.2 (from the datagram, not the UDP source)", flows.Header.AgentAddr)
	}
}

// counterSampleDatagram: an sFlow v5 datagram with one counter sample
// (format 2) without records, claiming records records.
func counterSampleDatagram(records uint32) []byte {
	sample := make([]byte, 0, 12)
	for _, v := range []uint32{1, 7, records} {
		sample = binary.BigEndian.AppendUint32(sample, v)
	}

	b := []byte{}
	for _, v := range []uint32{5, 1, 0xac106402, 0, 1, 1000, 1, 2, uint32(len(sample))} {
		b = binary.BigEndian.AppendUint32(b, v)
	}

	return append(b, sample...)
}

// A sample can't hold more records than its length allows: such datagrams are
// rejected before decoding (pfflow_sflow_check.go).
func TestFlowReceiverRejectsRecordCountBeyondSample(t *testing.T) {
	r := testReceiver(t)
	if err := checkSFlowDatagram(counterSampleDatagram(500)); err == nil {
		t.Errorf("a sample of 12 bytes claiming 500 records was accepted")
	}

	if _, err := r.decode(flowListenerSFlow, counterSampleDatagram(500), netip.MustParseAddrPort("192.0.2.1:6343")); err == nil {
		t.Errorf("decoded a sample claiming more records than it holds")
	}

	if err := checkSFlowDatagram(counterSampleDatagram(0)); err != nil {
		t.Errorf("an empty counter sample: %v", err)
	}

	voss, _ := hex.DecodeString(vossSFlowDatagram)
	if err := checkSFlowDatagram(voss); err != nil {
		t.Errorf("the VOSS datagram: %v", err)
	}
}

// The decoders must not panic on any input (the datagrams come from the
// network, unauthenticated).
func FuzzFlowReceiverDecode(f *testing.F) {
	voss, _ := hex.DecodeString(vossSFlowDatagram)
	f.Add(true, voss)
	f.Add(false, netflowV5Datagram())
	f.Add(false, netflowV9Datagram(7, 2, set(0, templateBody(256, testTemplate)), set(256, dataBody(recordHTTPS))))
	f.Add(false, ipfixDatagram(1, set(2, templateBody(300, testTemplate)), set(300, dataBody(recordHTTPS))))
	r, err := newFlowReceiver(nil, nil, func(*PfFlows) bool { return true })
	if err != nil {
		f.Fatal(err)
	}

	f.Fuzz(func(t *testing.T, sflow bool, payload []byte) {
		kind := flowListenerNetFlow
		if sflow {
			kind = flowListenerSFlow
		}
		flows, err := r.decode(kind, payload, netip.MustParseAddrPort("192.0.2.1:2055"))
		if err == nil && flows != nil && flows.Flows == nil {
			t.Errorf("flows without a list")
		}
	})
}
