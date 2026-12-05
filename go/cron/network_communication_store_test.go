package maint

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

func testFlow(srcMac, dstMac, src, dst string, srcPort, dstPort uint16, proto uint8) PfFlow {
	return PfFlow{SrcMac: srcMac, DstMac: dstMac, SrcIp: netip.MustParseAddr(src), DstIp: netip.MustParseAddr(dst),
		SrcPort: srcPort, DstPort: dstPort, Proto: proto, PacketCount: 1, ByteCount: 100}
}

func TestNormalizeFlow(t *testing.T) {
	client, server := "02:00:00:00:00:01", "02:00:00:00:00:02"
	for _, tc := range []struct {
		name string
		f    PfFlow
		want communication
	}{
		{"request: to the service port", testFlow(client, server, "10.0.0.1", "10.0.0.2", 51000, 443, 6),
			communication{client, server, "10.0.0.1", "10.0.0.2", "tcp", 443}},
		{"reply: from the service port, to an ephemeral port", testFlow(server, client, "10.0.0.2", "10.0.0.1", 443, 51000, 6),
			communication{client, server, "10.0.0.1", "10.0.0.2", "tcp", 443}},
		{"DNS reply", testFlow(server, client, "10.0.0.2", "10.0.0.1", 53, 40000, 17),
			communication{client, server, "10.0.0.1", "10.0.0.2", "udp", 53}},
		{"SYN from a client using a low port", func() PfFlow {
			f := testFlow(client, server, "10.0.0.1", "10.0.0.2", 1000, 8443, 6)
			f.TCPFlags = tcpFlagSyn
			return f
		}(), communication{client, server, "10.0.0.1", "10.0.0.2", "tcp", 8443}},
		{"SYN-ACK from the server", func() PfFlow {
			f := testFlow(server, client, "10.0.0.2", "10.0.0.1", 8443, 1000, 6)
			f.TCPFlags = tcpFlagSyn | tcpFlagAck
			return f
		}(), communication{client, server, "10.0.0.1", "10.0.0.2", "tcp", 8443}},
		{"ICMP echo reply (sFlow)", func() PfFlow {
			f := testFlow(server, client, "10.0.0.2", "10.0.0.1", 0, 0, 1)
			f.HasIcmpType, f.IcmpType = true, icmpEchoReply
			return f
		}(), communication{client, server, "10.0.0.1", "10.0.0.2", "icmp", 0}},
		{"ICMP without type: as sent", testFlow(server, client, "10.0.0.2", "10.0.0.1", 0, 0, 1),
			communication{server, client, "10.0.0.2", "10.0.0.1", "icmp", 0}},
		{"zero MAC is no MAC", testFlow("00:00:00:00:00:00", "02:00:00:00:00:02", "10.0.0.1", "10.0.0.2", 51000, 80, 6),
			communication{"", server, "10.0.0.1", "10.0.0.2", "tcp", 80}},
	} {
		got, ok := normalizeFlow(&tc.f)
		if !ok || got != tc.want {
			t.Errorf("%s: got %+v (%v), want %+v", tc.name, got, ok, tc.want)
		}
	}

	gre := testFlow(client, server, "10.0.0.1", "10.0.0.2", 0, 0, 47)
	if _, ok := normalizeFlow(&gre); ok {
		t.Errorf("GRE is not stored")
	}
}

