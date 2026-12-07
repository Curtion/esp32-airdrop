package session_test

import (
	"bytes"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

func askReceive(t *testing.T, b *simulator.Bridge, ask wire.ReceiveAsk) {
	t.Helper()
	p, err := ask.Payload()
	if err != nil {
		t.Fatal(err)
	}
	emitReceive(t, b, wire.RecvAsk, p)
}

func wantDecision(t *testing.T, b *simulator.Bridge, value byte) {
	t.Helper()
	f := latestFrame(t, b, wire.RecvAskReply)
	if f.ID != receiveID || !bytes.Equal(f.Payload, []byte{value}) {
		t.Fatalf("receive decision = %+v", f)
	}
}

func TestManualAuthorizationOwnsSlotAndPreservesNamesThroughReceive(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边")
		c, stop := runController(t, ports, dir)
		defer stop()
		ask := wire.ReceiveAsk{MAC: [6]byte{1, 2, 3, 4, 5, 6}, Sender: "我的 Mac", Name: "图.jpg", FileCount: 2, Total: 123}
		started := time.Now()
		askReceive(t, b, ask)
		s := c.Snapshot()
		req := s.PendingReceive
		if s.Phase != session.Connected || req == nil || req.ID != receiveID || req.Generation == 0 || req.Name != ask.Name || req.Peer.DisplayName() != ask.Sender || req.Total != ask.Total || req.FileCount != 2 || !req.Deadline.Equal(started.Add(time.Minute)) || s.Active != nil || s.ReservedReceive != nil || !s.TransferBusy() || count(b, wire.RecvAskReply) != 0 {
			t.Fatalf("pending request = %+v, snapshot = %+v", req, s)
		}
		c.RefreshPeers(false)
		c.SendFiles(recipient, []string{"a.txt"})
		c.AcceptReceive(req.Generation+1, req.ID)
		c.RejectReceive(req.Generation, req.ID+1)
		synctest.Wait()
		if c.Snapshot().PendingReceive == nil || count(b, wire.RecvAskReply) != 0 || count(b, wire.RefreshPeers) != 0 || count(b, wire.SendStart) != 0 {
			t.Fatal("stale decision or peer action escaped pending authorization")
		}
		c.AcceptReceive(req.Generation, req.ID)
		synctest.Wait()
		wantDecision(t, b, 1)
		if s := c.Snapshot(); s.PendingReceive != nil || s.ReservedReceive == nil || !s.TransferBusy() {
			t.Fatalf("accepted = %+v", s)
		}
		beginFrame(t, b, 0, 0, 0)
		peer := append([]byte{1, 1, 2, 3, 4, 5, 6, 200, 1, 5}, []byte("other")...)
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peer}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		a := c.Snapshot().Active
		if a == nil || a.Peer.DisplayName() != ask.Sender || a.Name != ask.Name || a.Total != 123 || a.FileCount != 2 || a.Generation != req.Generation || c.Snapshot().ReservedReceive != nil {
			t.Fatalf("accepted transfer = %+v", a)
		}
	})
}

func TestAutomaticAuthorizationQueuesOutcomeWithCompletionPreferences(t *testing.T) {
	dir, dest := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边")
		c, stop := runController(t, ports, dir)
		defer stop()
		outcomes := c.WatchReceives()
		c.ChangeSaveDir(dest)
		c.SetReceiveMode("auto")
		c.SetShowReceiveOverlay(false)
		c.SetAutoOpenFolder(true)
		synctest.Wait()
		ask := wire.ReceiveAsk{MAC: [6]byte{1, 2, 3, 4, 5, 6}, Sender: "会议室", Name: "报告.txt", FileCount: 1}
		askReceive(t, b, ask)
		wantDecision(t, b, 1)
		s := c.Snapshot()
		if s.PendingReceive != nil || s.ReservedReceive == nil || s.ReceiveGeneration == 0 {
			t.Fatalf("auto-accepted snapshot = %+v", s)
		}
		c.RefreshPeers(false)
		synctest.Wait()
		if count(b, wire.RefreshPeers) != 0 {
			t.Fatal("discovery released before upload")
		}
		beginFrame(t, b, 1, 0, 0)
		a := c.Snapshot().Active
		if a == nil || a.Generation != s.ReceiveGeneration || a.Name != ask.Name || a.Peer.DisplayName() != ask.Sender {
			t.Fatalf("automatic transfer = %+v", a)
		}
		emitReceive(t, b, wire.RecvData, dvzipMembers("报告.txt"))
		c.SetAutoOpenFolder(false)
		c.SetShowReceiveOverlay(true)
		synctest.Wait()
		askReceive(t, b, ask)
		emitReceive(t, b, wire.TransferAbort, []byte{wire.StatusAborted})
		current, results := outcomes()
		if len(results) != 1 || !results[0].AutoOpenFolder || results[0].ShowReceiveOverlay || results[0].Generation != a.Generation || results[0].Status != session.TransferSucceeded || len(results[0].Paths) != 1 || current.ReceiveGeneration <= results[0].Generation || current.TransferBusy() {
			t.Fatalf("coalesced result = %+v, snapshot = %+v", results, current)
		}
	})
}

