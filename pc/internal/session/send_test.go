package session_test

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

var recipient = wire.Peer{MAC: [6]byte{2, 3, 4, 5, 6, 7}, Name: "书房 Mac"}

type pausedUSB struct {
	serial.Transport
	resume <-chan struct{}
}

func (p pausedUSB) Open(port serial.Port) (io.ReadWriteCloser, error) {
	h, err := p.Transport.Open(port)
	if err != nil {
		return nil, err
	}
	return pausedWrite{h, p.resume}, nil
}

type pausedWrite struct {
	io.ReadWriteCloser
	resume <-chan struct{}
}

func (h pausedWrite) Write(p []byte) (int, error) {
	if len(p) >= 16 && p[4] == wire.SendData {
		<-h.resume
	}
	return h.ReadWriteCloser.Write(p)
}

func TestCancelWhileUSBWriteIsPendingKeepsUIResponsiveAndOrdersNextSend(t *testing.T) {
	path, cfg := sourceFile(t, make([]byte, 16384)), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		resume := make(chan struct{})
		c, stop := runController(t, pausedUSB{ports, resume}, cfg)
		defer stop()
		defer func() {
			if resume != nil {
				close(resume)
			}
		}()
		c.SendFiles(recipient, []string{path})
		synctest.Wait()
		id := latestFrame(t, b, wire.SendStart).ID
		emitSend(t, b, id, wire.CmdAck, []byte{0, 0})
		emitSend(t, b, id, wire.SendState, []byte{4, 0})
		emitSend(t, b, id, wire.SendCredit, credit(16384, 0))
		c.CancelTransfer(c.Snapshot().Active)
		synctest.Wait()
		if s := c.Snapshot(); s.Active != nil || s.LastOutcome == nil || s.LastOutcome.Status != "cancelled" {
			t.Fatalf("pending USB write blocked cancellation: %+v", s)
		}
		c.SendFiles(recipient, []string{path})
		synctest.Wait()
		if a := c.Snapshot().Active; a == nil || a.ID == id {
			t.Fatal("session stopped handling user actions")
		}
		close(resume)
		resume = nil
		synctest.Wait()
		frames := b.Received()
		n := len(frames)
		if frames[n-3].Type != wire.SendData || frames[n-3].ID != id || frames[n-2].Type != wire.TransferAbort || frames[n-2].ID != id || frames[n-1].Type != wire.SendStart || frames[n-1].ID == id || count(b, wire.SendEnd) != 0 {
			t.Fatal("pending write, abort and next send reached bridge out of order")
		}
	})
}

func TestCancelSendAtEachStageAndIgnoreLateCredits(t *testing.T) {
	for _, stage := range []byte{0, 1, 2, 3, 4} {
		path, cfg := sourceFile(t, []byte("文件")), t.TempDir()
		synctest.Test(t, func(t *testing.T) {
			ports := simulator.New()
			b := ports.Add(portA, "桌边桥接器")
			c, stop := runController(t, ports, cfg)
			defer stop()
			c.SendFiles(recipient, []string{path})
			synctest.Wait()
			id := latestFrame(t, b, wire.SendStart).ID
			if stage != 0 {
				emitSend(t, b, id, wire.CmdAck, []byte{0, 0})
				emitSend(t, b, id, wire.SendState, []byte{stage, 0})
			}
			c.SendFiles(recipient, []string{path})
			c.RefreshPeers(true)
			synctest.Wait()
			if !strings.Contains(c.Snapshot().Message, "正在进行") || count(b, wire.SendStart) != 1 || count(b, wire.RefreshPeers) != 0 {
				t.Fatal("concurrent send/refresh accepted or silent")
			}
			c.CancelTransfer(c.Snapshot().Active)
			synctest.Wait()
			frame := latestFrame(t, b, wire.TransferAbort)
			if frame.ID != id || !bytes.Equal(frame.Payload, []byte{wire.StatusAborted}) {
				t.Fatalf("stage %d abort: %+v", stage, frame)
			}
			if s := c.Snapshot(); s.Active != nil || s.LastOutcome == nil || s.LastOutcome.Status != "cancelled" {
				t.Fatalf("cancel stage %d: %+v", stage, s)
			}
			emitSend(t, b, id, wire.SendCredit, credit(6, 0))
			emitSend(t, b, id, wire.SendState, []byte{6, wire.StatusAborted})
			if count(b, wire.SendData) != 0 || count(b, wire.SendEnd) != 0 || count(b, wire.TransferAbort) != 1 {
				t.Fatal("stale transfer emitted frames")
			}
			if err := os.Remove(path); err != nil {
				t.Fatalf("cancel left source open: %v", err)
			}
		})
	}
}

