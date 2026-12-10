package main

import (
	"encoding/binary"
	"net/netip"
)

// NetFlow v5/v9 and IPFIX do not carry the address of their exporter: the
// collector takes it from the UDP source of the datagram. pfudpproxy sends the
// datagram on from its own address, so behind it every flow would look like it
// came from the PacketFence server. To a collector that accepts it, pfudpproxy
// therefore prepends a PROXY protocol version 2 header (the binary format
// published by HAProxy) holding the address the datagram was received from.
//
// A collector says it accepts the header from this server by answering the
// health check with exporterHeaderCapability; see HealthChecker.checkBackend.
// An older collector does not, and would discard a datagram that starts with
// the header, so it keeps receiving the datagrams unchanged.
const (
	exporterHeaderCapability      = "X-Collector-Flow-Proxy"
	exporterHeaderCapabilityValue = "proxy-v2"

	// maxExporterHeaderSize is the size of the header for IPv6 addresses
	// (16 bytes, then two addresses and two ports).
	maxExporterHeaderSize = 16 + 36
)

var proxyV2Signature = [12]byte{0x0D, 0x0A, 0x0D, 0x0A, 0x00, 0x0D, 0x0A, 0x51, 0x55, 0x49, 0x54, 0x0A}

// portCarriesExporter reports whether the datagrams of a listening port carry
// the address of their exporter themselves. sFlow datagrams do (the agent
// address), so they are relayed unchanged to every collector.
func portCarriesExporter(port int) bool {
	return port == PortSFlow
}

// appendExporterHeader appends to buf the PROXY v2 header of a datagram
// received from src on dst. It returns false, and buf unchanged, when the
// addresses cannot be put in one header (invalid, or not of the same family).
func appendExporterHeader(buf []byte, src, dst netip.AddrPort) ([]byte, bool) {
	srcAddr, dstAddr := src.Addr().Unmap(), dst.Addr().Unmap()
	if !srcAddr.IsValid() || !dstAddr.IsValid() || srcAddr.Is4() != dstAddr.Is4() {
		return buf, false
	}

	buf = append(buf, proxyV2Signature[:]...)
	// 0x21: version 2, command PROXY. 0x12 / 0x22: UDP over IPv4 / IPv6.
	// Then the length of what follows: two addresses and two ports.
	if srcAddr.Is4() {
		buf = append(buf, 0x21, 0x12, 0, 12)
	} else {
		buf = append(buf, 0x21, 0x22, 0, 36)
	}

	buf = append(buf, srcAddr.AsSlice()...)
	buf = append(buf, dstAddr.AsSlice()...)
	buf = binary.BigEndian.AppendUint16(buf, src.Port())
	buf = binary.BigEndian.AppendUint16(buf, dst.Port())
	return buf, true
}
