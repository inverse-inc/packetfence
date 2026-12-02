package maint

// Storage of what pfflow sees in PacketFence's database (pfflow store_events):
//   - network_communication: one row per (client MAC, server MAC, client IP,
//     server IP, service port, protocol, source), read by the Network
//     Communication view (go/plugin/caddy2/api/network_communication.go);
//   - flow_exporter: the exporters (switches) pfflow gets flows from, per flow
//     type and source (Kafka / pfflow's own receiver), with the datagrams the
//     receiver couldn't decode.
// The rows are built from the flows (not from the network events, which are
// sent unchanged to Kafka): each flow is stored once, from the client to the
// service it uses (normalizeFlow), so that the replies of a server don't show
// up as connections to the ephemeral ports of its clients.
// Old rows are removed by the network_communication_cleanup and
// flow_exporter_cleanup maintenance tasks.

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/inverse-inc/go-utils/log"
)

// rows per INSERT statement
const storeChunk = 500

// store_events_scope: which communications are stored
const (
	StoreScopeAll        = "all"        // every flow with a MAC address
	StoreScopeKnown      = "known"      // a side is a node of PacketFence
	StoreScopeRegistered = "registered" // a side is a registered node
)

const networkCommunicationUpsert = "INSERT INTO network_communication " +
	"(src_mac, dst_mac, src_ip, dst_ip, dst_port, proto, source, switch_id, count, packets, bytes, first_seen, last_seen) VALUES "

const networkCommunicationUpdate = " ON DUPLICATE KEY UPDATE " +
	"count = count + VALUES(count), " +
	"packets = packets + VALUES(packets), " +
	"bytes = bytes + VALUES(bytes), " +
	"switch_id = VALUES(switch_id), " +
	"first_seen = LEAST(first_seen, VALUES(first_seen)), " +
	"last_seen = GREATEST(last_seen, VALUES(last_seen))"

const flowExporterUpsert = "INSERT INTO flow_exporter " +
	"(switch_id, flow_type, source, messages, flows, errors, first_seen, last_seen) VALUES "

const flowExporterUpdate = " ON DUPLICATE KEY UPDATE " +
	"messages = messages + VALUES(messages), " +
	"flows = flows + VALUES(flows), " +
	"errors = errors + VALUES(errors), " +
	"last_seen = GREATEST(last_seen, VALUES(last_seen))"

const sqlTimeFormat = "2006-01-02 15:04:05"

const (
	tcpFlagSyn      = 0x02
	tcpFlagAck      = 0x10
	icmpEchoReply   = 0
	icmpEchoRequest = 8
)

// flowTypeName is the flow_exporter.flow_type of a PfFlowHeader.FlowType.
func flowTypeName(t uint16) string {
	switch t {
	case flowTypeNetFlowV5:
		return "netflow5"
	case flowTypeNetFlowV9:
		return "netflow9"
	case flowTypeIPFIX:
		return "ipfix"
	case flowTypeSFlow:
		return "sflow"
	default:
		return fmt.Sprintf("unknown(%d)", t)
	}
}

func unixOr(sec int64, fallback time.Time) string {
	if sec <= 0 {
		return fallback.Format(sqlTimeFormat)
	}

	return time.Unix(sec, 0).Format(sqlTimeFormat)
}

func protoName(p uint8) string {
	switch p {
	case 1:
		return "icmp"
	case 6:
		return "tcp"
	case 17:
		return "udp"
	}

	return ""
}

// communication is one flow, oriented from the client to the service.
type communication struct {
	clientMac, serverMac, clientIP, serverIP, proto string
	port                                            int
}

