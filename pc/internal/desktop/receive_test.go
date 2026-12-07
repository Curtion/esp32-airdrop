package desktop_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

type fileShell struct{ next, opened, revealed string }

func (f *fileShell) RevealPath(path string) { f.revealed = path }

func (f *fileShell) PickFile() (string, error) { return f.next, nil }

func (f *fileShell) PickDirectory(string) (string, error) { return f.next, nil }
func (f *fileShell) OpenPath(path string) error           { f.opened = path; return nil }

func TestSaveDirectoryCanBeChangedAndOpenedOffline(t *testing.T) {
	base := t.TempDir()
	dest := filepath.Join(t.TempDir(), "接收目录")
	shell := &fileShell{next: dest}
	c := session.New(simulator.New(), base)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { cancel(); <-done }()
	screen := desktop.New(c)
	screen.Files = shell
	view := newWindowTester(screen, 460, 680)
	waitText(t, c, view, "保存目录", "更改")
	if err := view.Click("更改"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, view, dest)
	if err := view.Click("打开"); err != nil {
		t.Fatal(err)
	}
	if shell.opened != dest {
		t.Fatalf("打开目录 = %q", shell.opened)
	}
}

func TestReceiveBarAndConfirmedDisconnect(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "测试桥接器")
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "已同步")
	// One file, unknown HTTP length, expected original size 100 bytes.
	begin := []byte{0, 1, 2, 3, 0xA1, 0xB2, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 100, 0, 0, 0, 0, 0, 0, 0}
	const id = 0x80000001
	if err := b.Emit(wire.Frame{Type: wire.RecvBegin, ID: id, Payload: begin}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "接收 ← 未命名苹果设备 (A1:B2)", "预计 1 个文件", "取消")
	if err := tt.Click("断开"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "中止并断开", "继续传输")
	if err := tt.Click("继续传输"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "取消", "断开")
	if err := tt.Click("断开"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("中止并断开"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "已断开", "串口已释放")
	var ending []byte
	for _, f := range b.Received() {
		if f.Type == wire.TransferAbort || f.Type == wire.Goodbye {
			ending = append(ending, f.Type)
		}
	}
	if !bytes.Equal(ending, []byte{wire.TransferAbort, wire.Goodbye}) {
		t.Fatalf("退出时序 %x", ending)
	}
}
func TestCancelPressCannotAbortReplacementWithReusedWireID(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桥接器")
	c, view := startDisplay(t, ports)
	waitText(t, c, view, "已同步")
	const id = 0x80000001
	emit := func(kind byte, p []byte) {
		t.Helper()
		if err := b.Emit(wire.Frame{Type: kind, ID: id, Payload: p}); err != nil {
			t.Fatal(err)
		}
	}
	header := make([]byte, 24)
	header[5] = 1
	emit(wire.RecvBegin, header)
	waitText(t, c, view, "00:01")
	button, ok := view.Find("取消")
	if !ok {
		t.Fatal("missing cancel button")
	}
	x, y := button.X+button.W/2, button.Y+button.H/2
	view.Press(ui.Point{X: x, Y: y}, 0)
	emit(wire.TransferAbort, []byte{wire.StatusAborted})
	header[5] = 2
	emit(wire.RecvBegin, header)
	waitText(t, c, view, "00:02")
	view.Release(ui.Point{X: x, Y: y})
	savedir := t.TempDir()
	c.ChangeSaveDir(savedir)
	waitText(t, c, view, savedir)
	if current := c.Snapshot().Active; current == nil || current.Peer.MAC[5] != 2 {
		t.Fatal("releasing an old button cancelled the replacement")
	}
}
