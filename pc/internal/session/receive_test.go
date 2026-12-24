package session_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

const receiveID uint32 = 0x80000001

// The peripheral sends a stored DVZip block containing portable ASCII CPIO.
func dvzipMembers(files ...string) []byte {
	var cpio []byte
	member := func(name, data string) {
		header := fmt.Sprintf("07070700000100000110064400000000000000000100000000000000000%06o%011o", len(name)+1, len(data))
		cpio = append(cpio, header+name+"\x00"+data...)
	}
	for _, name := range files {
		member(name, "苹果文件")
	}
	member("TRAILER!!!", "")
	block := binary.BigEndian.AppendUint32(nil, 0x80000000|uint32(len(cpio)))
	return append(block, cpio...)
}

func beginReceive(t *testing.T, c *session.Controller, b *simulator.Bridge, files uint16, length, estimate uint64) {
	t.Helper()
	askReceive(t, b, wire.ReceiveAsk{MAC: [6]byte{1, 2, 3, 4, 5, 6}, FileCount: files, Total: estimate})
	req := c.Snapshot().PendingReceive
	if req == nil {
		t.Fatal("missing receive authorization")
	}
	c.AcceptReceive(req.Generation, req.ID)
	synctest.Wait()
	wantDecision(t, b, 1)
	beginFrame(t, b, files, length, estimate)
}

func beginFrame(t *testing.T, b *simulator.Bridge, files uint16, length, estimate uint64) {
	t.Helper()
	p := binary.LittleEndian.AppendUint16([]byte{1, 2, 3, 4, 5, 6}, files)
	p = binary.LittleEndian.AppendUint64(p, length)
	p = binary.LittleEndian.AppendUint64(p, estimate)
	emitReceive(t, b, wire.RecvBegin, p)
}

func emitReceive(t *testing.T, b *simulator.Bridge, kind byte, payload []byte) {
	t.Helper()
	if err := b.Emit(wire.Frame{Type: kind, ID: receiveID, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
}

func checksumRequest(data []byte) []byte {
	p := binary.LittleEndian.AppendUint64(nil, uint64(len(data)))
	return binary.LittleEndian.AppendUint32(p, crc32.ChecksumIEEE(data))
}

func wantAck(t *testing.T, b *simulator.Bridge, status byte, count uint16, data []byte) {
	t.Helper()
	frames := b.Received()
	f := frames[len(frames)-1]
	if f.Type != wire.RecvAck || f.ID != receiveID || len(f.Payload) != 8 || f.Payload[0] != 0 || f.Payload[1] != status || binary.LittleEndian.Uint16(f.Payload[2:4]) != count || binary.LittleEndian.Uint32(f.Payload[4:]) != crc32.ChecksumIEEE(data) {
		t.Fatalf("wrong receive acknowledgment: %+v", f)
	}
}

func TestChunkedReceiveCommitsImmediatelyWithoutEndAndReportsResolvedPeer(t *testing.T) {
	dir, save := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(save, "图片.txt"), []byte("已有"), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边")
		c, stop := runController(t, ports, dir)
		defer stop()
		c.ChangeSaveDir(save)
		synctest.Wait()
		data := dvzipMembers("a/图片.txt", "b/图片.txt")
		beginReceive(t, c, b, 2, 0, 20)
		emitReceive(t, b, wire.RecvData, data[:7])
		c.RefreshPeers(true)
		synctest.Wait()
		if count(b, wire.RefreshPeers) != 0 {
			t.Fatal("discovery was unlocked during receive")
		}
		peer := append([]byte{1, 1, 2, 3, 4, 5, 6, 200, 1, 8}, []byte("Mac mini")...)
		if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: peer}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if a := c.Snapshot().Active; a == nil || a.Total != 20 || a.Peer.DisplayName() != "Mac mini" {
			t.Fatalf("mid-stream telemetry = %+v", a)
		}
		if entries, err := os.ReadDir(save); err != nil || len(entries) != 1 {
			t.Fatalf("published before trailer: %v %v", entries, err)
		}
		// Remaining bytes complete TRAILER!!! — host must commit proactively without RECV_END.
		emitReceive(t, b, wire.RecvData, data[7:])
		wantAck(t, b, wire.StatusOK, 2, data)
		if count(b, wire.RecvCredit) != 1 {
			t.Fatal("expected one cumulative credit for two frames")
		}
		s := c.Snapshot()
		if s.LastOutcome == nil || s.LastOutcome.Name != "图片 (1).txt" || s.LastOutcome.FileCount != 2 || s.LastOutcome.Bytes != uint64(len(data)) || s.LastOutcome.Paths[1] != filepath.Join(save, "图片 (2).txt") {
			t.Fatalf("terminal %+v", s.LastOutcome)
		}
		if old, err := os.ReadFile(filepath.Join(save, "图片.txt")); err != nil || string(old) != "已有" {
			t.Fatalf("existing file %q %v", old, err)
		}
	})
}