// normalizeFlow orients a flow from the client to the service it uses:
//   - TCP: a SYN without ACK comes from the client, a SYN-ACK from the server;
//   - ICMP: an echo request comes from the client, an echo reply from the server;
//   - otherwise (TCP, UDP), the lower port is the service: a reply goes from
//     the service port to an ephemeral port.
//
// Only TCP, UDP and ICMP are stored (ok false for the rest).
func normalizeFlow(f *PfFlow) (communication, bool) {
	proto := protoName(f.Proto)
	if proto == "" || !f.SrcIp.IsValid() || !f.DstIp.IsValid() {
		return communication{}, false
	}

	reverse := false
	port := int(f.DstPort)
	switch f.Proto {
	case 6, 17:
		syn, ack := f.TCPFlags&tcpFlagSyn != 0, f.TCPFlags&tcpFlagAck != 0
		switch {
		case f.Proto == 6 && syn && !ack:
		case f.Proto == 6 && syn && ack:
			reverse = true
		case f.SrcPort < f.DstPort:
			reverse = true
		}

		if reverse {
			port = int(f.SrcPort)
		}
	case 1:
		port = 0
		reverse = f.HasIcmpType && f.IcmpType == icmpEchoReply
	}

	c := communication{
		clientMac: strings.ToLower(f.SrcMac), serverMac: strings.ToLower(f.DstMac),
		clientIP: f.SrcIp.String(), serverIP: f.DstIp.String(), proto: proto, port: port,
	}
	if reverse {
		c.clientMac, c.serverMac = c.serverMac, c.clientMac
		c.clientIP, c.serverIP = c.serverIP, c.clientIP
	}

	if emptyMac(c.clientMac) {
		c.clientMac = ""
	}

	if emptyMac(c.serverMac) {
		c.serverMac = ""
	}

	return c, true
}

// samplingFactor is the number of packets a sample stands for.
func samplingFactor(f *PfFlow) uint64 {
	if f.SamplingRate > 1 {
		return uint64(f.SamplingRate)
	}

	return 1
}

type communicationRow struct {
	communication
	source, switchID      string
	count, packets, bytes uint64
	first, last           string
}

// communicationRows aggregates the flows of a window into rows, keeping the
// ones allowed (one side's MAC in allowed, unless allowed is nil: all with a MAC).
func communicationRows(events map[EventKey][]PfFlow, allowed map[string]bool, now time.Time) []*communicationRow {
	type rowKey struct {
		communication
		source string
	}

	rows := map[rowKey]*communicationRow{}
	var order []rowKey
	for key, flows := range events {
		for i := range flows {
			f := &flows[i]
			c, ok := normalizeFlow(f)
			if !ok || (c.clientMac == "" && c.serverMac == "") {
				continue
			}

			if allowed != nil && !allowed[c.clientMac] && !allowed[c.serverMac] {
				continue
			}

			source := f.Source
			if source == "" {
				source = FlowSourceKafka
			}

			k := rowKey{c, source}
			r := rows[k]
			first, last := unixOr(f.StartTime, now), unixOr(f.EndTime, now)
			if last < first {
				last = first
			}

			if r == nil {
				r = &communicationRow{communication: c, source: source, switchID: switchID(key.AgentAddr), first: first, last: last}
				rows[k] = r
				order = append(order, k)
			}

			r.count++
			r.packets += f.PacketCount * samplingFactor(f)
			r.bytes += uint64(f.ByteCount) * samplingFactor(f)
			if first < r.first {
				r.first = first
			}

			if last > r.last {
				r.last = last
			}
		}
	}

	out := make([]*communicationRow, 0, len(order))
	for _, k := range order {
		out = append(out, rows[k])
	}

	return out
}

// networkCommunicationStatements builds the upserts of the rows, at most
// storeChunk rows each.
func networkCommunicationStatements(rows []*communicationRow) []sqlStatement {
	var statements []sqlStatement
	for start := 0; start < len(rows); start += storeChunk {
		chunk := rows[start:min(start+storeChunk, len(rows))]
		parts := make([]string, 0, len(chunk))
		args := make([]interface{}, 0, len(chunk)*13)
		for _, r := range chunk {
			parts = append(parts, "(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")
			args = append(args, r.clientMac, r.serverMac, r.clientIP, r.serverIP, r.port, r.proto, r.source,
				r.switchID, r.count, r.packets, r.bytes, r.first, r.last)
		}

		statements = append(statements, sqlStatement{
			query: networkCommunicationUpsert + strings.Join(parts, ", ") + networkCommunicationUpdate,
			args:  args,
		})
	}

	return statements
}

// flowExporterStatement builds the upsert of the exporters of a window.
func flowExporterStatement(exporters map[exporterKey]*exporterCounts, now time.Time) (sqlStatement, bool) {
	if len(exporters) == 0 {
		return sqlStatement{}, false
	}

	ts := now.Format(sqlTimeFormat)
	parts := make([]string, 0, len(exporters))
	args := make([]interface{}, 0, len(exporters)*8)
	for k, c := range exporters {
		parts = append(parts, "(?, ?, ?, ?, ?, ?, ?, ?)")
		args = append(args, k.switchID, flowTypeName(k.flowType), k.source, c.messages, c.flows, c.errors, ts, ts)
	}

	return sqlStatement{query: flowExporterUpsert + strings.Join(parts, ", ") + flowExporterUpdate, args: args}, true
}

