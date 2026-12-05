package api

// The communications pfflow stores (table network_communication, pfflow
// store_events) are merged into the answer of nodes/fingerbank_communications,
// so that Status > Network Communication shows the flows with or without the
// Fingerbank collector. For a device, the other side's IP address is the host
// and "<proto>:<service port>" the protocol (the format of the collector's
// all_hosts_cache). flow_details tells where each entry comes from and adds
// what PacketFence knows:
//   - the other side as a node (MAC, device type and class), from the node table;
//   - whether the Fingerbank profile of the device type expects the
//     communication (device_communication_profile, fetched from the cloud by the
//     fingerbank_device_profiles maintenance task): "host:port" entries, "*" for
//     any host or port, host names resolved (see fingerbank_dynamic_acl in
//     pf::Switch).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/common"
)

// macsQueryChunk bounds the MAC addresses of one query
const macsQueryChunk = 500

const (
	sourceCollector = "collector"
	directionOut    = "out"
	directionIn     = "in"
)

// colonMac returns the lowercase colon-separated form of a MAC address given
// with or without separators (the admin interface sends them without), or "".
func colonMac(mac string) string {
	if hw := normalizeMac(mac); hw != "" {
		return hw
	}

	hex := strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(mac))
	if len(hex) != 12 || strings.Trim(hex, "0123456789abcdef") != "" {
		return ""
	}

	return fmt.Sprintf("%s:%s:%s:%s:%s:%s", hex[0:2], hex[2:4], hex[4:6], hex[6:8], hex[8:10], hex[10:12])
}

// storedCommunication is a row of network_communication: src is the client,
// dst the server, dstPort the service.
type storedCommunication struct {
	srcMac, dstMac, srcIP, dstIP, proto, source, lastSeen string
	dstPort                                               int
	count, packets, bytes                                 uint64
}

func inClause(n int) string {
	return "?" + strings.Repeat(", ?", n-1)
}

func stringArgs(values []string, times int) []interface{} {
	args := make([]interface{}, 0, len(values)*times)
	for t := 0; t < times; t++ {
		for _, v := range values {
			args = append(args, v)
		}
	}

	return args
}

func storedCommunicationsQuery(macs []string) (string, []interface{}) {
	in := inClause(len(macs))
	return "SELECT src_mac, dst_mac, src_ip, dst_ip, dst_port, proto, source, count, packets, bytes, " +
		"DATE_FORMAT(last_seen, '%Y-%m-%d %H:%i:%s') FROM network_communication " +
		"WHERE src_mac IN (" + in + ") OR dst_mac IN (" + in + ")", stringArgs(macs, 2)
}

// nodeInfo is what the node table says about a MAC.
type nodeInfo struct {
	deviceType, deviceClass string
}

// profile is the expected communications of a device type.
type profile struct {
	status  string
	entries []string
}

// communicationsMerger adds the stored communications to an answer.
type communicationsMerger struct {
	endpoints map[string]common.CollectorEndpointCommunications
	// colon MAC of a requested device -> key of the answer (the MAC as requested)
	keys     map[string]string
	nodes    map[string]nodeInfo
	profiles map[string]profile
	resolve  func(host string) []string
}

func (m *communicationsMerger) detail(key, host, protocol string) *common.FlowDetail {
	ed := m.endpoints[key]
	if ed.FlowDetails == nil {
		ed.FlowDetails = map[string]map[string]*common.FlowDetail{}
	}

	if ed.FlowDetails[host] == nil {
		ed.FlowDetails[host] = map[string]*common.FlowDetail{}
	}

	d := ed.FlowDetails[host][protocol]
	if d == nil {
		d = &common.FlowDetail{}
		ed.FlowDetails[host][protocol] = d
	}

	m.endpoints[key] = ed
	return d
}

// markCollector records the entries the collector returned as its own.
func (m *communicationsMerger) markCollector() {
	for key, ed := range m.endpoints {
		for host, protocols := range ed.AllHostsCache {
			for protocol := range protocols {
				m.detail(key, host, protocol).AddSource(sourceCollector)
			}
		}
	}
}

