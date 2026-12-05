package maint

// PacketFence's own flow receiver: sFlow v5, NetFlow v5/v9 and IPFIX over UDP,
// decoded with goflow2 into PfFlows, the flows pfflow processes (like the ones
// the Fingerbank collector writes to Kafka), with the MAC addresses of the
// sFlow samples. Run by the pfflow_receiver task (pfflow_receiver_job.go).

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/common/flowrelay"
	"github.com/netsampler/goflow2/v2/decoders/netflow"
	"github.com/netsampler/goflow2/v2/decoders/netflowlegacy"
	"github.com/netsampler/goflow2/v2/decoders/sflow"
	flowpb "github.com/netsampler/goflow2/v2/pb"
	"github.com/netsampler/goflow2/v2/producer"
	protoproducer "github.com/netsampler/goflow2/v2/producer/proto"
)

const (
	flowListenerSFlow   = "sflow"
	flowListenerNetFlow = "netflow" // NetFlow v5, v9 and IPFIX
	// the largest UDP payload, so that a datagram is never truncated
	flowListenerBufferSize = 65535
	// at most one warning per listener for this long, the other decoding
	// errors are counted
	flowListenerWarnEvery = time.Minute
)

// flow types of PfFlowHeader.FlowType, as written by the Fingerbank collector
const (
	flowTypeNetFlowV5 = 5
	flowTypeNetFlowV9 = 9
	flowTypeIPFIX     = 10
	flowTypeSFlow     = 65535
)

// flowReceiver runs the UDP listeners of the pfflow task.
type flowReceiver struct {
	listeners []*flowListener
	producer  producer.ProducerInterface
	// NetFlow v9 / IPFIX templates, per exporter address
	templates sync.Map
	// out hands the flows of a datagram over; false when pfflow is stopping
	out func(*PfFlows) bool
	wg  sync.WaitGroup
	now func() time.Time
	// the addresses pfudpproxy forwards from, in a cluster (unwrapRelayed)
	relayMu sync.RWMutex
	relays  map[netip.Addr]bool
}

type flowListener struct {
	kind     string
	addr     string
	conn     *net.UDPConn
	errors   uint64
	lastWarn time.Time
}

// parseListenAddresses returns the ip:port addresses of a pfflow listen
// setting: a list (pfconfig splits it on commas) or a comma-separated string.
func parseListenAddresses(v interface{}) ([]string, error) {
	var items []string
	switch t := v.(type) {
	case nil:
		return nil, nil
	case string:
		items = strings.Split(t, ",")
	case []interface{}:
		for _, i := range t {
			if s, ok := i.(string); ok {
				items = append(items, s)
			}
		}
	case []string:
		items = t
	default:
		return nil, fmt.Errorf("unsupported listen addresses %v", v)
	}

	var addrs []string
	for _, a := range items {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}

		if _, err := netip.ParseAddrPort(a); err != nil {
			return nil, fmt.Errorf("invalid listen address %q, expected ip:port: %w", a, err)
		}

		addrs = append(addrs, a)
	}

	return addrs, nil
}

func newFlowReceiver(sflowAddrs, netflowAddrs []string, out func(*PfFlows) bool) (*flowReceiver, error) {
	var cfg *protoproducer.ProducerConfig
	compiled, err := cfg.Compile()
	if err != nil {
		return nil, err
	}

	p, err := protoproducer.CreateProtoProducer(compiled, protoproducer.CreateSamplingSystem)
	if err != nil {
		return nil, err
	}

	r := &flowReceiver{producer: p, out: out, now: time.Now}
	for _, a := range sflowAddrs {
		r.listeners = append(r.listeners, &flowListener{kind: flowListenerSFlow, addr: a})
	}

	for _, a := range netflowAddrs {
		r.listeners = append(r.listeners, &flowListener{kind: flowListenerNetFlow, addr: a})
	}

	return r, nil
}