func TestLegacyEmptySaveDirectoryUsesDownloads(t *testing.T) {
	cfg := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfg, "config.json"), []byte(`{"last_bridge_serial":"A","save_dir":""}`), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		c, stop := runController(t, simulator.New(), cfg)
		defer stop()
		home, _ := os.UserHomeDir()
		if c.Snapshot().SaveDir != filepath.Join(home, "Downloads", "AirDrop") {
			t.Fatalf("empty stored preference produced %q", c.Snapshot().SaveDir)
		}
	})
}

func TestReceivePublishesOnlyAfterFinalChecksumAndRetainsChosenDirectory(t *testing.T) {
	dir, save := t.TempDir(), filepath.Join(t.TempDir(), "接收")
	data := dvzipMembers("照片.txt")
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(home, "Downloads", "AirDrop"); c.Snapshot().SaveDir != want {
			t.Fatalf("default save dir %q, want %q", c.Snapshot().SaveDir, want)
		}
		c.ChangeSaveDir(save)
		synctest.Wait()
		beginReceive(t, c, b, 1, uint64(len(data)), 4)
		if s := c.Snapshot().Active; s == nil || s.FileCount != 1 || s.Total != uint64(len(data)) || s.Peer.DisplayName() != "01:02:03:04:05:06" {
			t.Fatalf("begin %+v", s)
		}
		emitReceive(t, b, wire.RecvData, data)
		if _, err := os.Stat(filepath.Join(save, "照片.txt")); !os.IsNotExist(err) {
			t.Fatalf("fixed-length receive published before RECV_END: %v", err)
		}
		emitReceive(t, b, wire.RecvEnd, checksumRequest(data))
		wantAck(t, b, wire.StatusOK, 1, data)
		if got, err := os.ReadFile(filepath.Join(save, "照片.txt")); string(got) != "苹果文件" || err != nil {
			t.Fatalf("saved %q %v", got, err)
		}
		s := c.Snapshot()
		if s.Active != nil || s.LastOutcome == nil || s.LastOutcome.Status != "success" || s.LastOutcome.Name != "照片.txt" || len(s.LastOutcome.Paths) != 1 {
			t.Fatalf("terminal %+v", s)
		}
		restarted := session.New(simulator.New(), dir)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); restarted.Run(ctx) }()
		synctest.Wait()
		cancel()
		<-done
		if restarted.Snapshot().SaveDir != save {
			t.Fatalf("reloaded directory %q", restarted.Snapshot().SaveDir)
		}
	})
}

