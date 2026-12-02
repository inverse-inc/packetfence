package flowrelay

import (
	"bytes"
	"net/netip"
	"testing"
)

func TestWrapUnwrap(t *testing.T) {
	payload := []byte{0, 0, 0, 5, 1, 2, 3}
	for _, src := range []string{"172.16.100.2:50000", "[2001:db8::2]:6343", "[::ffff:10.0.0.1]:2055"} {
		ap := netip.MustParseAddrPort(src)
		b, err := Wrap(nil, ap, payload)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}

		if !IsWrapped(b) {
			t.Fatalf("%s: not seen as wrapped", src)
		}

		got, p, err := Unwrap(b)
		if err != nil {
			t.Fatalf("%s: unwrap: %v", src, err)
		}

		want := netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
		if got != want || !bytes.Equal(p, payload) {
			t.Errorf("%s: got %s %x", src, got, p)
		}
	}
}

func TestFlowDatagramsAreNotWrapped(t *testing.T) {
	for _, b := range [][]byte{{0, 0, 0, 5}, {0, 5}, {0, 9}, {0, 10}, {}} {
		if IsWrapped(b) {
			t.Errorf("%x seen as wrapped", b)
		}
	}
}

func TestUnwrapInvalid(t *testing.T) {
	for _, b := range [][]byte{
		[]byte("PFFR"),
		[]byte("PFFR\x02\x04\x01\x02\x03\x04\x00\x01"),     // version 2
		[]byte("PFFR\x01\x05\x01\x02\x03\x04\x05\x00\x01"), // address length 5
		[]byte("PFFR\x01\x04\x01\x02\x03"),                 // truncated
		[]byte("PFFR\x01\x10\x01\x02"),                     // truncated IPv6
		append([]byte("PFFR\x01\x10\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\xff\xff\x0a\x00\x00\x01"), 0, 1), // IPv4-mapped
	} {
		if _, _, err := Unwrap(b); err == nil {
			t.Errorf("%q unwrapped", b)
		}
	}
}

func TestWrapTooLarge(t *testing.T) {
	if _, err := Wrap(nil, netip.MustParseAddrPort("10.0.0.1:1"), make([]byte, MaxPayload+1)); err != ErrTooLarge {
		t.Errorf("err %v", err)
	}
}

func FuzzUnwrap(f *testing.F) {
	b, _ := Wrap(nil, netip.MustParseAddrPort("10.0.0.1:2055"), []byte{0, 9})
	f.Add(b)
	f.Fuzz(func(t *testing.T, b []byte) {
		src, p, err := Unwrap(b)
		if err == nil {
			again, _ := Wrap(nil, src, p)
			if !bytes.Equal(again, b) {
				t.Errorf("round trip %x -> %x", b, again)
			}
		}
	})
}
