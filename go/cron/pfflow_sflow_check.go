package maint

// Checks of an sFlow v5 datagram before it is handed to goflow2.
//
// The datagrams are untrusted, and a decoder sizes its allocations from the
// counts they carry: an allocation the Go runtime can't satisfy aborts pfcron
// (not a recoverable panic). Every record has at least a header of 8 bytes,
// so a sample cannot hold more records than its length / 8: datagrams claiming
// more, in any sample format, are rejected here, before any decoding.

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// offset of the record count in the sample data (after format and length),
// per sample format (sFlow v5, SFLOW-DATAGRAM5.txt and sflow_drops.txt)
var sflowRecordCountOffset = map[uint32]int{
	1: 28, // flow sample: sequence, source id, rate, pool, drops, input, output
	2: 8,  // counter sample: sequence, source id
	3: 40, // expanded flow sample: sequence, source id type and index, rate, pool, drops, input and output format and value
	4: 12, // expanded counter sample: sequence, source id type and index
	5: 28, // drop sample: sequence, source id type and index, drops, input, output, reason
}

// maximum samples per datagram, as goflow2
const sflowMaxSamples = 1000

func checkSFlowDatagram(b []byte) error {
	u32 := func(off int) (uint32, bool) {
		if off < 0 || off+4 > len(b) {
			return 0, false
		}
		return binary.BigEndian.Uint32(b[off:]), true
	}

	if v, ok := u32(0); !ok || v != 5 {
		return nil // not sFlow v5: goflow2 reports it
	}

	off := 8 // version, agent address type
	switch t, _ := u32(4); t {
	case 1:
		off += 4
	case 2:
		off += 16
	default:
		return nil
	}

	off += 12 // sub agent, sequence, uptime
	count, ok := u32(off)
	if !ok {
		return nil
	}
	if count > sflowMaxSamples {
		return fmt.Errorf("sFlow: too many samples (%d)", count)
	}

	off += 4
	for i := uint32(0); i < count; i++ {
		format, ok1 := u32(off)
		length, ok2 := u32(off + 4)
		if !ok1 || !ok2 {
			return nil // truncated: goflow2 reports it
		}

		data := off + 8
		if uint64(length) > uint64(len(b)-data) {
			return nil
		}

		if format>>12 == 0 { // standard formats (enterprise 0)
			if at, known := sflowRecordCountOffset[format&0xfff]; known && at+4 <= int(length) {
				records, _ := u32(data + at)
				if room := (int(length) - at - 4) / 8; uint64(records) > uint64(room) {
					return fmt.Errorf("sFlow: sample %d (format %d) claims %d records, room for %d", i, format&0xfff, records, room)
				}
			}
		}

		off = data + int(length)
	}

	return nil
}

var errDecoderPanic = errors.New("decoder panic")
