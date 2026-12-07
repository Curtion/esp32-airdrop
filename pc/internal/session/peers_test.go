package session_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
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

func lastFrame(b *simulator.Bridge, kind byte) (wire.Frame, bool) {
	frames := b.Received()
	for i := len(frames) - 1; i >= 0; i-- {
		if frames[i].Type == kind {
			return frames[i], true
		}
	}
	return wire.Frame{}, false
}

func TestRefreshListObservesAfterAckAndFinishesAfterWindow(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		c.RefreshPeers(false)
		synctest.Wait()
		req, ok := lastFrame(b, wire.RefreshPeers)
		if !ok || !bytes.Equal(req.Payload, []byte{0}) {
			t.Fatalf("expected REFRESH_PEERS(0), got %+v", req)
		}
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := c.Snapshot(); !s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshList {
			t.Fatalf("expected PeerRefreshList after ACK, got refreshing=%v kind=%v", s.RefreshingPeers(), s.PeerRefresh)
		}
		c.RefreshPeers(false)
		c.RefreshPeers(true)
		synctest.Wait()
		if count(b, wire.RefreshPeers) != 1 {
			t.Fatalf("duplicate refresh during observation sent %d frames", count(b, wire.RefreshPeers))
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if s := c.Snapshot(); !s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshList {
			t.Fatalf("observation ended too early at 2s: refreshing=%v kind=%v", s.RefreshingPeers(), s.PeerRefresh)
		}
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if s := c.Snapshot(); s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle {
			t.Fatalf("observation did not expire at 2.5s: refreshing=%v kind=%v", s.RefreshingPeers(), s.PeerRefresh)
		}
		c.RefreshPeers(false)
		synctest.Wait()
		if count(b, wire.RefreshPeers) != 2 {
			t.Fatal("refresh remained blocked after observation expired")
		}
	})
}

func peerPayload(peers ...wire.Peer) []byte {
	payload := []byte{byte(len(peers))}
	for _, p := range peers {
		payload = append(payload, p.MAC[:]...)
		payload = append(payload, byte(p.RSSI), p.Flags, byte(len(p.Name)))
		payload = append(payload, p.Name...)
	}
	return payload
}

func TestRefreshListEndsEarlyOnMembershipChangeAndHighlightsAddedAppleDevice(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()

		macA := [6]byte{2, 3, 4, 5, 6, 1}
		macB := [6]byte{2, 3, 4, 5, 6, 2}
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macA, RSSI: -50, Flags: wire.LegacyAirDrop, Name: "书房 Mac"},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := c.Snapshot(); s.PeerHighlightSeq != 0 {
			t.Fatalf("unsolicited PEER_LIST triggered highlight seq=%d", s.PeerHighlightSeq)
		}

		// Start list refresh and ACK it.
		c.RefreshPeers(false)
		synctest.Wait()
		req, _ := lastFrame(b, wire.RefreshPeers)
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// RSSI-only update with same MAC set keeps observing.
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macA, RSSI: -58, Flags: wire.LegacyAirDrop, Name: "书房 Mac"},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := c.Snapshot(); !s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshList || s.PeerHighlightSeq != 0 {
			t.Fatalf("same-set update ended list refresh or highlighted: refreshing=%v kind=%v seq=%d", s.RefreshingPeers(), s.PeerRefresh, s.PeerHighlightSeq)
		}

		// A rename without membership change highlights once, and a follow-up RSSI change does not re-flash.
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macA, RSSI: -58, Flags: wire.LegacyAirDrop, Name: "卧室 Mac"},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := c.Snapshot(); !s.RefreshingPeers() || s.PeerHighlightSeq != 1 || len(s.HighlightedMACs) != 1 || s.HighlightedMACs[0] != macA {
			t.Fatalf("rename should highlight macA once while continuing list refresh: refreshing=%v seq=%d macs=%x", s.RefreshingPeers(), s.PeerHighlightSeq, s.HighlightedMACs)
		}
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macA, RSSI: -61, Flags: wire.LegacyAirDrop, Name: "卧室 Mac"},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := c.Snapshot(); s.PeerHighlightSeq != 1 {
			t.Fatalf("follow-up RSSI update re-flashed already renamed device: seq=%d", s.PeerHighlightSeq)
		}

		// Adding macB ends list refresh early and highlights only macB.
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macA, RSSI: -61, Flags: wire.LegacyAirDrop, Name: "卧室 Mac"},
			wire.Peer{MAC: macB, RSSI: -62, Flags: wire.LegacyAirDrop, Name: "客厅 iPhone"},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s := c.Snapshot()
		if s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle {
			t.Fatalf("added peer did not end list refresh early: refreshing=%v kind=%v", s.RefreshingPeers(), s.PeerRefresh)
		}
		if s.PeerHighlightSeq != 2 || len(s.HighlightedMACs) != 1 || s.HighlightedMACs[0] != macB {
			t.Fatalf("expected highlight only for macB, got seq=%d macs=%x", s.PeerHighlightSeq, s.HighlightedMACs)
		}

		// Removing macB during another list refresh also ends early without highlighting macA.
		c.RefreshPeers(false)
		synctest.Wait()
		req, _ = lastFrame(b, wire.RefreshPeers)
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macA, RSSI: -61, Flags: wire.LegacyAirDrop, Name: "卧室 Mac"},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s = c.Snapshot()
		if s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle {
			t.Fatalf("removed peer did not end list refresh early: refreshing=%v kind=%v", s.RefreshingPeers(), s.PeerRefresh)
		}
		if s.PeerHighlightSeq != 2 {
			t.Fatalf("removal bumped highlight seq from 2 to %d", s.PeerHighlightSeq)
		}
	})
}

