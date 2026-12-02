package maint

// pfflow_receiver: PacketFence's own flow receiver (sFlow, NetFlow v5/v9,
// IPFIX, pfflow_listener.go) as a maintenance task of its own, run on every
// cluster member (local=1), so that it fits the cluster like the Fingerbank
// collector:
//
//	exporter -> VIP (pfudpproxy) -> a healthy member's pfflow_receiver
//	         -> Kafka (pfflow's read topic) -> pfflow (one member) -> database
//
// On a standalone server the receiver hands the flows directly to pfflow
// (output direct: no Kafka needed). In a cluster it writes them to pfflow's
// read topic, with pfflow's Kafka settings (output kafka): pfflow aggregates
// them in one place and Kafka keeps them while pfflow moves to another member.
//
// It binds its listen addresses; in a cluster, a wildcard address (0.0.0.0,
// ::) stands for every address of the member except the virtual IPs, where
// pfudpproxy listens. A TCP port (health_port) tells pfudpproxy the receiver
// runs.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
	"github.com/robfig/cron/v3"
	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/compress"
)

const (
	ReceiverOutputAuto   = "auto"
	ReceiverOutputDirect = "direct"
	ReceiverOutputKafka  = "kafka"
	// the default health_port of the receiver, checked by pfudpproxy
	DefaultReceiverHealthPort = 4724
	// at most one warning this often about flows the receiver couldn't hand over
	receiverDropWarnEvery = time.Minute
)

type PfFlowReceiverJob struct {
	Task
	SFlowListen   []string
	NetFlowListen []string
	Output        string
	HealthPort    int
}

func NewPfFlowReceiverJob(config map[string]interface{}) JobSetupConfig {
	output := defaultFromConfig(config, "output", ReceiverOutputAuto)
	switch output {
	case ReceiverOutputAuto, ReceiverOutputDirect, ReceiverOutputKafka:
	default:
		log.LogErrorf(context.Background(), "pfflow_receiver: invalid output %q, using %q", output, ReceiverOutputAuto)
		output = ReceiverOutputAuto
	}

	return &PfFlowReceiverJob{
		Task:          SetupTask(config),
		SFlowListen:   listenSetting(config, "sflow_listen"),
		NetFlowListen: listenSetting(config, "netflow_listen"),
		Output:        output,
		HealthPort:    defaultIntConfig(config, "health_port", DefaultReceiverHealthPort),
	}
}

// the receiver runs until pfcron stops, like pfflow (see startSchedule)
var pfflowReceiverSchedule startSchedule

func (j *PfFlowReceiverJob) Schedule() cron.Schedule {
	return &pfflowReceiverSchedule
}

// listenSetting returns the addresses of a listen setting, logging an invalid one.
func listenSetting(config map[string]interface{}, name string) []string {
	addrs, err := parseListenAddresses(config[name])
	if err != nil {
		log.LogErrorf(context.Background(), "pfflow_receiver: %s ignored: %s", name, err)
		return nil
	}

	return addrs
}

// resolveReceiverOutput returns the output of the receiver: auto is kafka in
// a cluster, direct otherwise.
func resolveReceiverOutput(output string, cluster bool) string {
	if output != ReceiverOutputAuto {
		return output
	}

	if cluster {
		return ReceiverOutputKafka
	}

	return ReceiverOutputDirect
}

// expandListenAddresses returns the addresses to bind. In a cluster, a
// wildcard address stands for each local address of its family except the
// virtual IPs (pfudpproxy listens on the VIP with the same ports) and the
// link-local ones; outside a cluster it is bound as is.
func expandListenAddresses(addrs []string, cluster bool, local []netip.Addr, vips map[netip.Addr]bool) []string {
	var out []string
	seen := map[string]bool{}
	add := func(a string) {
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}

	for _, a := range addrs {
		ap, err := netip.ParseAddrPort(a)
		if err != nil || !cluster || !ap.Addr().IsUnspecified() {
			add(a)
			continue
		}

		for _, l := range local {
			l = l.Unmap()
			if vips[l] || l.IsLinkLocalUnicast() || l.Is4() != ap.Addr().Is4() {
				continue
			}

			add(netip.AddrPortFrom(l, ap.Port()).String())
		}
	}

	return out
}