func TestCommunicationRows(t *testing.T) {
	now := time.Date(2026, 12, 1, 18, 0, 0, 0, time.Local)
	client, server := "02:00:00:00:00:01", "0c:fe:00:02:00:00"
	request := testFlow(client, server, "10.0.0.1", "10.0.0.2", 51000, 443, 6)
	request.SamplingRate, request.Source = 1024, FlowSourceListener
	reply := testFlow(server, client, "10.0.0.2", "10.0.0.1", 443, 51000, 6)
	reply.SamplingRate, reply.Source = 1024, FlowSourceListener
	fromKafka := testFlow(client, server, "10.0.0.1", "10.0.0.2", 51001, 443, 6)
	unknown := testFlow("02:00:00:00:00:99", "02:00:00:00:00:98", "10.9.0.1", "10.9.0.2", 50000, 80, 6)
	key := EventKey{AgentAddr: netip.MustParseAddr("172.16.100.2")}
	events := map[EventKey][]PfFlow{key: {request, reply, fromKafka, unknown}}

	rows := communicationRows(events, map[string]bool{client: true}, now)
	if len(rows) != 2 {
		t.Fatalf("want 2 rows (listener, kafka; the reply merged into the request, the unknown devices left out), got %d: %+v", len(rows), rows)
	}

	for _, r := range rows {
		if r.clientMac != client || r.serverIP != "10.0.0.2" || r.port != 443 || r.switchID != "172.16.100.2" {
			t.Errorf("row %+v", r)
		}

		switch r.source {
		case FlowSourceListener:
			if r.count != 2 || r.packets != 2*1024 || r.bytes != 2*100*1024 {
				t.Errorf("listener row: count %d packets %d bytes %d: two samples of 1 packet / 100 bytes at 1:1024", r.count, r.packets, r.bytes)
			}
		case FlowSourceKafka:
			if r.count != 1 || r.packets != 1 {
				t.Errorf("kafka row: count %d packets %d (no sampling rate)", r.count, r.packets)
			}
		default:
			t.Errorf("unexpected source %q", r.source)
		}
	}

	if all := communicationRows(events, nil, now); len(all) != 3 {
		t.Errorf("scope all: want 3 rows, got %d", len(all))
	}

	statements := networkCommunicationStatements(rows)
	if len(statements) != 1 || strings.Count(statements[0].query, "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)") != 2 {
		t.Fatalf("statements %+v", statements)
	}

	if !strings.Contains(statements[0].query, "packets = packets + VALUES(packets)") {
		t.Errorf("not an upsert adding the counts: %s", statements[0].query)
	}

	if networkCommunicationStatements(nil) != nil {
		t.Errorf("no rows, no statement")
	}
}

func TestNetworkCommunicationStatementsChunks(t *testing.T) {
	var rows []*communicationRow
	for i := 0; i < storeChunk+1; i++ {
		rows = append(rows, &communicationRow{communication: communication{clientMac: "02:00:00:00:00:01", port: i}})
	}

	statements := networkCommunicationStatements(rows)
	if len(statements) != 2 || len(statements[0].args) != storeChunk*13 || len(statements[1].args) != 13 {
		t.Fatalf("want %d + 1 rows in 2 statements, got %d statements", storeChunk, len(statements))
	}
}

func TestFlowExporterStatement(t *testing.T) {
	s := newWindowStats()
	s.noteExporter("172.16.100.2", flowTypeSFlow, FlowSourceListener, 3, 0)
	s.noteExporter("172.16.100.2", flowTypeSFlow, FlowSourceListener, 2, 0)
	s.noteExporter("172.16.100.2", flowTypeSFlow, FlowSourceListener, 0, 1)
	s.noteExporter("172.16.100.2", flowTypeSFlow, FlowSourceKafka, 1, 0)

	if c := s.exporters[exporterKey{"172.16.100.2", flowTypeSFlow, FlowSourceListener}]; c == nil || c.messages != 2 || c.flows != 5 || c.errors != 1 {
		t.Fatalf("listener counts %+v (an undecoded datagram is an error, not a message)", c)
	}

	stmt, ok := flowExporterStatement(s.exporters, time.Date(2026, 12, 1, 18, 0, 0, 0, time.Local))
	if !ok || strings.Count(stmt.query, "(?, ?, ?, ?, ?, ?, ?, ?)") != 2 || len(stmt.args) != 16 {
		t.Fatalf("want 2 rows (one per source), got %v %v", stmt.query, stmt.args)
	}

	if !strings.Contains(stmt.query, "errors = errors + VALUES(errors)") {
		t.Errorf("not an upsert adding the errors: %s", stmt.query)
	}

	if _, ok := flowExporterStatement(nil, time.Now()); ok {
		t.Errorf("no exporter, no statement")
	}
}

func TestFlowTypeName(t *testing.T) {
	for in, want := range map[uint16]string{5: "netflow5", 9: "netflow9", 10: "ipfix", 65535: "sflow", 7: "unknown(7)"} {
		if got := flowTypeName(in); got != want {
			t.Errorf("flowTypeName(%d) = %s, want %s", in, got, want)
		}
	}
}

func TestStoreScopeSetting(t *testing.T) {
	for in, want := range map[string]string{"": StoreScopeKnown, "all": StoreScopeAll, "registered": StoreScopeRegistered, "bogus": StoreScopeKnown} {
		config := map[string]interface{}{}
		if in != "" {
			config["store_events_scope"] = in
		}

		if got := storeScopeSetting(config); got != want {
			t.Errorf("store_events_scope %q: %s, want %s", in, got, want)
		}
	}
}
