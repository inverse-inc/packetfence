package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/inverse-inc/go-utils/log"
)

const (
	// MaxUDPPacketSize is the maximum size of a UDP packet we'll handle
	MaxUDPPacketSize = 65535
	// maxUDPSendPayload is the largest UDP payload that fits in an IPv4
	// datagram (65535 total length - 20 byte IP header - 8 byte UDP header).
	// A framed datagram larger than this cannot be sent.
	maxUDPSendPayload = 65535 - 20 - 8
	// ReadTimeout is the timeout for reading from UDP connections
	ReadTimeout = 100 * time.Millisecond
)

// UDPProxy handles forwarding UDP packets to healthy backends.
type UDPProxy struct {
	config    *ProxyConfig
	lb        *LoadBalancer
	listeners []*net.UDPConn
	mu        sync.RWMutex
	running   bool
	stopChan  chan struct{}
	wg        sync.WaitGroup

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

	for _, port := range config.Ports {
		p.wg.Add(1)
		go func(port int) {
			defer p.wg.Done()
			p.listenAndForward(ctx, config.VIPAddress, port)
		}(port)
	}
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
			p.forwardPacket(ctx, buf[:n], srcAddr, vip, port)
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

// exporterFramePool holds the buffers in which a datagram is put behind its
// exporter address header.
var exporterFramePool = sync.Pool{
	New: func() any {
		frame := make([]byte, 0, maxExporterHeaderSize+MaxUDPPacketSize)
		return &frame
	},
}

// withExporterHeader returns data preceded by the exporter address header
// for a datagram received from srcAddr on the virtual IP vipAddr and port, in
// a buffer the caller gives back to exporterFramePool. The caller passes the
// virtual IP of the listener rather than reading the live configuration, which
// another goroutine may replace. It returns false when the header cannot be
// built: the virtual IP is not an address, it is not of the same family as the
// source, or the framed datagram would exceed the maximum UDP payload.
func (p *UDPProxy) withExporterHeader(data []byte, srcAddr *net.UDPAddr, vipAddr string, port int) (*[]byte, bool) {
	if srcAddr == nil || port <= 0 || port > 65535 {
		return nil, false
	}

	vip, err := netip.ParseAddr(vipAddr)
	if err != nil {
		return nil, false
	}

	framePtr := exporterFramePool.Get().(*[]byte)
	frame, ok := appendExporterHeader((*framePtr)[:0], srcAddr.AddrPort(), netip.AddrPortFrom(vip, uint16(port)))
	if !ok {
		exporterFramePool.Put(framePtr)
		return nil, false
	}

	// A near-maximum datagram with the header prepended would exceed the UDP
	// send limit; forward the original unchanged rather than drop it.
	if len(frame)+len(data) > maxUDPSendPayload {
		exporterFramePool.Put(framePtr)
		return nil, false
	}

	*framePtr = append(frame, data...)
	return framePtr, true
}

// forwardPacket forwards a UDP packet to the primary healthy backend. vipAddr
// is the virtual IP the listener is bound to, passed in so the packet path
// never reads the mutable configuration without the lock.
func (p *UDPProxy) forwardPacket(ctx context.Context, data []byte, srcAddr *net.UDPAddr, vipAddr string, port int) {
	backend := p.lb.GetPrimary()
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

	// Tell the collector which exporter sent the datagram, when it accepts
	// that and the datagram does not say so itself.
	if backend.ExporterHeader && !portCarriesExporter(port) {
		if framePtr, ok := p.withExporterHeader(data, srcAddr, vipAddr, port); ok {
			defer exporterFramePool.Put(framePtr)
			data = *framePtr
		} else {
			log.LoggerWContext(ctx).Debug(fmt.Sprintf("No exporter address header for the datagram from %s received on %s:%d, forwarding it unchanged",
				srcAddr.String(), vipAddr, port))
		}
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
