package session_test

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

func TestOfflineHistoryRestoresTerminalTransfersAndPublishedFileSizes(t *testing.T) {
	cfg, dest := t.TempDir(), t.TempDir()
	path := sourceFile(t, []byte("hello"))
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边")
		c, stop := runController(t, ports, cfg)
		c.ChangeSaveDir(dest)
		synctest.Wait()
		archive := dvzipMembers("苹果.txt", "文档.txt")
		beginReceive(t, c, b, 2, uint64(len(archive)), 0)
		emitReceive(t, b, wire.RecvData, archive)
		emitReceive(t, b, wire.RecvEnd, checksumRequest(archive))
		beginReceive(t, c, b, 1, 0, 9)
		c.CancelTransfer(c.Snapshot().Active)
		synctest.Wait()
		c.SendFiles(recipient, []string{path})
		synctest.Wait()
		id := latestFrame(t, b, wire.SendStart).ID
		emitSend(t, b, id, wire.CmdAck, []byte{0, 0})
		emitSend(t, b, id, wire.SendState, []byte{6, wire.StatusPeerRejected})
		stop()
		offline, stopOffline := runController(t, simulator.New(), cfg)
		defer stopOffline()
		history := offline.History().Records
		if len(history) != 3 {
			t.Fatalf("want three records after restart, got %+v", history)
		}
		failed, cancelled, received := history[0], history[1], history[2]
		if failed.Direction != session.Sending || failed.Peer != recipient || failed.Name != filepath.Base(path) || failed.Total != 5 || failed.Status != "failed" || failed.Detail == "" {
			t.Fatalf("failed send: %+v", failed)
		}
		if cancelled.Status != "cancelled" || cancelled.Direction != session.Receiving || cancelled.Detail == "" || cancelled.ID == received.ID || cancelled.ID == "" {
			t.Fatalf("cancelled receive with reused wire ID: %+v", cancelled)
		}
		if received.Direction != session.Receiving || received.Status != "success" || received.Total != 24 || received.Peer.MAC != [6]byte{1, 2, 3, 4, 5, 6} || received.Completed.IsZero() || received.ID == "" || received.Name != "苹果.txt" || received.FileCount != 2 || len(received.Paths) != 2 || received.Paths[0] != filepath.Join(dest, "苹果.txt") {
			t.Fatalf("completed receive: %+v", received)
		}
	})
}

func TestHistoryRetainsNewestHundredThroughRestart(t *testing.T) {
	cfg := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c, stop := runController(t, ports, cfg)
		for n := 1; n <= 102; n++ {
			beginReceive(t, c, b, 1, 0, uint64(n))
			c.CancelTransfer(c.Snapshot().Active)
			synctest.Wait()
			time.Sleep(time.Millisecond)
		}
		stop()
		c, stop = runController(t, simulator.New(), cfg)
		defer stop()
		rows := c.History().Records
		if len(rows) != 100 || rows[0].Total != 102 || rows[99].Total != 3 {
			t.Fatalf("retained %d records, want 102 down to 3", len(rows))
		}
		for i := 1; i < len(rows); i++ {
			if !rows[i].Completed.Before(rows[i-1].Completed) {
				t.Fatalf("unordered history: %v followed by %v", rows[i-1].Completed, rows[i].Completed)
			}
		}
	})
}

func TestCorruptHistoryStartsEmptyAndAcceptsNewTransfers(t *testing.T) {
	for _, damaged := range []string{"[{", "[{}]"} {
		cfg := t.TempDir()
		if err := os.WriteFile(filepath.Join(cfg, "history.json"), []byte(damaged), 0600); err != nil {
			t.Fatal(err)
		}
		synctest.Test(t, func(t *testing.T) {
			ports := simulator.New()
			b := ports.Add(portA, "桌边")
			c, stop := runController(t, ports, cfg)
			defer stop()
			if c.Snapshot().Phase != session.Connected || len(c.History().Records) != 0 {
				t.Fatalf("damaged history %q: phase %v, history %+v", damaged, c.Snapshot().Phase, c.History())
			}
			beginReceive(t, c, b, 1, 0, 9)
			c.CancelTransfer(c.Snapshot().Active)
			synctest.Wait()
			stop()
			c, stop = runController(t, simulator.New(), cfg)
			defer stop()
			if rows := c.History().Records; len(rows) != 1 || rows[0].Status != "cancelled" {
				t.Fatalf("recovered history: %+v", rows)
			}
		})
	}
}
func TestSuccessfulSendHistoryRestoresAbsoluteSourcePath(t *testing.T) {
	cfg, src := t.TempDir(), t.TempDir()
	t.Chdir(src)
	if err := os.WriteFile("会议.txt", []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边")
		c, stop := runController(t, ports, cfg)
		defer stop()
		c.SendFiles(recipient, []string{"会议.txt"})
		synctest.Wait()
		id := latestFrame(t, b, wire.SendStart).ID
		emitSend(t, b, id, wire.CmdAck, []byte{0, 0})
		emitSend(t, b, id, wire.SendState, []byte{4, 0})
		emitSend(t, b, id, wire.SendCredit, credit(5, 0))
		emitSend(t, b, id, wire.SendCredit, credit(5, 5))
		emitSend(t, b, id, wire.SendState, []byte{5, 0})
		stop()
		c, stop = runController(t, simulator.New(), cfg)
		defer stop()
		rows := c.History().Records
		if len(rows) != 1 || rows[0].Status != "success" || rows[0].Direction != session.Sending || rows[0].Total != 5 || len(rows[0].Paths) != 1 || rows[0].Paths[0] != filepath.Join(src, "会议.txt") {
			t.Fatalf("completed send after restart: %+v", rows)
		}
	})
}
func TestTransferStatusLabelsIncludeUnknownValues(t *testing.T) {
	for value, label := range map[session.TransferStatus]string{
		"success": "成功", "failed": "失败", "cancelled": "已取消", "future": "未知状态",
	} {
		if got := value.Label(); got != label {
			t.Errorf("status %q appears as %q, want %q", value, got, label)
		}
	}
}
