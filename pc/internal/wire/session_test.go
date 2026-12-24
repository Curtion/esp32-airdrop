package wire

import (
	"bytes"
	"errors"
	"testing"
)

func TestHelloHandshake(t *testing.T) {
	if got := HelloPayload(false); !bytes.Equal(got, []byte{3, 0, 0, 0}) {
		t.Fatalf("HELLO(PROBE) = %x", got)
	}
	if got := HelloPayload(true); !bytes.Equal(got, []byte{3, 1, 2, 0}) {
		t.Fatalf("HELLO(OPEN) = %x", got)
	}
	payload := fromHex(t, "03010010000000400000000012bda3dc62a605302e312e3006e6a1a5e68ea5")
	got, err := ParseHelloAck(payload)
	want := Capabilities{Version: 3, Active: true, MaxPayload: 4096, MaxFileSize: 1 << 30, MAC: [6]byte{0x12, 0xbd, 0xa3, 0xdc, 0x62, 0xa6}, Firmware: "0.1.0", Name: "桥接"}
	if err != nil || got != want {
		t.Fatalf("HELLO_ACK = %+v, %v", got, err)
	}
	for _, v := range []byte{1, 2, 4} {
		payload[0] = v
		if _, err := ParseHelloAck(payload); !errors.Is(err, ErrUnsupportedVersion) {
			t.Fatalf("v%d HELLO_ACK error = %v", v, err)
		}
	}
}

func TestCommandAcknowledgements(t *testing.T) {
	status, detail, err := ParseAck([]byte{4, 3, 'o', 'f', 'f'})
	if err != nil || status != StatusNoSession || detail != "off" {
		t.Fatalf("CMD_ACK = %v %q %v", status, detail, err)
	}
	status, _, err = ParseAck([]byte{2, 0})
	if err != nil || status != StatusUnsupportedVersion {
		t.Fatalf("version rejection = %v %v", status, err)
	}
	status, _, err = ParseAck([]byte{0, 0})
	if err != nil || status != StatusOK {
		t.Fatalf("command succeeded = %v %v", status, err)
	}
	for _, bad := range [][]byte{nil, {4}, {4, 1}, {4, 0, 'X'}, {4, 1, 0xff}, append([]byte{4, 129}, make([]byte, 129)...)} {
		if _, _, err := ParseAck(bad); err == nil {
			t.Fatalf("accepted malformed CMD_ACK %x", bad)
		}
	}
}

func TestHeartbeatEcho(t *testing.T) {
	want := []byte{0x78, 0x56, 0x34, 0x12}
	if got := PingPayload(0x12345678); !bytes.Equal(got, want) {
		t.Fatalf("PING = %x", got)
	}
	if token, err := ParsePong(want); token != 0x12345678 || err != nil {
		t.Fatalf("PONG = %x %v", token, err)
	}
	for _, bad := range [][]byte{want[:3], append(want, 0)} {
		if _, err := ParsePong(bad); err == nil {
			t.Fatalf("accepted malformed PONG %x", bad)
		}
	}
}

func TestBootEvent(t *testing.T) {
	if reason, err := ParseReady([]byte{3, 9}); reason != 9 || err != nil {
		t.Fatalf("READY = %v %v", reason, err)
	}
	for _, v := range []byte{1, 2, 4} {
		if _, err := ParseReady([]byte{v, 9}); !errors.Is(err, ErrUnsupportedVersion) {
			t.Fatalf("v%d READY = %v", v, err)
		}
	}
	for _, bad := range [][]byte{{1}, {1, 9, 0}} {
		if _, err := ParseReady(bad); err == nil {
			t.Fatalf("accepted malformed READY %x", bad)
		}
	}
}

func TestStatsSnapshot(t *testing.T) {
	p := fromHex(t, "0403020102000000030000000400000000802c010102000005000000060000000700000008000000")
	got, err := ParseStats(p)
	want := Statistics{
		UptimeMS: 0x01020304, FreeInternalHeap: 2, MinInternalHeap: 3, FreePSRAM: 4,
		DieTempCX10: -32768, Channel: 44, Synced: true, PeerCount: 1, ActiveTransfer: 2,
		UcastOK: 5, UcastFail: 6, LogDropped: 7, USBCRCErrors: 8,
	}
	if err != nil || got != want {
		t.Fatalf("STATS = %+v %v", got, err)
	}
	for _, bad := range [][]byte{p[:39], append(bytes.Clone(p), 0)} {
		if _, err := ParseStats(bad); err == nil {
			t.Fatalf("accepted %d-byte STATS", len(bad))
		}
	}
	p[22] = 1
	if _, err := ParseStats(p); err == nil {
		t.Fatal("accepted nonzero reserved STATS field")
	}
}