// start opens the UDP sockets and starts reading them. A socket that can't be
// opened is logged and skipped: the other ones still run.
func (r *flowReceiver) start(ctx context.Context) int {
	started := 0
	for _, l := range r.listeners {
		udpAddr, err := net.ResolveUDPAddr("udp", l.addr)
		if err != nil {
			log.LogErrorf(ctx, "pfflow_receiver: invalid %s listen address %s: %s", l.kind, l.addr, err)
			continue
		}

		conn, err := net.ListenUDP("udp", udpAddr)
		if err != nil {
			log.LogErrorf(ctx, "pfflow_receiver: unable to listen for %s on %s: %s", l.kind, l.addr, err)
			continue
		}

		// large enough for the bursts of a busy exporter
		_ = conn.SetReadBuffer(4 << 20)
		l.conn = conn
		started++
		log.LogInfof(ctx, "pfflow_receiver: receiving %s on %s", l.kind, l.addr)
		r.wg.Add(1)
		go func(l *flowListener) {
			defer r.wg.Done()
			r.readLoop(ctx, l)
		}(l)
	}

	return started
}

// stop closes the sockets and returns once no listener hands flows over any
// more: the flow pipeline can then be drained (DrainFlowPipeline closes the
// fingerprinting channel).
func (r *flowReceiver) stop() {
	for _, l := range r.listeners {
		if l.conn != nil {
			l.conn.Close()
		}
	}

	r.wg.Wait()
}

func (r *flowReceiver) readLoop(ctx context.Context, l *flowListener) {
	buf := make([]byte, flowListenerBufferSize)
	for {
		n, src, err := l.conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return
			}

			log.LogErrorf(ctx, "pfflow_receiver: %s listener %s: %s", l.kind, l.addr, err)
			continue
		}

		payload := buf[:n]
		if flowrelay.IsWrapped(payload) {
			// forwarded by pfudpproxy with the exporter's address
			src, payload, err = r.unwrapRelayed(src, payload)
		}

		var flows *PfFlows
		if err == nil {
			flows, err = r.decode(l.kind, payload, src)
		}

		if err != nil {
			l.errors++
			if r.now().Sub(l.lastWarn) >= flowListenerWarnEvery {
				l.lastWarn = r.now()
				log.LogWarnf(ctx, "pfflow_receiver: %s datagram from %s not decoded (%d so far on %s): %s", l.kind, src.Addr().Unmap(), l.errors, l.addr, err)
			}

			// counted for the exporter in flow_exporter.errors
			if !r.out(decodeErrorFlows(l.kind, payload, src.Addr().Unmap())) {
				return
			}

			continue
		}

		if flows == nil {
			// NetFlow v9 / IPFIX templates only, nothing to hand over
			continue
		}

		if !r.out(flows) {
			return
		}
	}
}

// errUntrustedRelay: a datagram wrapped by pfudpproxy from an address that is
// not a cluster member's (it could pose as any exporter)
var errUntrustedRelay = errors.New("relayed datagram from an address that is not a cluster member")

// unwrapRelayed returns the exporter's address and datagram of a datagram
// pfudpproxy forwarded, when it comes from a cluster member.
func (r *flowReceiver) unwrapRelayed(src netip.AddrPort, b []byte) (netip.AddrPort, []byte, error) {
	r.relayMu.RLock()
	trusted := r.relays[src.Addr().Unmap()]
	r.relayMu.RUnlock()
	if !trusted {
		return src, b, errUntrustedRelay
	}

	exporter, payload, err := flowrelay.Unwrap(b)
	if err != nil {
		return src, b, err
	}

	return exporter, payload, nil
}

// setRelays sets the addresses pfudpproxy forwards from (the cluster
// members): their wrapped datagrams are accepted.
func (r *flowReceiver) setRelays(addrs []netip.Addr) {
	relays := make(map[netip.Addr]bool, len(addrs))
	for _, a := range addrs {
		relays[a.Unmap()] = true
	}

	r.relayMu.Lock()
	r.relays = relays
	r.relayMu.Unlock()
}