// add adds a stored row to the client device (the server is its host,
// outbound) and to the server device (the client is its host, inbound).
func (m *communicationsMerger) add(c storedCommunication) {
	protocol := fmt.Sprintf("%s:%d", strings.ToLower(c.proto), c.dstPort)
	side := func(mac, host, peerMac, direction string) {
		key, ok := m.keys[mac]
		if !ok || mac == "" || host == "" {
			return
		}

		ed := m.endpoints[key]
		if ed.AllHostsCache == nil {
			ed.AllHostsCache = map[string]map[string]int{}
		}

		if ed.AllHostsCache[host] == nil {
			ed.AllHostsCache[host] = map[string]int{}
		}

		ed.AllHostsCache[host][protocol] += int(c.count)
		m.endpoints[key] = ed

		d := m.detail(key, host, protocol)
		d.AddSource(c.source)
		d.Direction = direction
		d.Packets += c.packets
		d.Bytes += c.bytes
		if c.lastSeen > d.LastSeen {
			d.LastSeen = c.lastSeen
		}

		if peerMac != "" {
			d.PeerMac = peerMac
			if n, ok := m.nodes[peerMac]; ok {
				d.PeerDeviceType, d.PeerDeviceClass = n.deviceType, n.deviceClass
			}
		}

		if direction == directionOut {
			m.judge(mac, host, c, d)
		}
	}

	side(c.srcMac, c.dstIP, c.dstMac, directionOut)
	if c.dstMac != c.srcMac {
		side(c.dstMac, c.srcIP, c.srcMac, directionIn)
	}
}

// judge sets whether the profile of the device's type expects an outbound
// communication.
func (m *communicationsMerger) judge(mac, host string, c storedCommunication, d *common.FlowDetail) {
	n, ok := m.nodes[mac]
	if !ok || n.deviceType == "" {
		return
	}

	p, ok := m.profiles[n.deviceType]
	if !ok {
		return
	}

	if p.status != "ok" {
		d.ProfileStatus = p.status
		return
	}

	expected := profileExpects(p.entries, host, c.dstPort, m.resolve)
	d.Expected = &expected
}

// profileExpects tells whether one of the "host:port" entries of a profile
// allows a communication with ip on port ("*" for any host or port).
func profileExpects(entries []string, ip string, port int, resolve func(string) []string) bool {
	for _, e := range entries {
		i := strings.LastIndex(e, ":")
		if i <= 0 {
			continue
		}

		host, p := e[:i], e[i+1:]
		if p != "*" && p != fmt.Sprint(port) {
			continue
		}

		if host == "*" || host == ip {
			return true
		}

		for _, a := range resolve(host) {
			if a == ip {
				return true
			}
		}
	}

	return false
}

// resolver resolves the host names of the profiles, cached.
type resolver struct {
	mu    sync.Mutex
	cache map[string]resolved
	ttl   time.Duration
}

type resolved struct {
	addrs []string
	at    time.Time
}

var profileHostResolver = &resolver{cache: map[string]resolved{}, ttl: 10 * time.Minute}

func (r *resolver) resolve(ctx context.Context, host string) []string {
	r.mu.Lock()
	if e, ok := r.cache[host]; ok && time.Since(e.at) < r.ttl {
		r.mu.Unlock()
		return e.addrs
	}
	r.mu.Unlock()

	lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(lctx, host)
	if err != nil {
		addrs = nil
	}

	r.mu.Lock()
	r.cache[host] = resolved{addrs: addrs, at: time.Now()}
	r.mu.Unlock()
	return addrs
}

func queryChunks(ctx context.Context, database *sql.DB, values []string, build func([]string) (string, []interface{}), each func(*sql.Rows) error) error {
	for start := 0; start < len(values); start += macsQueryChunk {
		chunk := values[start:min(start+macsQueryChunk, len(values))]
		query, args := build(chunk)
		rows, err := database.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}

		for rows.Next() {
			if err := each(rows); err != nil {
				rows.Close()
				return err
			}
		}

		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}

	return nil
}

