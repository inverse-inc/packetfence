// Package flowrelay carries the address of a flow exporter through
// pfudpproxy: in a cluster, pfudpproxy receives the exporters' datagrams on
// the virtual IP and forwards them to a member from its own address, so the
// member would see every exporter as the member running pfudpproxy. For the
// ports of pfflow_receiver, pfudpproxy prefixes each datagram with a small
// header holding the exporter's address; the receiver removes it, and accepts
// it only from the cluster members (anyone else could pose as any exporter).
//
// Header (big endian): "PFFR", version (1), address length (4 or 16), the
// exporter's address, its UDP port (2 bytes). sFlow datagrams start with
// 00 00 00 05 and NetFlow / IPFIX ones with 00 05, 00 09 or 00 0a, so a
// datagram with the header can't be taken for one without.
package flowrelay

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net/netip"
)

const (
	magic   = "PFFR"
	version = 1
	// MaxHeaderLen is the length of the header with an IPv6 address
	MaxHeaderLen = len(magic) + 2 + 16 + 2
	// MaxPayload is the largest datagram that can be wrapped (UDP over IPv4)
	MaxPayload = 65507 - MaxHeaderLen
)

var (
	ErrTooLarge = errors.New("flowrelay: datagram too large to be wrapped")
	ErrInvalid  = errors.New("flowrelay: invalid header")
)

// Wrap appends the header for src and the payload to dst.
func Wrap(dst []byte, src netip.AddrPort, payload []byte) ([]byte, error) {
	if len(payload) > MaxPayload {
		return dst, ErrTooLarge
	}

	addr := src.Addr().Unmap()
	if !addr.IsValid() {
		return dst, ErrInvalid
	}

	raw := addr.AsSlice()
	dst = append(dst, magic...)
	dst = append(dst, version, byte(len(raw)))
	dst = append(dst, raw...)
	dst = binary.BigEndian.AppendUint16(dst, src.Port())
	return append(dst, payload...), nil
}

// IsWrapped tells whether b starts with a header.
func IsWrapped(b []byte) bool {
	return bytes.HasPrefix(b, []byte(magic))
}

// Unwrap returns the exporter's address and the original datagram of a
// wrapped datagram.
func Unwrap(b []byte) (netip.AddrPort, []byte, error) {
	if !IsWrapped(b) || len(b) < len(magic)+2 || b[len(magic)] != version {
		return netip.AddrPort{}, nil, ErrInvalid
	}

	n := int(b[len(magic)+1])
	if n != 4 && n != 16 {
		return netip.AddrPort{}, nil, ErrInvalid
	}

	start := len(magic) + 2
	if len(b) < start+n+2 {
		return netip.AddrPort{}, nil, ErrInvalid
	}

	addr, _ := netip.AddrFromSlice(b[start : start+n])
	if addr.Is4In6() {
		return netip.AddrPort{}, nil, ErrInvalid // Wrap writes IPv4 addresses on 4 bytes
	}

	port := binary.BigEndian.Uint16(b[start+n:])
	return netip.AddrPortFrom(addr, port), b[start+n+2:], nil
}