func TestRefreshNamesTracksLegacyAppleDevicesIndependentlyAndExpiresAfterFiveSeconds(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()

		macA := [6]byte{2, 3, 4, 5, 6, 1}
		macB := [6]byte{2, 3, 4, 5, 6, 2}
		macP := [6]byte{2, 3, 4, 5, 6, 3}
		initial := peerPayload(
			wire.Peer{MAC: macA, RSSI: -50, Flags: wire.LegacyAirDrop, Name: "旧名 A"},
			wire.Peer{MAC: macB, RSSI: -55, Flags: wire.LegacyAirDrop | wire.Prepair, Name: "旧名 B"},
			wire.Peer{MAC: macP, RSSI: -70, Flags: wire.Prepair, Name: ""},
		)
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: initial}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		c.RefreshPeers(true)
		synctest.Wait()
		req, ok := lastFrame(b, wire.RefreshPeers)
		if !ok || !bytes.Equal(req.Payload, []byte{1}) {
			t.Fatalf("expected REFRESH_PEERS(1), got %+v", req)
		}
		if s := c.Snapshot(); s.PeerRefresh != session.PeerRefreshNames || len(s.PendingNameMACs) != 2 || s.PendingNameMACs[0] != macA || s.PendingNameMACs[1] != macB {
			t.Fatalf("expected pending legacy MACs [A B], got kind=%v pending=%x", s.PeerRefresh, s.PendingNameMACs)
		}
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// Updating macA removes macA from pending while macB continues waiting.
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macA, RSSI: -50, Flags: wire.LegacyAirDrop, Name: "新名 A"},
			wire.Peer{MAC: macB, RSSI: -55, Flags: wire.LegacyAirDrop | wire.Prepair, Name: "旧名 B"},
			wire.Peer{MAC: macP, RSSI: -70, Flags: wire.Prepair, Name: ""},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s := c.Snapshot()
		if !s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshNames {
			t.Fatalf("ended while macB still pending: refreshing=%v kind=%v", s.RefreshingPeers(), s.PeerRefresh)
		}
		if len(s.PendingNameMACs) != 1 || s.PendingNameMACs[0] != macB {
			t.Fatalf("expected only macB pending, got %x", s.PendingNameMACs)
		}
		if s.PeerHighlightSeq != 1 || len(s.HighlightedMACs) != 1 || s.HighlightedMACs[0] != macA {
			t.Fatalf("expected highlight for macA, got seq=%d macs=%x", s.PeerHighlightSeq, s.HighlightedMACs)
		}

		// Updating macB completes all tracked legacy peers and ends early.
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macA, RSSI: -50, Flags: wire.LegacyAirDrop, Name: "新名 A"},
			wire.Peer{MAC: macB, RSSI: -55, Flags: wire.LegacyAirDrop | wire.Prepair, Name: "新名 B"},
			wire.Peer{MAC: macP, RSSI: -70, Flags: wire.Prepair, Name: ""},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s = c.Snapshot()
		if s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle || len(s.PendingNameMACs) != 0 {
			t.Fatalf("did not end early once all tracked peers updated: refreshing=%v kind=%v pending=%x", s.RefreshingPeers(), s.PeerRefresh, s.PendingNameMACs)
		}
		if s.PeerHighlightSeq != 2 || len(s.HighlightedMACs) != 1 || s.HighlightedMACs[0] != macB {
			t.Fatalf("expected highlight for macB, got seq=%d macs=%x", s.PeerHighlightSeq, s.HighlightedMACs)
		}

		// When names do not change, the round expires cleanly after 5s.
		c.RefreshPeers(true)
		synctest.Wait()
		req, _ = lastFrame(b, wire.RefreshPeers)
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if s := c.Snapshot(); !s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshNames || len(s.PendingNameMACs) != 2 {
			t.Fatalf("name refresh ended before 5s: refreshing=%v kind=%v pending=%x", s.RefreshingPeers(), s.PeerRefresh, s.PendingNameMACs)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if s := c.Snapshot(); s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle || len(s.PendingNameMACs) != 0 {
			t.Fatalf("name refresh did not expire at 5s: refreshing=%v kind=%v pending=%x", s.RefreshingPeers(), s.PeerRefresh, s.PendingNameMACs)
		}
	})
}

