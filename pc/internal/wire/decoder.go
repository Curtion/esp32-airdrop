package wire

import (
	"bytes"
	"encoding/binary"
	"errors"
)

var errCRC = errors.New("USB frame CRC mismatch")

// Event reports a valid frame or a corrupt candidate at its position in the stream.
type Event struct {
	Frame Frame
	Err   error
}

// A Decoder belongs to a single USB stream. Its zero value is ready for use.
type Decoder struct {
	pending   []byte
	crcErrors uint64
}

func (d *Decoder) CRCErrors() uint64 { return d.crcErrors }

func (d *Decoder) Feed(chunk []byte) []Event {
	d.pending = append(d.pending, chunk...)
	b := d.pending
	var events []Event
scan:
	for {
		start := bytes.Index(b, []byte(magic))
		if start < 0 {
			// The next read can complete a magic word across the boundary.
			b = b[max(0, len(b)-len(magic)+1):]
			break
		}
		b = b[start:]
		if len(b) < headerSize {
			break
		}
		size := int(binary.LittleEndian.Uint16(b[6:8]))
		end := headerSize + size
		var err error
		switch {
		case size > MaxPayload:
			err = errLength
		case len(b) < end:
			break scan
		case checksum(b[:12], b[headerSize:end]) != binary.LittleEndian.Uint32(b[12:16]):
			err = errCRC
		}
		if err != nil {
			events = append(events, Event{Err: err})
			d.crcErrors++
			b = b[1:]
			continue
		}
		f := Frame{Type: b[4], ID: binary.LittleEndian.Uint32(b[8:12]), Payload: bytes.Clone(b[headerSize:end])}
		events = append(events, Event{Frame: f})
		b = b[end:]
	}
	d.pending = d.pending[:copy(d.pending, b)]
	return events
}
