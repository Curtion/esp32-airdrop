package session_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

func requireEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("left files in %q: %v (%v)", dir, entries, err)
	}
}

func TestReceiveWindowIgnoresStaleFramesAndResetsAfterAbort(t *testing.T) {
	cfg, save := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c, stop := runController(t, ports, cfg)
		defer stop()
		c.ChangeSaveDir(save)
		c.SetReceiveMode("auto")
		synctest.Wait()
		data := dvzipMembers("a")
		begin := func() {
			askReceive(t, b, wire.ReceiveAsk{MAC: [6]byte{1, 2, 3, 4, 5, 6}})
			wantDecision(t, b, 1)
			beginFrame(t, b, 1, uint64(len(data)), 0)
			emitReceive(t, b, wire.RecvData, data[:1])
		}
		begin()
		if err := b.Emit(wire.Frame{Type: wire.RecvData, ID: receiveID + 1, Payload: data[1:2]}); err != nil {
			t.Fatal(err)
		}
		emitReceive(t, b, wire.TransferAbort, []byte{wire.StatusAborted})
		emitReceive(t, b, wire.RecvData, data[1:2])
		begin()
		emitReceive(t, b, wire.RecvData, nil)
		if f := latestFrame(t, b, wire.TransferAbort); !bytes.Equal(f.Payload, []byte{wire.StatusInvalidArg}) {
			t.Fatalf("empty data abort = %+v", f)
		}
		begin()
		if count(b, wire.RecvCredit) != 0 {
			t.Fatal("credit issued for stale or invalid data, or inherited across jobs")
		}
		emitReceive(t, b, wire.RecvData, data[1:])
		if f := latestFrame(t, b, wire.RecvCredit); f.ID != receiveID || !bytes.Equal(f.Payload, []byte{2, 0, 0, 0}) {
			t.Fatalf("first credit after restart = %+v", f)
		}
		emitReceive(t, b, wire.RecvEnd, checksumRequest(data))
		wantAck(t, b, wire.StatusOK, 1, data)
	})
}

type stalledCreditTransport struct{ serial.Transport }

func (p stalledCreditTransport) Open(port serial.Port) (io.ReadWriteCloser, error) {
	h, err := p.Transport.Open(port)
	if err != nil {
		return nil, err
	}
	return stalledCreditPort{h, make(chan struct{})}, nil
}

type stalledCreditPort struct {
	io.ReadWriteCloser
	closed chan struct{}
}

func (h stalledCreditPort) Write(p []byte) (int, error) {
	if len(p) >= 16 && p[4] == wire.RecvCredit {
		<-h.closed
		return 0, io.ErrClosedPipe
	}
	return h.ReadWriteCloser.Write(p)
}

func (h stalledCreditPort) Close() error {
	close(h.closed)
	return h.ReadWriteCloser.Close()
}

func TestReceiveCreditTimeoutReleasesSessionWithoutPublishing(t *testing.T) {
	cfg, save := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c, stop := runController(t, stalledCreditTransport{ports}, cfg)
		defer stop()
		c.ChangeSaveDir(save)
		synctest.Wait()
		data := dvzipMembers("a")
		beginReceive(t, c, b, 1, 0, 0)
		emitReceive(t, b, wire.RecvData, data[:len(data)-4])
		emitReceive(t, b, wire.RecvData, data[len(data)-4:])
		time.Sleep(4 * time.Second)
		synctest.Wait()
		requireEmpty(t, save)
		s := c.Snapshot()
		if s.Phase != session.Connected || s.TransferBusy() || s.LastOutcome == nil || s.LastOutcome.Status != session.TransferFailed || count(b, wire.RecvAck) != 0 {
			t.Fatalf("after stalled credit: %+v", s)
		}
	})
}

