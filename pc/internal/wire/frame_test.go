package wire

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func fromHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEncodeFrame(t *testing.T) {
	frame := Frame{Type: Ping, ID: 0x01443322, Payload: []byte{0xc4, 0xb3, 0xa2, 0x91}}
	got, err := Encode(frame)
	// Golden packet from tools.bridge_protocol.encode, including IEEE CRC-32.
	want := fromHex(t, "004144ff0500040022334401693777c5c4b3a291")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("encoded %x (%v), want %x", got, err, want)
	}
	if _, err := Encode(Frame{Payload: make([]byte, 4097)}); err == nil {
		t.Fatal("encoded a payload above the wire limit")
	}
}

func TestDecodeSplitUSBReads(t *testing.T) {
	ready := fromHex(t, "004144ff0100020000000000a998f37e0209")
	ping := fromHex(t, "004144ff0500040022334401693777c5c4b3a291")
	stream := append([]byte("ESP-ROM\r\n\x00A"), ready...)
	stream = append(stream, ping...)
	for split := 0; split <= len(stream); split++ {
		var d Decoder
		events := append(d.Feed(stream[:split]), d.Feed(stream[split:])...)
		if len(events) != 2 || d.CRCErrors() != 0 {
			t.Fatalf("split %d yielded %v and %d errors", split, events, d.CRCErrors())
		}
		a, b := events[0], events[1]
		if a.Err != nil || a.Frame.Type != Ready || a.Frame.ID != 0 || !bytes.Equal(a.Frame.Payload, []byte{2, 9}) ||
			b.Err != nil || b.Frame.Type != Ping || b.Frame.ID != 0x01443322 || !bytes.Equal(b.Frame.Payload, []byte{0xc4, 0xb3, 0xa2, 0x91}) {
			t.Fatalf("split %d yielded %+v", split, events)
		}
	}
}

func TestDecodeResumesOneByteAfterEachBadMagic(t *testing.T) {
	ready := fromHex(t, "004144ff0100020000000000a998f37e0209")
	// A real READY begins five bytes into the oversized candidate header.
	stream := append(fromHex(t, "004144ff23"), ready...)
	// Here the real READY is inside the payload of a candidate with a bad CRC.
	stream = append(stream, fromHex(t, "004144ff210012000100008000000000")...)
	stream = append(stream, ready...)
	var d Decoder
	events := d.Feed(stream)
	if len(events) != 4 || d.CRCErrors() != 2 {
		t.Fatalf("got %v, bad frame count %d", events, d.CRCErrors())
	}
	for i := 0; i < 4; i += 2 {
		if events[i].Err == nil || events[i+1].Err != nil || events[i+1].Frame.Type != Ready || !bytes.Equal(events[i+1].Frame.Payload, []byte{2, 9}) {
			t.Fatalf("bad frames and recovered frames out of order: %v", events)
		}
	}
}