func TestSendStopsOnSessionAndProtocolFaults(t *testing.T) {
	for _, tc := range []struct{ name, detail string }{
		{"peer rejected", "拒绝"}, {"unreachable", "无法连接"}, {"timeout", "超时"}, {"remote abort", "校验"}, {"bad CRC", "校验"}, {"unplug", "断开"}, {"reboot", "断开"}, {"session expired", "断开"}, {"manual disconnect", "断开"}, {"no start ack", "超时"}, {"start refused", "正在传输"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, cfg := sourceFile(t, []byte("文件")), t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				ports := simulator.New()
				b := ports.Add(portA, "桌边桥接器")
				c, stop := runController(t, ports, cfg)
				defer stop()
				c.SendFiles(recipient, []string{path})
				synctest.Wait()
				id := latestFrame(t, b, wire.SendStart).ID
				if tc.name != "no start ack" && tc.name != "start refused" {
					emitSend(t, b, id, wire.CmdAck, []byte{0, 0})
				}
				abort := byte(0)
				status := session.TransferFailed
				switch tc.name {
				case "peer rejected":
					emitSend(t, b, id, wire.SendState, []byte{6, wire.StatusPeerRejected})
				case "unreachable":
					emitSend(t, b, id, wire.SendState, []byte{6, wire.StatusPeerUnreachable})
				case "timeout":
					emitSend(t, b, id, wire.SendState, []byte{6, wire.StatusTimeout})
				case "remote abort":
					emitSend(t, b, id, wire.TransferAbort, []byte{wire.StatusCRCError})
				case "bad CRC":
					p, _ := wire.Encode(wire.Frame{Type: wire.SendState, ID: id, Payload: []byte{2, 0}})
					p[12] ^= 1
					if err := b.EmitBytes(p); err != nil {
						t.Fatal(err)
					}
					abort = wire.StatusCRCError
				case "unplug":
					ports.Remove(portA)
				case "reboot":
					emitSend(t, b, 0, wire.Ready, []byte{wire.Version, 0})
				case "session expired":
					emitSend(t, b, id, wire.CmdAck, []byte{wire.StatusNoSession, 0})
				case "manual disconnect":
					c.Disconnect()
					synctest.Wait()
					if c.Snapshot().Active == nil || count(b, wire.Goodbye) != 0 {
						t.Fatal("disconnect skipped confirmation")
					}
					c.DisconnectIf(id)
					abort = wire.StatusAborted
					status = "cancelled"
				case "no start ack":
					time.Sleep(3 * time.Second)
					abort = wire.StatusTimeout
				case "start refused":
					emitSend(t, b, id, wire.CmdAck, []byte{wire.StatusBusy, 0})
				}
				synctest.Wait()
				s := c.Snapshot()
				if s.Active != nil || s.LastOutcome == nil || s.LastOutcome.Status != status || !strings.Contains(s.LastOutcome.Detail, tc.detail) || !strings.Contains(s.Message, tc.detail) {
					t.Fatalf("fault %s: banner=%q active=%+v outcome=%+v", tc.name, s.Message, s.Active, s.LastOutcome)
				}
				if abort != 0 {
					f := latestFrame(t, b, wire.TransferAbort)
					if f.ID != id || !bytes.Equal(f.Payload, []byte{abort}) {
						t.Fatalf("abort: %+v", f)
					}
				}
				if tc.name == "manual disconnect" {
					frames := b.Received()
					if n := len(frames); frames[n-2].Type != wire.TransferAbort || frames[n-1].Type != wire.Goodbye {
						t.Fatal("missing ordered abort/goodbye")
					}
				}
				if err := os.Remove(path); err != nil {
					t.Fatalf("source handle remained open: %v", err)
				}
				c.DismissMessage()
				synctest.Wait()
				if s := c.Snapshot(); s.Message != "" || s.LastOutcome == nil {
					t.Fatal("dismiss did not clear only banner")
				}
			})
		})
	}
}

func sourceFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "会议 记录.txt")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func latestFrame(t *testing.T, b *simulator.Bridge, kind byte) wire.Frame {
	t.Helper()
	frames := b.Received()
	for i := len(frames) - 1; i >= 0; i-- {
		if frames[i].Type == kind {
			return frames[i]
		}
	}
	t.Fatalf("bridge never received message %#x", kind)
	return wire.Frame{}
}

func emitSend(t *testing.T, b *simulator.Bridge, id uint32, kind byte, p []byte) {
	t.Helper()
	if err := b.Emit(wire.Frame{Type: kind, ID: id, Payload: p}); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
}

func credit(allow, consumed uint64) []byte {
	p := binary.LittleEndian.AppendUint64(nil, allow)
	return binary.LittleEndian.AppendUint64(p, consumed)
}

func TestInvalidCreditAndPrematureDoneAbortWithoutMoreData(t *testing.T) {
	path, cfg := sourceFile(t, make([]byte, 70000)), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c, stop := runController(t, ports, cfg)
		defer stop()
		for _, tc := range []struct {
			name    string
			kind    byte
			payload []byte
		}{
			{"short", wire.SendCredit, []byte{1}},
			{"backward grant", wire.SendCredit, credit(6, 7)},
			{"backward consumption", wire.SendCredit, credit(14, 6)},
			{"unissued bytes", wire.SendCredit, credit(30, 15)},
			{"window too wide", wire.SendCredit, credit(70000, 7)},
			{"past EOF", wire.SendCredit, credit(70001, 14)},
			{"early DONE", wire.SendState, []byte{5, 0}},
		} {
			c.SendFiles(recipient, []string{path})
			synctest.Wait()
			id := latestFrame(t, b, wire.SendStart).ID
			emitSend(t, b, id, wire.CmdAck, []byte{0, 0})
			emitSend(t, b, id, wire.SendState, []byte{4, 0})
			emitSend(t, b, id, wire.SendCredit, credit(14, 0))
			emitSend(t, b, id, wire.SendCredit, credit(14, 7))
			before := count(b, wire.SendData)
			emitSend(t, b, id, tc.kind, tc.payload)
			s := c.Snapshot()
			abort := latestFrame(t, b, wire.TransferAbort)
			if s.Active != nil || s.LastOutcome == nil || s.LastOutcome.Status != "failed" || abort.ID != id || !bytes.Equal(abort.Payload, []byte{wire.StatusInvalidArg}) || count(b, wire.SendData) != before {
				t.Fatalf("bad %s: %+v", tc.name, s)
			}
		}
	})
}