func TestReceiveFailureRemovesStagingAndEveryPartialMember(t *testing.T) {
	for _, name := range []string{"invalid path", "reserved name", "wrong crc", "bad USB frame", "unplug", "cancel", "peer abort"} {
		t.Run(name, func(t *testing.T) {
			cfg, save := t.TempDir(), t.TempDir()
			data := dvzipMembers("可用.txt", "第二份")
			switch name {
			case "invalid path":
				data = dvzipMembers("可用.txt", "../错误")
			case "reserved name":
				data = dvzipMembers("可用.txt", "AUX.txt")
			}
			synctest.Test(t, func(t *testing.T) {
				ports := simulator.New()
				b := ports.Add(portA, "桥接器")
				c, stop := runController(t, ports, cfg)
				defer stop()
				c.ChangeSaveDir(save)
				synctest.Wait()
				var contentLen uint64
				if name == "wrong crc" {
					contentLen = uint64(len(data))
				}
				beginReceive(t, c, b, 2, contentLen, 0)
				if name == "bad USB frame" || name == "unplug" || name == "cancel" || name == "peer abort" {
					// Send enough bytes to stage the first file while keeping the archive open.
					emitReceive(t, b, wire.RecvData, data[:len(data)-4])
				} else {
					emitReceive(t, b, wire.RecvData, data)
				}
				switch name {
				case "bad USB frame":
					broken, err := wire.Encode(wire.Frame{Type: wire.RecvEnd, ID: receiveID, Payload: checksumRequest(data)})
					if err != nil {
						t.Fatal(err)
					}
					broken[12] ^= 1
					if err := b.EmitBytes(broken); err != nil {
						t.Fatal(err)
					}
				case "unplug":
					ports.Remove(portA)
				case "cancel":
					c.CancelTransfer(c.Snapshot().Active)
				case "peer abort":
					emitReceive(t, b, wire.TransferAbort, []byte{wire.StatusAborted})
				case "wrong crc":
					check := checksumRequest(data)
					check[8] ^= 1
					emitReceive(t, b, wire.RecvEnd, check)
					wantAck(t, b, wire.StatusCRCError, 0, data)
				default:
					// Streaming decode rejects unsafe/reserved paths immediately with STORAGE_ERROR.
					frames := b.Received()
					f := frames[len(frames)-1]
					if f.Type != wire.RecvAck || f.ID != receiveID || len(f.Payload) != 8 || f.Payload[0] != 0 || f.Payload[1] != wire.StatusStorageError || f.Payload[2] != 0 || f.Payload[3] != 0 {
						t.Fatalf("wrong storage error acknowledgment: %+v", f)
					}
				}
				synctest.Wait()
				requireEmpty(t, save)
				s := c.Snapshot()
				if s.Active != nil || s.LastOutcome == nil || s.LastOutcome.Detail == "" || len(s.LastOutcome.Paths) != 0 {
					t.Fatalf("outcome %+v", s)
				}
				want := session.TransferFailed
				if name == "cancel" || name == "peer abort" {
					want = "cancelled"
				}
				if s.LastOutcome.Status != want {
					t.Fatalf("status %q, want %q", s.LastOutcome.Status, want)
				}
				if name == "cancel" || name == "bad USB frame" {
					reason := byte(wire.StatusAborted)
					if name == "bad USB frame" {
						reason = wire.StatusCRCError
					}
					fs := b.Received()
					f := fs[len(fs)-1]
					if f.Type != wire.TransferAbort || f.ID != receiveID || !bytes.Equal(f.Payload, []byte{reason}) {
						t.Fatalf("abort frame %+v", f)
					}
				}
			})
		})
	}
}

// Fail the final serial write after the files have reached the destination.
type refuseCommit struct {
	serial.Transport
	seen chan bool
	path string
}

func (p refuseCommit) Open(port serial.Port) (io.ReadWriteCloser, error) {
	h, err := p.Transport.Open(port)
	if err != nil {
		return nil, err
	}
	return commitPort{h, p}, nil
}

type commitPort struct {
	io.ReadWriteCloser
	p refuseCommit
}

func (h commitPort) Write(data []byte) (int, error) {
	if len(data) >= 24 && data[4] == wire.RecvAck && data[16] == 0 && data[17] == wire.StatusOK {
		info, err := os.Stat(h.p.path)
		h.p.seen <- err == nil && info.Size() == int64(len("苹果文件"))
		return 0, io.ErrClosedPipe
	}
	return h.ReadWriteCloser.Write(data)
}

func TestFailedCommitWriteRollsBackAndLeavesReopenedSessionReady(t *testing.T) {
	cfg, save := t.TempDir(), t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		seen := make(chan bool, 1)
		c, stop := runController(t, refuseCommit{ports, seen, filepath.Join(save, "a")}, cfg)
		defer stop()
		c.ChangeSaveDir(save)
		synctest.Wait()
		data := dvzipMembers("a", "b")
		beginReceive(t, c, b, 2, 0, 0)
		emitReceive(t, b, wire.RecvData, data)
		select {
		case ok := <-seen:
			if !ok {
				t.Fatal("files missing at commit")
			}
		default:
			t.Fatal("no final acknowledgment attempt")
		}
		requireEmpty(t, save)
		s := c.Snapshot()
		if s.Phase != session.Connected || s.Active != nil || s.LastOutcome == nil || s.LastOutcome.Status != "failed" {
			t.Fatalf("after failed ACK %+v", s)
		}
	})
}