func TestRefreshNamesWithoutLegacyAppleDevicesTracksNewAndUpgradedAppleDevices(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()

		macP := [6]byte{2, 3, 4, 5, 6, 9}
		macNew := [6]byte{2, 3, 4, 5, 6, 10}
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macP, RSSI: -70, Flags: wire.Prepair, Name: ""},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		c.RefreshPeers(true)
		synctest.Wait()
		req, _ := lastFrame(b, wire.RefreshPeers)
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := c.Snapshot(); !s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshNames || len(s.PendingNameMACs) != 0 {
			t.Fatalf("expected active name refresh with no pending legacy peers: refreshing=%v kind=%v pending=%x", s.RefreshingPeers(), s.PeerRefresh, s.PendingNameMACs)
		}

		// Newly discovered unnamed legacy peer joins PendingNameMACs and keeps observing.
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macP, RSSI: -70, Flags: wire.Prepair, Name: ""},
			wire.Peer{MAC: macNew, RSSI: -60, Flags: wire.LegacyAirDrop, Name: ""},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s := c.Snapshot()
		if !s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshNames || len(s.PendingNameMACs) != 1 || s.PendingNameMACs[0] != macNew {
			t.Fatalf("unnamed new legacy peer should become pending: refreshing=%v kind=%v pending=%x", s.RefreshingPeers(), s.PeerRefresh, s.PendingNameMACs)
		}
		if s.PeerHighlightSeq != 1 || len(s.HighlightedMACs) != 1 || s.HighlightedMACs[0] != macNew {
			t.Fatalf("new peer should be highlighted: seq=%d macs=%x", s.PeerHighlightSeq, s.HighlightedMACs)
		}

		// Once its name resolves, it highlights and ends the round early.
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macP, RSSI: -70, Flags: wire.Prepair, Name: ""},
			wire.Peer{MAC: macNew, RSSI: -60, Flags: wire.LegacyAirDrop, Name: "书房 Mac"},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s = c.Snapshot()
		if s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle || len(s.PendingNameMACs) != 0 {
			t.Fatalf("resolved new legacy peer should finish round early: refreshing=%v kind=%v pending=%x", s.RefreshingPeers(), s.PeerRefresh, s.PendingNameMACs)
		}
		if s.PeerHighlightSeq != 2 || len(s.HighlightedMACs) != 1 || s.HighlightedMACs[0] != macNew {
			t.Fatalf("resolved name should highlight macNew: seq=%d macs=%x", s.PeerHighlightSeq, s.HighlightedMACs)
		}

		// Pre-existing PREPAIR-only Apple device gaining LEGACY_AIRDROP and a name highlights and finishes early.
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macP, RSSI: -70, Flags: wire.Prepair, Name: ""},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		c.RefreshPeers(true)
		synctest.Wait()
		req, _ = lastFrame(b, wire.RefreshPeers)
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macP, RSSI: -68, Flags: wire.LegacyAirDrop | wire.Prepair, Name: "工作台 iPhone"},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s = c.Snapshot()
		if s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle {
			t.Fatalf("upgraded PREPAIR peer with name should finish round early: refreshing=%v kind=%v", s.RefreshingPeers(), s.PeerRefresh)
		}
		if s.PeerHighlightSeq != 3 || len(s.HighlightedMACs) != 1 || s.HighlightedMACs[0] != macP {
			t.Fatalf("expected highlight for macP, got seq=%d macs=%x", s.PeerHighlightSeq, s.HighlightedMACs)
		}

		// Empty list -> new named legacy peer arrives directly -> highlights and ends early.
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: []byte{0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		c.RefreshPeers(true)
		synctest.Wait()
		req, _ = lastFrame(b, wire.RefreshPeers)
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(
			wire.Peer{MAC: macNew, RSSI: -58, Flags: wire.LegacyAirDrop, Name: "客厅 iPad"},
		)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s = c.Snapshot()
		if s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle {
			t.Fatalf("named new legacy peer from empty list should finish round early: refreshing=%v kind=%v", s.RefreshingPeers(), s.PeerRefresh)
		}
		if s.PeerHighlightSeq != 4 || len(s.HighlightedMACs) != 1 || s.HighlightedMACs[0] != macNew {
			t.Fatalf("expected highlight for macNew, got seq=%d macs=%x", s.PeerHighlightSeq, s.HighlightedMACs)
		}
	})
}

