package session_test

import (
	"bytes"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

func TestMalformedPeerSnapshotsPreserveLastCompleteList(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		p := []byte{16}
		name := strings.Repeat("名", 26) + "01" // 80 UTF-8 bytes.
		for i := range byte(16) {
			p = append(p, 2, 3, 4, 5, 6, i, 200, 1, 80)
			p = append(p, name...)
		}
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: p}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		p[0] = 17
		for _, invalid := range []wire.Frame{
			{Type: wire.PeerList, Payload: nil},
			{Type: wire.PeerList, Payload: p},
			{Type: wire.PeerList, Payload: []byte{2, 2, 3, 4, 5, 6, 7, 205, 1, 0, 0}},
			{Type: wire.PeerList, Payload: []byte{1, 2, 3, 4, 5, 6, 7, 205, 1, 2, 'a'}},
			{Type: wire.PeerList, Payload: append([]byte{1, 2, 3, 4, 5, 6, 7, 205, 1, 81}, bytes.Repeat([]byte{'a'}, 81)...)},
			{Type: wire.PeerList, Payload: []byte{1, 2, 3, 4, 5, 6, 7, 205, 1, 1, 0xff}},
			{Type: wire.PeerList, Payload: []byte{0, 3}},
			{Type: wire.PeerList, ID: 3, Payload: []byte{0}},
		} {
			if err := b.Emit(invalid); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			peers := c.Snapshot().Peers
			if len(peers) != 16 || peers[15].Name != name || peers[15].MAC != [6]byte{2, 3, 4, 5, 6, 15} {
				t.Fatalf("invalid list (ID %d, %d bytes) replaced the sixteen valid entries", invalid.ID, len(invalid.Payload))
			}
		}
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: []byte{0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(c.Snapshot().Peers) != 0 {
			t.Fatal("valid empty list retained old entries")
		}
	})
}

func TestRefreshTimesOutAndCanRetryWithoutReopening(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		c.RefreshPeers(false)
		synctest.Wait()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if msg := c.Snapshot().RefreshError; !strings.Contains(msg, "超时") {
			t.Fatalf("three seconds without a refresh ACK: %q", msg)
		}
		c.RefreshPeers(true)
		synctest.Wait()
		if count(b, wire.RefreshPeers) != 2 || count(b, wire.Hello) != 2 {
			t.Fatal("retry after deadline did not use the existing session")
		}
	})
}
