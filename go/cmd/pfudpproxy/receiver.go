package main

// PacketFence's own flow receiver (maintenance task pfflow_receiver, run on
// every member): pfudpproxy also listens on its ports on the VIP and forwards
// them to the first member where the receiver runs. Its health is checked
// apart from the Fingerbank collector's: a TCP connection to the receiver's
// health_port.

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/inverse-inc/go-utils/log"
	"github.com/inverse-inc/go-utils/sharedutils"
	"github.com/inverse-inc/packetfence/go/common/flowrelay"
	"github.com/inverse-inc/packetfence/go/pfconfigdriver"
)

// DefaultReceiverHealthPort is the default health_port of pfflow_receiver
const DefaultReceiverHealthPort = 4724

// receiverPorts returns the UDP ports of an enabled pfflow_receiver task
// (sflow_listen, netflow_listen), without the ones of the Fingerbank collector,
// and its health port.
func receiverPorts(task map[string]interface{}, collectorPorts []int) ([]int, int) {
	if task == nil {
		return nil, 0
	}

	status, _ := task["status"].(string)
	if !sharedutils.IsEnabled(status) {
		return nil, 0
	}

	reserved := map[int]bool{}
	for _, p := range collectorPorts {
		reserved[p] = true
	}

	seen := map[int]bool{}
	var ports []int
	for _, setting := range []string{"sflow_listen", "netflow_listen"} {
		var addrs []string
		switch v := task[setting].(type) {
		case string:
			addrs = strings.Split(v, ",")
		case []interface{}:
			for _, a := range v {
				if s, ok := a.(string); ok {
					addrs = append(addrs, s)
				}
			}
		}

		for _, a := range addrs {
			ap, err := netip.ParseAddrPort(strings.TrimSpace(a))
			if err != nil || ap.Port() == 0 {
				continue
			}

			port := int(ap.Port())
			if !reserved[port] && !seen[port] {
				seen[port] = true
				ports = append(ports, port)
			}
		}
	}

	sort.Ints(ports)
	healthPort := DefaultReceiverHealthPort
	switch v := task["health_port"].(type) {
	case string:
		fmt.Sscanf(v, "%d", &healthPort)
	case float64:
		healthPort = int(v)
	}

	return ports, healthPort
}

// loadReceiverConfig reads the pfflow_receiver task.
func loadReceiverConfig(ctx context.Context, collectorPorts []int) ([]int, int) {
	var tasks pfconfigdriver.Cron
	if _, err := pfconfigdriver.FetchDecodeSocketCache(ctx, &tasks); err != nil {
		log.LoggerWContext(ctx).Warn("Unable to read the maintenance tasks: " + err.Error())
		return nil, 0
	}

	task, _ := tasks.Element["pfflow_receiver"].(map[string]interface{})
	ports, healthPort := receiverPorts(task, collectorPorts)
	if len(ports) > 0 {
		log.LoggerWContext(ctx).Info(fmt.Sprintf("pfflow_receiver ports %v, health port %d", ports, healthPort))
	}

	return ports, healthPort
}

// relayBuffers hold the datagrams wrapped for the receiver
var relayBuffers = sync.Pool{New: func() any {
	b := make([]byte, 0, 2048)
	return &b
}}

// wrapForReceiver prefixes a datagram with the exporter's address
// (flowrelay): the receiver sees the exporter, not this proxy.
func wrapForReceiver(dst []byte, src *net.UDPAddr, data []byte) ([]byte, error) {
	if src == nil {
		return dst, flowrelay.ErrInvalid
	}

	return flowrelay.Wrap(dst, src.AddrPort(), data)
}

// copyBackends returns copies of the backends: the load balancer of the
// receiver keeps its own health status (SetHealth writes into the backends).
func copyBackends(backends []*Backend) []*Backend {
	out := make([]*Backend, 0, len(backends))
	for _, b := range backends {
		c := *b
		c.Healthy = false
		out = append(out, &c)
	}

	return out
}

// ReceiverHealthChecker marks the members where pfflow_receiver accepts TCP
// connections on its health port as healthy.
type ReceiverHealthChecker struct {
	lb       *LoadBalancer
	port     int
	interval time.Duration
	timeout  time.Duration
	dial     func(ctx context.Context, network, address string) (net.Conn, error)
}

func NewReceiverHealthChecker(config *ProxyConfig, lb *LoadBalancer) *ReceiverHealthChecker {
	return &ReceiverHealthChecker{
		lb:       lb,
		port:     config.ReceiverHealthPort,
		interval: config.HealthCheckInterval,
		timeout:  config.HealthCheckTimeout,
		dial:     (&net.Dialer{}).DialContext,
	}
}

func (hc *ReceiverHealthChecker) Start(ctx context.Context) {
	hc.checkAll(ctx)
	ticker := time.NewTicker(hc.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			hc.checkAll(ctx)
		}
	}
}

func (hc *ReceiverHealthChecker) checkAll(ctx context.Context) {
	for _, b := range hc.lb.GetAllBackends() {
		hc.check(ctx, b)
	}
}

func (hc *ReceiverHealthChecker) check(ctx context.Context, b Backend) {
	dctx, cancel := context.WithTimeout(ctx, hc.timeout)
	defer cancel()
	conn, err := hc.dial(dctx, "tcp", net.JoinHostPort(b.ManagementIP, fmt.Sprint(hc.port)))
	healthy := err == nil
	if conn != nil {
		conn.Close()
	}

	if healthy != b.Healthy {
		if healthy {
			log.LoggerWContext(ctx).Info(fmt.Sprintf("pfflow_receiver on %s (%s) is now healthy", b.Host, b.ManagementIP))
		} else {
			log.LoggerWContext(ctx).Warn(fmt.Sprintf("pfflow_receiver on %s (%s) is now unhealthy: %v", b.Host, b.ManagementIP, err))
		}
	}

	hc.lb.SetHealth(b.Host, healthy)
}