func TestPendingAskEndsWithoutHistoryAndRejectsLateClicks(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边")
		c, stop := runController(t, ports, dir)
		defer stop()
		ask := wire.ReceiveAsk{MAC: [6]byte{1, 2, 3, 4, 5, 6}}
		askReceive(t, b, ask)
		first := c.Snapshot().PendingReceive
		if first == nil || first.Name != "未知文件" || first.Peer.DisplayName() != "01:02:03:04:05:06" {
			t.Fatalf("incomplete ASK = %+v", first)
		}
		time.Sleep(59 * time.Second)
		synctest.Wait()
		if c.Snapshot().PendingReceive == nil || b.DeliveredPongs() < 11 {
			t.Fatal("lost pending receive or stopped heartbeats")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		wantDecision(t, b, 0)
		if c.Snapshot().TransferBusy() || c.Snapshot().Phase != session.Connected {
			t.Fatal("authorization deadline did not release the slot")
		}

		peer := append([]byte{1, 1, 2, 3, 4, 5, 6, 200, 1, 5}, []byte("known")...)
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peer}); err != nil {
			t.Fatal(err)
		}
		askReceive(t, b, ask)
		reused := c.Snapshot().PendingReceive
		if reused == nil || reused.Peer.DisplayName() != "known" || reused.Generation <= first.Generation {
			t.Fatalf("reused wire ID = %+v", reused)
		}
		c.AcceptReceive(first.Generation, first.ID)
		synctest.Wait()
		if c.Snapshot().PendingReceive == nil || count(b, wire.RecvAskReply) != 1 {
			t.Fatal("expired accept consumed a later request")
		}
		c.RejectReceive(reused.Generation, reused.ID)
		synctest.Wait()
		wantDecision(t, b, 0)
		if c.Snapshot().TransferBusy() || count(b, wire.RecvAskReply) != 2 {
			t.Fatal("current reject did not release the slot")
		}
		for _, reason := range []byte{wire.StatusAborted, wire.StatusTimeout} {
			askReceive(t, b, ask)
			emitReceive(t, b, wire.TransferAbort, []byte{reason})
			if c.Snapshot().TransferBusy() || count(b, wire.RecvAskReply) != 2 {
				t.Fatal("remote abort did not clear authorization silently")
			}
		}
		if c.Snapshot().LastOutcome != nil || len(c.History().Records) != 0 {
			t.Fatal("authorization-only events entered history")
		}
	})
}

func TestPendingAskRejectsBeforeDisconnectOrQuit(t *testing.T) {
	for _, quit := range []bool{false, true} {
		dir := t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			ports := simulator.New()
			b := ports.Add(portA, "桌边")
			c, stop := runController(t, ports, dir)
			defer stop()
			askReceive(t, b, wire.ReceiveAsk{})
			c.CloseSession(nil, quit)
			synctest.Wait()
			fs := b.Received()
			if len(fs) < 2 || fs[len(fs)-1].Type != wire.Goodbye || fs[len(fs)-2].Type != wire.RecvAskReply {
				t.Fatalf("close order = %+v", fs)
			}
			wantDecision(t, b, 0)
			if s := c.Snapshot(); s.Phase != session.Disconnected || s.QuitReady != quit || s.TransferBusy() || s.LastOutcome != nil || s.QuitRejections != 0 || len(c.History().Records) != 0 {
				t.Fatalf("close while pending = %+v", s)
			}
		})
	}
}

func TestBeginRequiresMatchingLiveApproval(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边")
		c, stop := runController(t, ports, dir)
		defer stop()
		checkAborted := func() {
			t.Helper()
			f := latestFrame(t, b, wire.TransferAbort)
			if f.ID != receiveID || c.Snapshot().TransferBusy() || c.Snapshot().LastOutcome != nil {
				t.Fatalf("unauthorized receive = %+v, abort = %+v", c.Snapshot(), f)
			}
		}
		beginFrame(t, b, 1, 0, 0)
		checkAborted()
		askReceive(t, b, wire.ReceiveAsk{MAC: [6]byte{1, 2, 3, 4, 5, 6}})
		beginFrame(t, b, 1, 0, 0)
		checkAborted()
		askReceive(t, b, wire.ReceiveAsk{MAC: [6]byte{9, 2, 3, 4, 5, 6}})
		req := c.Snapshot().PendingReceive
		c.AcceptReceive(req.Generation, req.ID)
		synctest.Wait()
		beginFrame(t, b, 1, 0, 0)
		checkAborted()
	})
}

func TestDamagedAbortCannotLeaveApprovedSlotStuck(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边")
		c, stop := runController(t, ports, dir)
		defer stop()
		c.SetReceiveMode("auto")
		synctest.Wait()
		askReceive(t, b, wire.ReceiveAsk{})
		frame, err := wire.Encode(wire.Frame{Type: wire.TransferAbort, ID: receiveID, Payload: []byte{wire.StatusTimeout}})
		if err != nil {
			t.Fatal(err)
		}
		frame[12] ^= 1
		if err := b.EmitBytes(frame); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if c.Snapshot().TransferBusy() || len(c.History().Records) != 0 {
			t.Fatalf("damaged abort left reservation = %+v", c.Snapshot())
		}
	})
}
