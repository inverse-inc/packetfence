package main

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/inverse-inc/go-utils/log"
)

const (
	// MaxUDPPacketSize is the maximum size of a UDP packet we'll handle
	MaxUDPPacketSize = 65535
	// ReadTimeout is the timeout for reading from UDP connections
	ReadTimeout = 100 * time.Millisecond
)

// UDPProxy handles forwarding UDP packets to healthy backends.
type UDPProxy struct {
	config *ProxyConfig
	lb     *LoadBalancer
	// receiverLB, when set, is used for the ports of pfflow_receiver
	// (config.ReceiverPorts): the members where it runs (receiver.go)
	receiverLB *LoadBalancer
	listeners  []*net.UDPConn
	mu         sync.RWMutex
	running    bool
	stopChan   chan struct{}
	wg         sync.WaitGroup

	// fwdConn is a shared unbound UDP connection used by all forwarders.
	// Because it is not bound to a specific destination, WriteToUDP can
	// send to any backend without opening a new socket per packet.
	fwdConn *net.UDPConn

	// listenUDPFunc is the function used to create UDP sockets.
	// Defaults to net.ListenUDP; override in tests to inject failures.
	listenUDPFunc func(network string, laddr *net.UDPAddr) (*net.UDPConn, error)

	// addrCache maps "ip:port" to a resolved *net.UDPAddr so we don't
	// call ResolveUDPAddr on every packet.
	addrCache   map[string]*net.UDPAddr
	addrCacheMu sync.RWMutex
}

// NewUDPProxy creates a new UDP proxy.
func NewUDPProxy(config *ProxyConfig, lb *LoadBalancer) *UDPProxy {
	return &UDPProxy{
		config:        config,
		lb:            lb,
		stopChan:      make(chan struct{}),
		addrCache:     make(map[string]*net.UDPAddr),
		listenUDPFunc: net.ListenUDP,
	}
}

// Start begins listening on all configured VIP:port combinations and forwarding packets.
func (p *UDPProxy) Start(ctx context.Context) {
	p.mu.Lock()
	if p.running {
		p.mu.Unlock()
		return
	}
	p.running = true
	p.stopChan = make(chan struct{})
	config := p.config
	p.mu.Unlock()

	log.LoggerWContext(ctx).Info("Starting UDP proxy")

	// Open a single unbound UDP socket for all outbound forwarding.
	fwd, err := p.listenUDPFunc("udp", nil)
	if err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("Failed to open forwarding socket: %s", err.Error()))
		p.mu.Lock()
		p.running = false
		p.mu.Unlock()
		return
	}
	p.fwdConn = fwd

	ports := append([]int{}, config.Ports...)
	if p.receiverLB != nil {
		ports = append(ports, config.ReceiverPorts...)
	}

	for _, port := range ports {
		p.wg.Add(1)
		go func(port int) {
			defer p.wg.Done()
			p.listenAndForward(ctx, config.VIPAddress, port)
		}(port)
	}
}

// SetReceiverLoadBalancer forwards the ports of pfflow_receiver with lb,
// before Start.
func (p *UDPProxy) SetReceiverLoadBalancer(lb *LoadBalancer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.receiverLB = lb
}

// lbFor returns the load balancer of a port: the receiver's for its ports.
func (p *UDPProxy) lbFor(port int) *LoadBalancer {
	if p.isReceiverPort(port) {
		p.mu.RLock()
		defer p.mu.RUnlock()
		return p.receiverLB
	}

	return p.lb
}

// isReceiverPort tells whether port is forwarded to pfflow_receiver.
func (p *UDPProxy) isReceiverPort(port int) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.receiverLB == nil {
		return false
	}

	for _, rp := range p.config.ReceiverPorts {
		if rp == port {
			return true
		}
	}

	return false
}

// Stop gracefully stops the UDP proxy.
func (p *UDPProxy) Stop(ctx context.Context) {
	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		return
	}
	p.running = false
	close(p.stopChan)
	listeners := p.listeners
	p.listeners = nil
	p.mu.Unlock()

	// Close all listeners
	for _, listener := range listeners {
		if listener != nil {
			listener.Close()
		}
	}

	// Close the shared forwarding socket
	if p.fwdConn != nil {
		p.fwdConn.Close()
	}

	// Wait for all goroutines to finish
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		log.LoggerWContext(ctx).Info("UDP proxy stopped gracefully")
	case <-ctx.Done():
		log.LoggerWContext(ctx).Warn("UDP proxy shutdown timed out")
	}
}