// localAddresses returns the addresses of the interfaces of the server.
func localAddresses() []netip.Addr {
	ifaddrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}

	var out []netip.Addr
	for _, ia := range ifaddrs {
		if p, err := netip.ParsePrefix(ia.String()); err == nil {
			out = append(out, p.Addr())
		}
	}

	return out
}

// clusterVIPs returns the virtual IPs of the cluster on the interfaces of the server.
// clusterRelays returns the addresses pfudpproxy can forward from: the
// management addresses of the members, the virtual IPs and the addresses of
// this member (pfudpproxy forwards from an unbound socket, the kernel picks
// the source address).
func clusterRelays(ctx context.Context, vips map[netip.Addr]bool, local []netip.Addr) []netip.Addr {
	var servers pfconfigdriver.AllClusterServers
	pfconfigdriver.FetchDecodeSocketCache(ctx, &servers)
	var ips []string
	for _, s := range servers.Element {
		ips = append(ips, s.ManagementIp)
	}

	return relayAddresses(ips, vips, local)
}

func relayAddresses(memberIPs []string, vips map[netip.Addr]bool, local []netip.Addr) []netip.Addr {
	seen := map[netip.Addr]bool{}
	var out []netip.Addr
	add := func(a netip.Addr) {
		a = a.Unmap()
		if a.IsValid() && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}

	for _, ip := range memberIPs {
		if a, err := netip.ParseAddr(strings.TrimSpace(ip)); err == nil {
			add(a)
		}
	}

	for a := range vips {
		add(a)
	}

	for _, a := range local {
		add(a)
	}

	return out
}

func clusterVIPs(ctx context.Context) map[netip.Addr]bool {
	vips := map[netip.Addr]bool{}
	ifaces, err := net.Interfaces()
	if err != nil {
		return vips
	}

	clusterNS := "config::Pf(CLUSTER," + pfconfigdriver.FindClusterName(ctx) + ")"
	for _, iface := range ifaces {
		var conf pfconfigdriver.NetInterface
		conf.PfconfigNS = clusterNS
		conf.PfconfigHashNS = "interface " + iface.Name
		if err := pfconfigdriver.FetchDecodeSocket(ctx, &conf); err != nil || conf.Ip == "" {
			continue
		}

		if a, err := netip.ParseAddr(conf.Ip); err == nil {
			vips[a.Unmap()] = true
		}
	}

	return vips
}

// localFlowSink hands flows to the pfflow aggregator of this process, when
// pfflow runs here (registered by PfFlowJob.Run). The receiver delivers
// under the read lock; pfflow takes the write lock to unregister before it
// drains the pipeline (DrainFlowPipeline closes the channels).
var localFlowSink struct {
	sync.RWMutex
	deliver func(*PfFlows) bool
}

func setLocalFlowSink(deliver func(*PfFlows) bool) {
	localFlowSink.Lock()
	localFlowSink.deliver = deliver
	localFlowSink.Unlock()
}

// deliverLocal hands flows to pfflow, false when it doesn't run here.
func deliverLocal(p *PfFlows) bool {
	localFlowSink.RLock()
	defer localFlowSink.RUnlock()
	if localFlowSink.deliver == nil {
		return false
	}

	return localFlowSink.deliver(p)
}

// dropCounter counts the flows the receiver couldn't hand over, with a warning at most every receiverDropWarnEvery.
type dropCounter struct {
	n        atomic.Uint64
	mu       sync.Mutex
	lastWarn time.Time
}

func (d *dropCounter) drop(ctx context.Context, why string) {
	n := d.n.Add(1)
	d.mu.Lock()
	defer d.mu.Unlock()
	if time.Since(d.lastWarn) >= receiverDropWarnEvery {
		d.lastWarn = time.Now()
		log.LogWarnf(ctx, "pfflow_receiver: flows dropped (%d so far): %s", n, why)
	}
}

// kafkaFlowWriter writes the flows to pfflow's read topic, as the Fingerbank
// collector does (JSON PfFlows), with the receiver's fields.
func kafkaFlowWriter(pfflow map[string]interface{}) (*kafka.Writer, error) {
	brokers, _ := pfflow["kafka_brokers"].([]interface{})
	topic := defaultFromConfig(pfflow, "read_topic", "")
	if len(brokers) == 0 || topic == "" {
		return nil, fmt.Errorf("the pfflow task has no kafka_brokers or read_topic")
	}

	options := KafkaSubmiterOptions{
		Username: defaultFromConfig(pfflow, "kafka_user", ""),
		Password: defaultFromConfig(pfflow, "kafka_pass", ""),
	}

	return &kafka.Writer{
		Addr:                   kafka.TCP(interfaceArrayToStringArray(brokers)...),
		Topic:                  topic,
		Balancer:               &kafka.LeastBytes{},
		BatchSize:              100,
		BatchTimeout:           time.Second,
		WriteTimeout:           10 * time.Second,
		RequiredAcks:           kafka.RequireOne,
		Async:                  true,
		Compression:            compress.None,
		Transport:              options.Transport(),
		AllowAutoTopicCreation: true,
	}, nil
}