type sqlStatement struct {
	query string
	args  []interface{}
}

func execStatements(ctx context.Context, db *sql.DB, what string, statements []sqlStatement) {
	if db == nil {
		return
	}

	for _, s := range statements {
		if _, err := db.ExecContext(ctx, s.query, s.args...); err != nil {
			log.LogErrorf(ctx, "pfflow: unable to store the %s: %s", what, err.Error())
			return
		}
	}
}

// allowedMacs returns the MACs of the window the scope allows (nil: all).
func allowedMacs(ctx context.Context, db *sql.DB, scope string, events map[EventKey][]PfFlow) (map[string]bool, error) {
	if scope == StoreScopeAll || scope == "" {
		return nil, nil
	}

	macSet := map[string]struct{}{}
	for _, flows := range events {
		for i := range flows {
			for _, m := range []string{flows[i].SrcMac, flows[i].DstMac} {
				if !emptyMac(m) {
					macSet[strings.ToLower(m)] = struct{}{}
				}
			}
		}
	}

	allowed := map[string]bool{}
	macs := make([]string, 0, len(macSet))
	for m := range macSet {
		macs = append(macs, m)
	}

	query := "SELECT LOWER(mac), status FROM node WHERE mac IN ("
	for start := 0; start < len(macs); start += ip4logLookupChunk {
		chunk := macs[start:min(start+ip4logLookupChunk, len(macs))]
		args := make([]interface{}, len(chunk))
		for i, m := range chunk {
			args[i] = m
		}

		rows, err := db.QueryContext(ctx, query+"?"+strings.Repeat(", ?", len(chunk)-1)+")", args...)
		if err != nil {
			return nil, err
		}

		for rows.Next() {
			var mac, status string
			if err := rows.Scan(&mac, &status); err != nil {
				rows.Close()
				return nil, err
			}

			if scope == StoreScopeKnown || status == "reg" {
				allowed[mac] = true
			}
		}

		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}

	return allowed, nil
}

// rowCap stops the storage of new communications while network_communication
// holds more rows than the limit (store_events_max_rows): checked at most
// every rowCapCheckEvery, with the estimate of information_schema.
type rowCap struct {
	max       int64
	mu        sync.Mutex
	checkedAt time.Time
	full      bool
}

const rowCapCheckEvery = 10 * time.Minute

func (c *rowCap) reached(ctx context.Context, db *sql.DB) bool {
	if c == nil || c.max <= 0 || db == nil {
		return false
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.checkedAt) < rowCapCheckEvery {
		return c.full
	}

	c.checkedAt = time.Now()
	var rows sql.NullInt64
	err := db.QueryRowContext(ctx, "SELECT TABLE_ROWS FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'network_communication'").Scan(&rows)
	if err != nil {
		log.LogWarnf(ctx, "pfflow: unable to check the size of network_communication: %s", err)
		return c.full
	}

	wasFull := c.full
	c.full = rows.Valid && rows.Int64 >= c.max
	if c.full && !wasFull {
		log.LogWarnf(ctx, "pfflow: network_communication holds about %d rows, the limit is %d (store_events_max_rows): no new communication is stored until network_communication_cleanup removes old ones", rows.Int64, c.max)
	} else if !c.full && wasFull {
		log.LogInfof(ctx, "pfflow: network_communication is under its limit again, the communications are stored")
	}

	return c.full
}

// storeCommunications stores the communications of a window, in the scope.
func (a *Aggregator) storeCommunications(ctx context.Context, events map[EventKey][]PfFlow, now time.Time) {
	if a.db == nil || len(events) == 0 || a.rowCap.reached(ctx, a.db) {
		return
	}

	allowed, err := allowedMacs(ctx, a.db, a.storeScope, events)
	if err != nil {
		log.LogErrorf(ctx, "pfflow: unable to read the nodes for store_events_scope, the communications of this window are not stored: %s", err)
		return
	}

	execStatements(ctx, a.db, "network communications", networkCommunicationStatements(communicationRows(events, allowed, now)))
}

func storeFlowExporters(ctx context.Context, db *sql.DB, exporters map[exporterKey]*exporterCounts, now time.Time) {
	if s, ok := flowExporterStatement(exporters, now); ok {
		execStatements(ctx, db, "flow exporters", []sqlStatement{s})
	}
}