// UpdateConfig updates the proxy configuration.
// If the VIP address changed, listeners will be restarted.
func (p *UDPProxy) UpdateConfig(ctx context.Context, newConfig *ProxyConfig) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if fmt.Sprint(p.config.ReceiverPorts) != fmt.Sprint(newConfig.ReceiverPorts) {
		log.LoggerWContext(ctx).Warn(fmt.Sprintf("pfflow_receiver ports changed from %v to %v - service restart required to listen on them",
			p.config.ReceiverPorts, newConfig.ReceiverPorts))
		// keep forwarding the ports listened on
		newConfig.ReceiverPorts = p.config.ReceiverPorts
	}

	if p.config.VIPAddress != newConfig.VIPAddress {
		log.LoggerWContext(ctx).Info(fmt.Sprintf("VIP address changed from %s to %s",
			p.config.VIPAddress, newConfig.VIPAddress))
		// VIP change would require restarting listeners
		// For now, just update the config and log a warning
		log.LoggerWContext(ctx).Warn("VIP address change detected - service restart recommended")
	}

	p.config = newConfig

	// Flush the address cache so stale entries don't survive a backend change.
	p.addrCacheMu.Lock()
	p.addrCache = make(map[string]*net.UDPAddr)
	p.addrCacheMu.Unlock()
}

// listenAndForward listens on vip:port and forwards packets to healthy backends.
func (p *UDPProxy) listenAndForward(ctx context.Context, vip string, port int) {
	addr := fmt.Sprintf("%s:%d", vip, port)

	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("Failed to resolve UDP address %s: %s", addr, err.Error()))
		return
	}

	conn, err := p.listenUDPFunc("udp", udpAddr)
	if err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("Failed to listen on %s: %s", addr, err.Error()))
		return
	}

	p.mu.Lock()
	if !p.running {
		p.mu.Unlock()
		conn.Close()
		return
	}
	p.listeners = append(p.listeners, conn)
	p.mu.Unlock()

	log.LoggerWContext(ctx).Info(fmt.Sprintf("Listening on %s", addr))

	buf := make([]byte, MaxUDPPacketSize)

	for {
		select {
		case <-p.stopChan:
			return
		case <-ctx.Done():
			return
		default:
			// Set read deadline to allow periodic checking of stop signal
			conn.SetReadDeadline(time.Now().Add(ReadTimeout))

			n, srcAddr, err := conn.ReadFromUDP(buf)
			if err != nil {
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					// Timeout is expected, continue to check stop signal
					continue
				}
				// Check if we're shutting down
				select {
				case <-p.stopChan:
					return
				case <-ctx.Done():
					return
				default:
					log.LoggerWContext(ctx).Error(fmt.Sprintf("Error reading from %s: %s", addr, err.Error()))
					continue
				}
			}

			log.LoggerWContext(ctx).Debug(fmt.Sprintf("Received %d bytes from %s on %s", n, srcAddr.String(), addr))

			// Forward the packet to the primary healthy backend
			p.forwardPacket(ctx, buf[:n], srcAddr, port)
		}
	}
}

// resolveAddr returns a cached *net.UDPAddr for the given key (ip:port),
// resolving and caching it on the first call.
func (p *UDPProxy) resolveAddr(key string) (*net.UDPAddr, error) {
	p.addrCacheMu.RLock()
	addr, ok := p.addrCache[key]
	p.addrCacheMu.RUnlock()
	if ok {
		return addr, nil
	}

	addr, err := net.ResolveUDPAddr("udp", key)
	if err != nil {
		return nil, err
	}

	p.addrCacheMu.Lock()
	p.addrCache[key] = addr
	p.addrCacheMu.Unlock()
	return addr, nil
}

// forwardPacket forwards a UDP packet to the primary healthy backend.
func (p *UDPProxy) forwardPacket(ctx context.Context, data []byte, srcAddr *net.UDPAddr, port int) {
	backend := p.lbFor(port).GetPrimary()
	if backend == nil {
		log.LoggerWContext(ctx).Debug("No healthy backend available, dropping packet")
		return
	}

	// Resolve (or retrieve from cache) the destination address
	dstKey := fmt.Sprintf("%s:%d", backend.ManagementIP, port)
	udpDstAddr, err := p.resolveAddr(dstKey)
	if err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("Failed to resolve destination address %s: %s",
			dstKey, err.Error()))
		return
	}

	// pfflow_receiver: with the exporter's address (receiver.go)
	if p.isReceiverPort(port) {
		bp := relayBuffers.Get().(*[]byte)
		defer relayBuffers.Put(bp)
		wrapped, werr := wrapForReceiver((*bp)[:0], srcAddr, data)
		if werr != nil {
			log.LoggerWContext(ctx).Debug(fmt.Sprintf("Dropping a datagram from %s for pfflow_receiver: %s", srcAddr, werr))
			return
		}
		*bp = wrapped
		data = wrapped
	}

	// Use the shared unbound socket to send to the backend
	_, err = p.fwdConn.WriteToUDP(data, udpDstAddr)
	if err != nil {
		log.LoggerWContext(ctx).Error(fmt.Sprintf("Failed to forward packet to %s: %s",
			dstKey, err.Error()))
		return
	}

	log.LoggerWContext(ctx).Debug(fmt.Sprintf("Forwarded %d bytes from %s to %s",
		len(data), srcAddr.String(), dstKey))
}