func (r *flowReceiver) templatesFor(exporter string) netflow.NetFlowTemplateSystem {
	if t, ok := r.templates.Load(exporter); ok {
		return t.(netflow.NetFlowTemplateSystem)
	}

	t, _ := r.templates.LoadOrStore(exporter, netflow.CreateTemplateSystem())
	return t.(netflow.NetFlowTemplateSystem)
}

// decode turns one datagram into the PfFlows of its flow records; nil when it
// has none (counters only, templates only).
func (r *flowReceiver) decode(kind string, payload []byte, src netip.AddrPort) (flows *PfFlows, err error) {
	// the datagrams are untrusted: a decoder bug must not stop the receiver
	defer func() {
		if p := recover(); p != nil {
			flows, err = nil, fmt.Errorf("%w: %v", errDecoderPanic, p)
		}
	}()

	received := r.now()
	args := &producer.ProduceArgs{Src: src, SamplerAddress: src.Addr().Unmap(), TimeReceived: received}
	var msg interface{}
	switch kind {
	case flowListenerSFlow:
		if err := checkSFlowDatagram(payload); err != nil {
			return nil, err
		}

		var p sflow.Packet
		if err := sflow.DecodeMessageVersion(bytes.NewBuffer(payload), &p); err != nil {
			return nil, err
		}

		msg = &p
	case flowListenerNetFlow:
		if len(payload) < 2 {
			return nil, errors.New("datagram too short")
		}

		switch version := binary.BigEndian.Uint16(payload[:2]); version {
		case flowTypeNetFlowV5:
			var p netflowlegacy.PacketNetFlowV5
			if err := netflowlegacy.DecodeMessageVersion(bytes.NewBuffer(payload), &p); err != nil {
				return nil, err
			}

			msg = &p
		case flowTypeNetFlowV9, flowTypeIPFIX:
			var v9 netflow.NFv9Packet
			var ipfix netflow.IPFIXPacket
			if err := netflow.DecodeMessageVersion(bytes.NewBuffer(payload), r.templatesFor(src.Addr().Unmap().String()), &v9, &ipfix); err != nil {
				return nil, err
			}

			if version == flowTypeNetFlowV9 {
				msg = &v9
			} else {
				msg = &ipfix
			}
		default:
			return nil, fmt.Errorf("unsupported NetFlow version %d", version)
		}
	default:
		return nil, fmt.Errorf("unknown listener kind %s", kind)
	}

	msgs, err := r.producer.Produce(msg, args)
	defer r.producer.Commit(msgs)
	if err != nil {
		return nil, err
	}

	return messagesToPfFlows(msgs, src.Addr().Unmap(), received), nil
}

// messagesToPfFlows converts the flow messages of one datagram. The flows
// without both IP addresses (ARP, other non-IP frames) are left out: pfflow
// only handles TCP, UDP and ICMP.
func messagesToPfFlows(msgs []producer.ProducerMessage, from netip.Addr, received time.Time) *PfFlows {
	var header *PfFlowHeader
	flows := make([]PfFlow, 0, len(msgs))
	for _, m := range msgs {
		pm, ok := m.(*protoproducer.ProtoProducerMessage)
		if !ok {
			continue
		}

		fm := &pm.FlowMessage
		if header == nil {
			header = &PfFlowHeader{
				AgentAddr: agentAddr(fm.SamplerAddress, from),
				Timestamp: uint64(received.Unix()),
				FlowSeq:   fm.SequenceNum,
				FlowType:  pfFlowType(fm.Type),
			}
		}

		f, ok := flowMessageToPfFlow(fm, received)
		if ok {
			flows = append(flows, f)
		}
	}

	if header == nil || len(flows) == 0 {
		return nil
	}

	return &PfFlows{Header: *header, Flows: &flows, Source: FlowSourceListener}
}