func TestTransferOrDisconnectCancelsRefreshAndErrorsIncrementSeq(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()

		mac := [6]byte{2, 3, 4, 5, 6, 7}
		peer := wire.Peer{MAC: mac, RSSI: -52, Flags: wire.LegacyAirDrop, Name: "书房 Mac"}
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peerPayload(peer)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// Repeated identical BUSY errors clear pending state and increment RefreshErrorSeq each time.
		for wantSeq := uint64(1); wantSeq <= 2; wantSeq++ {
			c.RefreshPeers(true)
			synctest.Wait()
			req, _ := lastFrame(b, wire.RefreshPeers)
			if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusBusy, 0}}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			s := c.Snapshot()
			if s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle || len(s.PendingNameMACs) != 0 {
				t.Fatalf("BUSY did not clear refresh state: refreshing=%v kind=%v pending=%x", s.RefreshingPeers(), s.PeerRefresh, s.PendingNameMACs)
			}
			if s.RefreshErrorSeq != wantSeq || !strings.Contains(s.RefreshError, "传输结束后") {
				t.Fatalf("expected RefreshErrorSeq=%d with busy text, got seq=%d msg=%q", wantSeq, s.RefreshErrorSeq, s.RefreshError)
			}
		}

		// Incoming receive cancels an active name refresh observation immediately.
		c.RefreshPeers(true)
		synctest.Wait()
		req, _ := lastFrame(b, wire.RefreshPeers)
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		askReceive(t, b, wire.ReceiveAsk{MAC: mac})
		reqAsk := c.Snapshot().PendingReceive
		c.AcceptReceive(reqAsk.Generation, reqAsk.ID)
		synctest.Wait()
		var begin [24]byte
		copy(begin[:6], mac[:])
		if err := b.Emit(wire.Frame{Type: wire.RecvBegin, ID: 0x80000001, Payload: begin[:]}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := c.Snapshot(); s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle || len(s.PendingNameMACs) != 0 {
			t.Fatalf("incoming receive did not cancel refresh: refreshing=%v kind=%v pending=%x", s.RefreshingPeers(), s.PeerRefresh, s.PendingNameMACs)
		}
		// Abort receive so session returns to idle.
		if err := b.Emit(wire.Frame{Type: wire.TransferAbort, ID: 0x80000001, Payload: []byte{wire.StatusAborted}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()

		// Starting a send cancels an active list refresh observation immediately.
		c.RefreshPeers(false)
		synctest.Wait()
		req, _ = lastFrame(b, wire.RefreshPeers)
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		c.SendFiles(peer, []string{src})
		synctest.Wait()
		if s := c.Snapshot(); s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle {
			t.Fatalf("starting send did not cancel refresh: refreshing=%v kind=%v", s.RefreshingPeers(), s.PeerRefresh)
		}
		c.CancelTransfer(c.Snapshot().Active)
		synctest.Wait()

		// Disconnecting cancels an active refresh observation immediately.
		c.RefreshPeers(true)
		synctest.Wait()
		req, _ = lastFrame(b, wire.RefreshPeers)
		if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{wire.StatusOK, 0}}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		c.Disconnect()
		synctest.Wait()
		if s := c.Snapshot(); s.RefreshingPeers() || s.PeerRefresh != session.PeerRefreshIdle || len(s.PendingNameMACs) != 0 {
			t.Fatalf("disconnect did not clear refresh: refreshing=%v kind=%v pending=%x", s.RefreshingPeers(), s.PeerRefresh, s.PendingNameMACs)
		}
	})
}