func TestPausedSpoolResumesSameArchiveWithHeartbeatStatsAndBusy(t *testing.T) {
	cfg, save := t.TempDir(), t.TempDir()
	content := bytes.Repeat([]byte("x"), 950333)
	const name = "暂停的文件.bin"
	member := fmt.Sprintf("07070700000100000110064400000000000000000100000000000000000%06o%011o%s\x00", len(name)+1, len(content), name)
	trailer := "0707070000010000011006440000000000000000010000000000000000000001300000000000TRAILER!!!\x00"
	cpio := append(append([]byte(member), content...), trailer...)
	data := append(binary.BigEndian.AppendUint32(nil, 0x80000000|uint32(len(cpio))), cpio...)
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c := session.New(ports, cfg)
		resume := sync.OnceFunc(session.HoldReceiveWorker(c))
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); c.Run(ctx) }()
		defer func() { resume(); cancel(); <-done }()
		c.ChangeSaveDir(save)
		synctest.Wait()
		beginReceive(t, c, b, 1, uint64(len(data)), uint64(len(content)))
		streamed := make(chan error, 1)
		go func() {
			for chunk := range slices.Chunk(data, 999) {
				if err := b.Emit(wire.Frame{Type: wire.RecvData, ID: receiveID, Payload: chunk}); err != nil {
					streamed <- err
					return
				}
			}
			streamed <- b.Emit(wire.Frame{Type: wire.RecvEnd, ID: receiveID, Payload: checksumRequest(data)})
		}()
		synctest.Wait()
		time.Sleep(17 * time.Second)
		synctest.Wait()
		if s := c.Snapshot(); s.Active == nil || s.Active.ID != receiveID || s.Phase != session.Connected || b.DeliveredPongs() < 2 || count(b, wire.Hello) != 2 {
			t.Fatalf("paused receive: phase %v active %+v outcome %+v pongs %d", s.Phase, s.Active, s.LastOutcome, b.DeliveredPongs())
		}
		select {
		case err := <-streamed:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("paused spool blocked the USB control stream")
		}
		// Credits must count short wire frames even though the paused disk
		// worker has not consumed any of the coalesced batches.
		var frames uint32
		for _, f := range b.Received() {
			if f.Type == wire.RecvCredit {
				frames += 2
				if f.ID != receiveID || !bytes.Equal(f.Payload, wire.ReceiveCreditPayload(frames)) {
					t.Fatalf("credit for frame %d = %+v", frames, f)
				}
			}
		}
		if want := uint32((len(data)+998)/999) &^ 1; frames != want {
			t.Fatalf("credited %d frames with paused disk, want %d", frames, want)
		}
		b.SetStats([40]byte{18: 44, 21: 1})
		c.RefreshStats()
		c.RefreshPeers(true)
		synctest.Wait()
		if s := c.Snapshot(); s.Stats.Channel != 44 || s.Stats.ActiveTransfer != 1 || count(b, wire.RefreshPeers) != 0 {
			t.Fatalf("paused controls %+v", s)
		}
		if err := b.Emit(wire.Frame{Type: wire.RecvBegin, ID: receiveID + 1, Payload: make([]byte, 24)}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		other := latestFrame(t, b, wire.TransferAbort)
		if other.ID != receiveID+1 || !bytes.Equal(other.Payload, []byte{wire.StatusBusy}) {
			t.Fatalf("concurrent receive %+v", other)
		}
		resume()
		synctest.Wait()
		wantAck(t, b, wire.StatusOK, 1, data)
		saved, err := os.ReadFile(filepath.Join(save, name))
		if err != nil || !bytes.Equal(content, saved) {
			t.Fatalf("resumed file %d bytes, %v", len(saved), err)
		}
	})
}

func TestCancelCommandOnlyAbortsTheDisplayedGeneration(t *testing.T) {
	cfg := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c, stop := runController(t, ports, cfg)
		defer stop()
		beginReceive(t, c, b, 1, 0, 0)
		first := c.Snapshot().Active
		emitReceive(t, b, wire.TransferAbort, []byte{wire.StatusAborted})
		beginReceive(t, c, b, 1, 0, 0)
		c.CancelTransfer(first)
		synctest.Wait()
		if c.Snapshot().Active == nil || count(b, wire.TransferAbort) != 0 {
			t.Fatal("stale cancel aborted the replacement")
		}
		c.CancelTransfer(c.Snapshot().Active)
		synctest.Wait()
		if c.Snapshot().Active != nil || count(b, wire.TransferAbort) != 1 {
			t.Fatal("current cancel did not abort the transfer")
		}
	})
}

func TestFullReceiveBacklogKeepsTransferUntilCancelled(t *testing.T) {
	cfg := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c := session.New(ports, cfg)
		resume := session.HoldReceiveWorker(c)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); c.Run(ctx) }()
		defer func() { resume(); cancel(); <-done }()
		synctest.Wait()
		beginReceive(t, c, b, 1, 0, 0)
		// No reply can be observed while USB IN is intentionally backpressured.
		b.SetSilent(true)
		sent := make(chan struct{})
		go func() {
			defer close(sent)
			chunk := make([]byte, wire.MaxPayload)
			for range 1024 {
				if b.Emit(wire.Frame{Type: wire.RecvData, ID: receiveID, Payload: chunk}) != nil {
					return
				}
			}
		}()
		synctest.Wait()
		time.Sleep(17 * time.Second)
		synctest.Wait()
		select {
		case <-sent:
			t.Fatal("paused disk did not backpressure a 4 MiB stream")
		default:
		}
		s := c.Snapshot()
		if s.Active == nil || s.Phase != session.Connected || count(b, wire.TransferAbort) != 0 {
			t.Fatalf("backpressured receive %+v", s)
		}
		credits := count(b, wire.RecvCredit)
		if credits == 0 || credits >= 1024/2 {
			t.Fatalf("unexpected credits with full queue: %d", credits)
		}
		c.CancelTransfer(s.Active)
		synctest.Wait()
		if s = c.Snapshot(); s.Active != nil || s.Phase != session.Connected || count(b, wire.TransferAbort) != 1 || count(b, wire.RecvCredit) != credits {
			t.Fatalf("cancel with paused disk %+v", s)
		}
	})
}