func TestSendFollowsCreditThroughWirelessDrainAndCommitsOnlyOnDone(t *testing.T) {
	data := bytes.Repeat([]byte("123"), 32768)
	path, cfg := sourceFile(t, data), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c, stop := runController(t, ports, cfg)
		defer stop()
		c.SendFiles(recipient, []string{path})
		synctest.Wait()
		start := latestFrame(t, b, wire.SendStart)
		id, p := start.ID, start.Payload
		name := filepath.Base(path)
		if id == 0 || id > 0x7fffffff || len(p) != 18+len(name) || !bytes.Equal(p[:8], []byte{2, 3, 4, 5, 6, 7, 0, 0}) || binary.LittleEndian.Uint64(p[8:]) != uint64(len(data)) || binary.LittleEndian.Uint16(p[16:]) != uint16(len(name)) || string(p[18:]) != name {
			t.Fatalf("SEND_START: %+v", start)
		}
		emitSend(t, b, id, wire.CmdAck, []byte{0, 0})
		for i, stage := range []string{"唤醒中", "连接中", "等待接受", "传输中"} {
			emitSend(t, b, id, wire.SendState, []byte{byte(i + 1), 0})
			if a := c.Snapshot().Active; a == nil || a.Stage != stage || a.Direction != session.Sending || a.Peer != recipient || a.Total != uint64(len(data)) || a.Name != name || a.FileCount != 1 {
				t.Fatalf("stage %q: %+v", stage, a)
			}
		}
		checkData := func(n int) {
			t.Helper()
			var got []byte
			for _, f := range b.Received() {
				if f.Type == wire.SendData {
					if f.ID != id || len(f.Payload) == 0 || len(f.Payload) > 4096 {
						t.Fatalf("bad chunk: id=%d length=%d", f.ID, len(f.Payload))
					}
					got = append(got, f.Payload...)
				}
			}
			if !bytes.Equal(got, data[:n]) {
				t.Fatalf("source prefix length %d, want %d", len(got), n)
			}
		}
		checkData(0)
		emitSend(t, b, id, wire.SendCredit, credit(8193, 0))
		checkData(8193)
		emitSend(t, b, id, wire.SendCredit, credit(65536, 0))
		checkData(65536)
		if a := c.Snapshot().Active; a.Bytes != 0 || a.Rate != 0 || count(b, wire.SendEnd) != 0 {
			t.Fatalf("first credit: %+v", a)
		}
		emitSend(t, b, id, wire.SendCredit, credit(98304, 32768))
		checkData(len(data))
		end := latestFrame(t, b, wire.SendEnd)
		if end.ID != id || len(end.Payload) != 12 || binary.LittleEndian.Uint64(end.Payload) != 98304 || binary.LittleEndian.Uint32(end.Payload[8:]) != crc32.ChecksumIEEE(data) {
			t.Fatal("wrong SEND_END summary")
		}
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if a := c.Snapshot().Active; a == nil || a.Bytes != 32768 || a.Rate != 65536 {
			t.Fatalf("wireless telemetry after SEND_END: %+v", a)
		}
		emitSend(t, b, id, wire.SendCredit, credit(98304, 65536))
		if a := c.Snapshot().Active; a == nil || a.Bytes != 65536 {
			t.Fatalf("wireless drain: %+v", a)
		}
		emitSend(t, b, id, wire.SendCredit, credit(98304, 98304))
		if s := c.Snapshot(); s.Active == nil || s.Active.Bytes != 98304 || s.LastOutcome != nil || count(b, wire.SendEnd) != 1 {
			t.Fatalf("pending remote confirmation: %+v", s)
		}
		emitSend(t, b, id, wire.SendState, []byte{5, 0})
		if s := c.Snapshot(); s.Active != nil || s.LastOutcome == nil || s.LastOutcome.Status != "success" || len(s.LastOutcome.Paths) != 1 || s.LastOutcome.Paths[0] != path {
			t.Fatalf("remote commit: %+v", s)
		}
	})
}

func TestRejectsInvalidSourceBeforeContactingBridge(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "空文件")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(dir, "超大文件")
	if err := os.WriteFile(large, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, 1<<30+1); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		for _, tc := range []struct {
			paths  []string
			reason string
		}{
			{[]string{empty, large}, "一个"}, {[]string{dir}, "文件夹"},
			{[]string{empty}, "空文件"}, {[]string{large}, "上限"},
			{[]string{filepath.Join(dir, strings.Repeat("名", 86))}, "文件名"},
			{[]string{filepath.Join(dir, string([]byte{0xff}))}, "文件名"},
			{[]string{filepath.Join(dir, "不见了")}, "读取"},
		} {
			c.SendFiles(recipient, tc.paths)
			synctest.Wait()
			s := c.Snapshot()
			if s.Active != nil || s.LastOutcome != nil || !strings.Contains(s.Message, tc.reason) || count(b, wire.SendStart) != 0 {
				t.Fatalf("rejection for %q: active=%v, banner=%q, history=%v", tc.paths, s.Active, s.Message, s.LastOutcome)
			}
		}
	})
}