// decodeErrorFlows reports a datagram that couldn't be decoded, for its
// exporter (the UDP source): no flow, one error. The flow type is the one of
// the listener, or the NetFlow version of the datagram when it is a known one.
func decodeErrorFlows(kind string, payload []byte, from netip.Addr) *PfFlows {
	flowType := uint16(flowTypeSFlow)
	if kind == flowListenerNetFlow {
		flowType = 0
		if len(payload) >= 2 {
			switch v := binary.BigEndian.Uint16(payload[:2]); v {
			case flowTypeNetFlowV5, flowTypeNetFlowV9, flowTypeIPFIX:
				flowType = v
			}
		}
	}

	return &PfFlows{
		Header: PfFlowHeader{AgentAddr: from, FlowType: flowType},
		Flows:  &[]PfFlow{},
		Source: FlowSourceListener,
		Errors: 1,
	}
}

func agentAddr(sampler []byte, from netip.Addr) netip.Addr {
	if a, ok := netip.AddrFromSlice(sampler); ok && a.IsValid() && !a.Unmap().IsUnspecified() {
		return a.Unmap()
	}

	return from
}

func pfFlowType(t flowpb.FlowMessage_FlowType) uint16 {
	switch t {
	case flowpb.FlowMessage_SFLOW_5:
		return flowTypeSFlow
	case flowpb.FlowMessage_NETFLOW_V5:
		return flowTypeNetFlowV5
	case flowpb.FlowMessage_NETFLOW_V9:
		return flowTypeNetFlowV9
	case flowpb.FlowMessage_IPFIX:
		return flowTypeIPFIX
	}

	return 0
}

func flowMessageToPfFlow(fm *flowpb.FlowMessage, received time.Time) (PfFlow, bool) {
	src, okSrc := netip.AddrFromSlice(fm.SrcAddr)
	dst, okDst := netip.AddrFromSlice(fm.DstAddr)
	if !okSrc || !okDst {
		return PfFlow{}, false
	}

	start, end := nsToUnix(fm.TimeFlowStartNs, received), nsToUnix(fm.TimeFlowEndNs, received)
	return PfFlow{
		SamplingRate: uint32(min(fm.SamplingRate, uint64(^uint32(0)))),
		IcmpType:     uint8(fm.IcmpType),
		// only the sFlow sampled header carries the ICMP type for sure (for
		// NetFlow/IPFIX, 0 is both "echo reply" and "not exported")
		HasIcmpType:     fm.Proto == 1 && fm.Type == flowpb.FlowMessage_SFLOW_5,
		SrcIp:           src.Unmap(),
		DstIp:           dst.Unmap(),
		NextAddr:        addrOrZero(fm.NextHop),
		SrcMac:          formatMac(fm.SrcMac),
		DstMac:          formatMac(fm.DstMac),
		StartTime:       start,
		EndTime:         end,
		PacketCount:     fm.Packets,
		ByteCount:       uint32(min(fm.Bytes, uint64(^uint32(0)))),
		SrcPort:         uint16(fm.SrcPort),
		DstPort:         uint16(fm.DstPort),
		SnmpIndexInput:  uint16(fm.InIf),
		SnmpIndexOutput: uint16(fm.OutIf),
		SrcAS:           uint16(fm.SrcAs),
		DstAS:           uint16(fm.DstAs),
		TCPFlags:        uint8(fm.TcpFlags),
		Proto:           uint8(fm.Proto),
		SrcMask:         uint8(fm.SrcNet),
		DstMask:         uint8(fm.DstNet),
		ToS:             uint8(fm.IpTos),
	}, true
}

func addrOrZero(b []byte) netip.Addr {
	if a, ok := netip.AddrFromSlice(b); ok {
		return a.Unmap()
	}

	return netip.Addr{}
}

// nsToUnix returns the Unix time in seconds of a flow time in nanoseconds, the
// reception time when the exporter didn't give one.
func nsToUnix(ns uint64, received time.Time) int64 {
	if ns == 0 {
		return received.Unix()
	}

	return int64(ns / uint64(time.Second))
}

// formatMac formats a MAC address carried as an integer (goflow2), "" for none.
func formatMac(m uint64) string {
	if m == 0 {
		return ""
	}

	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x",
		byte(m>>40), byte(m>>32), byte(m>>24), byte(m>>16), byte(m>>8), byte(m))
}