// healthListener accepts and closes TCP connections on port, so that
// pfudpproxy knows the receiver runs on this member.
func healthListener(ctx context.Context, port int) net.Listener {
	if port <= 0 {
		return nil
	}

	l, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		log.LogErrorf(ctx, "pfflow_receiver: unable to open the health port %d: %s", port, err)
		return nil
	}

	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}

			c.Close()
		}
	}()

	return l
}

func (j *PfFlowReceiverJob) Run() {
	ctx := log.LoggerNewContext(shutdownCtx)
	pfflowReceiverSchedule.markStarted()
	if len(j.SFlowListen) == 0 && len(j.NetFlowListen) == 0 {
		log.LogInfof(ctx, "pfflow_receiver: no sflow_listen nor netflow_listen address, not receiving")
		return
	}

	cluster := pfconfigdriver.GetClusterSummary(ctx).ClusterEnabled == 1
	output := resolveReceiverOutput(j.Output, cluster)
	var vips map[netip.Addr]bool
	var local []netip.Addr
	if cluster {
		vips, local = clusterVIPs(ctx), localAddresses()
	}

	sflowAddrs := expandListenAddresses(j.SFlowListen, cluster, local, vips)
	netflowAddrs := expandListenAddresses(j.NetFlowListen, cluster, local, vips)

	var drops dropCounter
	var out func(*PfFlows) bool
	var writer *kafka.Writer
	switch output {
	case ReceiverOutputKafka:
		w, err := kafkaFlowWriter(GetMaintenanceConfig(ctx)["pfflow"].(map[string]interface{}))
		if err != nil {
			log.LogErrorf(ctx, "pfflow_receiver: output kafka: %s; not receiving", err)
			return
		}

		w.Completion = func(messages []kafka.Message, err error) {
			if err != nil {
				for range messages {
					drops.drop(ctx, "Kafka: "+err.Error())
				}
			}
		}

		writer = w
		out = func(p *PfFlows) bool {
			data, err := json.Marshal(p)
			if err != nil {
				drops.drop(ctx, err.Error())
				return true
			}

			if err := writer.WriteMessages(ctx, kafka.Message{Value: data}); err != nil {
				if ctx.Err() != nil {
					return false
				}

				drops.drop(ctx, "Kafka: "+err.Error())
			}

			return true
		}
	default:
		out = func(p *PfFlows) bool {
			if ctx.Err() != nil {
				return false
			}

			if !deliverLocal(p) {
				drops.drop(ctx, "output direct and the pfflow task doesn't run here (enable it, or use output kafka)")
			}

			return true
		}
	}

	r, err := newFlowReceiver(sflowAddrs, netflowAddrs, out)
	if err != nil {
		log.LogErrorf(ctx, "pfflow_receiver: unable to create the receiver: %s", err)
		return
	}

	if cluster {
		// pfudpproxy forwards the exporters' datagrams from these addresses
		relays := clusterRelays(ctx, vips, local)
		r.setRelays(relays)
		log.LogInfof(ctx, "pfflow_receiver: accepting the datagrams pfudpproxy forwards from %v", relays)
	}

	if r.start(ctx) == 0 {
		log.LogErrorf(ctx, "pfflow_receiver: no listener could be opened")
		if writer != nil {
			writer.Close()
		}

		return
	}

	log.LogInfof(ctx, "pfflow_receiver: output %s", output)
	health := healthListener(ctx, j.HealthPort)
	<-shutdownCtx.Done()
	if health != nil {
		health.Close()
	}

	r.stop()
	if writer != nil {
		// flushes the messages still batched
		if err := writer.Close(); err != nil {
			log.LogErrorf(ctx, "pfflow_receiver: closing the Kafka writer: %s", err)
		}
	}

	log.LogInfof(ctx, "pfflow_receiver stopped")
}
