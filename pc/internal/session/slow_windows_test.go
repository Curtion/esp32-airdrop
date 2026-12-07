package session_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"golang.org/x/sys/windows"
)

// A Level 1 oplock makes NTFS suspend the exclusive rename until we close
// the file handle. This exercises a real, slow publish with the normal worker.
func holdStagedFile(t *testing.T, name string) (windows.Handle, func()) {
	t.Helper()
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(h)
		t.Fatal(err)
	}
	ov := &windows.Overlapped{HEvent: ev}
	const fsctlRequestOplockLevel1 = 0x90000
	var n uint32
	err = windows.DeviceIoControl(h, fsctlRequestOplockLevel1, nil, 0, nil, 0, &n, ov)
	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		windows.CloseHandle(h)
		windows.CloseHandle(ev)
		t.Fatalf("cannot hold staged file: %v", err)
	}
	return ev, func() {
		windows.CancelIoEx(h, ov)
		windows.GetOverlappedResult(h, ov, &n, true)
		windows.CloseHandle(h)
		windows.CloseHandle(ev)
	}
}

func waitForSlowTransfer(t *testing.T, label string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", label)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSlowArchivePublicationKeepsHeartbeatAndAcceptsCancellation(t *testing.T) {
	if testing.Short() {
		t.Skip("uses the actual fifteen-second session timeout")
	}
	dir, save := t.TempDir(), t.TempDir()
	ports := simulator.New()
	b := ports.Add(portA, "桥接器")
	c := session.New(ports, dir)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { cancel(); <-done }()
	c.ChangeSaveDir(save)
	waitForSlowTransfer(t, "session and save directory", func() bool { s := c.Snapshot(); return s.Phase == session.Connected && s.SaveDir == save })

	// Subsequent members keep extraction busy while we open the first fully
	// extracted file. No file published to the final directory is modified.
	files := make([]string, 512)
	for i := range files {
		files[i] = fmt.Sprintf("照片-%03d.txt", i)
	}
	data := dvzipMembers(files...)
	emit := func(kind byte, p []byte) {
		t.Helper()
		if err := b.Emit(wire.Frame{Type: kind, ID: receiveID, Payload: p}); err != nil {
			t.Fatal(err)
		}
	}
	emit(wire.RecvAsk, make([]byte, 18))
	waitForSlowTransfer(t, "receive authorization", func() bool { return c.Snapshot().PendingReceive != nil })
	ask := c.Snapshot().PendingReceive
	c.AcceptReceive(ask.Generation, ask.ID)
	waitForSlowTransfer(t, "authorized reservation", func() bool { return c.Snapshot().ReservedReceive != nil })
	emit(wire.RecvBegin, make([]byte, 24))
	for chunk := range slices.Chunk(data, wire.MaxPayload) {
		emit(wire.RecvData, chunk)
	}
	emit(wire.RecvEnd, checksumRequest(data))

	var staged string
	waitForSlowTransfer(t, "staged archive members", func() bool {
		entries, err := os.ReadDir(save)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(save, entry.Name())
			members, err := os.ReadDir(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(members) >= 2 {
				staged = filepath.Join(path, members[0].Name())
				return true
			}
		}
		return false
	})
	event, closeFile := holdStagedFile(t, staged)
	release := sync.OnceFunc(closeFile)
	defer release()
	state, err := windows.WaitForSingleObject(event, 10000)
	if err != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("publication did not attempt the held file: state %d, error %v", state, err)
	}

	pings := count(b, wire.Ping)
	time.Sleep(16 * time.Second)
	if s := c.Snapshot(); s.Phase != session.Connected || s.Active == nil || count(b, wire.Ping)-pings < 3 || count(b, wire.Hello) != 2 || count(b, wire.RecvAck) != 0 {
		t.Fatalf("session during blocked publication: phase %d, active %+v, heartbeats %d", s.Phase, s.Active, count(b, wire.Ping)-pings)
	}
	c.CancelTransfer(c.Snapshot().Active)
	waitForSlowTransfer(t, "cancel during blocked publication", func() bool {
		if c.Snapshot().Active != nil {
			return false
		}
		for _, f := range b.Received() {
			if f.Type == wire.TransferAbort && f.ID == receiveID && len(f.Payload) == 1 && f.Payload[0] == wire.StatusAborted {
				return true
			}
		}
		return false
	})
	release()
	waitForSlowTransfer(t, "rollback of staged and published files", func() bool {
		entries, err := os.ReadDir(save)
		if err != nil {
			t.Fatal(err)
		}
		return len(entries) == 0
	})
}