// mergeStoredCommunications adds the communications pfflow stored for the
// requested MACs to endpoints, with their details. A missing table (older
// schema) or a database error only logs.
func mergeStoredCommunications(ctx context.Context, database *sql.DB, requested []string, endpoints map[string]common.CollectorEndpointCommunications) {
	m := &communicationsMerger{
		endpoints: endpoints,
		keys:      map[string]string{},
		nodes:     map[string]nodeInfo{},
		profiles:  map[string]profile{},
		resolve:   func(host string) []string { return profileHostResolver.resolve(ctx, host) },
	}
	m.markCollector()
	if database == nil {
		return
	}

	macs := []string{}
	for _, r := range requested {
		if mac := colonMac(r); mac != "" {
			if _, seen := m.keys[mac]; !seen {
				macs = append(macs, mac)
			}
			m.keys[mac] = r
		}
	}

	var rows []storedCommunication
	err := queryChunks(ctx, database, macs, storedCommunicationsQuery, func(r *sql.Rows) error {
		var c storedCommunication
		if err := r.Scan(&c.srcMac, &c.dstMac, &c.srcIP, &c.dstIP, &c.dstPort, &c.proto, &c.source, &c.count, &c.packets, &c.bytes, &c.lastSeen); err != nil {
			return err
		}

		rows = append(rows, c)
		return nil
	})
	if err != nil {
		log.LoggerWContext(ctx).Warn("Unable to read the stored network communications: " + err.Error())
		return
	}

	// the devices and the other sides, as nodes
	nodeMacs := map[string]struct{}{}
	for _, mac := range macs {
		nodeMacs[mac] = struct{}{}
	}

	for _, c := range rows {
		for _, mac := range []string{c.srcMac, c.dstMac} {
			if mac != "" {
				nodeMacs[mac] = struct{}{}
			}
		}
	}

	allNodeMacs := make([]string, 0, len(nodeMacs))
	for mac := range nodeMacs {
		allNodeMacs = append(allNodeMacs, mac)
	}

	err = queryChunks(ctx, database, allNodeMacs, func(chunk []string) (string, []interface{}) {
		return "SELECT LOWER(mac), COALESCE(device_type, ''), COALESCE(device_class, '') FROM node WHERE mac IN (" + inClause(len(chunk)) + ")", stringArgs(chunk, 1)
	}, func(r *sql.Rows) error {
		var mac string
		var n nodeInfo
		if err := r.Scan(&mac, &n.deviceType, &n.deviceClass); err != nil {
			return err
		}

		m.nodes[mac] = n
		return nil
	})
	if err != nil {
		log.LoggerWContext(ctx).Warn("Unable to read the nodes of the stored network communications: " + err.Error())
	}

	// the profiles of the requested devices' types
	typeSet := map[string]struct{}{}
	for _, mac := range macs {
		if n, ok := m.nodes[mac]; ok && n.deviceType != "" {
			typeSet[n.deviceType] = struct{}{}
		}
	}

	types := make([]string, 0, len(typeSet))
	for t := range typeSet {
		types = append(types, t)
	}

	err = queryChunks(ctx, database, types, func(chunk []string) (string, []interface{}) {
		return "SELECT device_type, status, COALESCE(entries, '') FROM device_communication_profile WHERE device_type IN (" + inClause(len(chunk)) + ")", stringArgs(chunk, 1)
	}, func(r *sql.Rows) error {
		var deviceType, status, entries string
		if err := r.Scan(&deviceType, &status, &entries); err != nil {
			return err
		}

		p := profile{status: status}
		if entries != "" {
			if err := json.Unmarshal([]byte(entries), &p.entries); err != nil {
				p.status = "invalid entries: " + err.Error()
			}
		}

		m.profiles[deviceType] = p
		return nil
	})
	if err != nil {
		log.LoggerWContext(ctx).Warn("Unable to read the device communication profiles: " + err.Error())
	}

	for _, c := range rows {
		m.add(c)
	}
}
