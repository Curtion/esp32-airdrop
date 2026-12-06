package desktop_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

type residentShell struct {
	loginErr error
	fileShell
	notifications                              []string
	click                                      func()
	loginLaunch, login, visible, focused, quit bool
	tray                                       desktop.TrayState
}

func (s *residentShell) WasOpenedAtLogin() bool { return s.loginLaunch }
func (s *residentShell) OpenAtLogin() bool      { return s.login }
func (s *residentShell) SetOpenAtLogin(v bool) error {
	if s.loginErr != nil {
		return s.loginErr
	}
	s.login = v
	return nil
}
func (s *residentShell) ShowMain()                        { s.visible, s.focused = true, true }
func (s *residentShell) HideMain()                        { s.visible, s.focused = false, false }
func (s *residentShell) Foreground() bool                 { return s.focused }
func (s *residentShell) SyncTray(state desktop.TrayState) { s.tray = state }
func (s *residentShell) Quit()                            { s.quit = true }

func TestLoginLaunchKeepsSessionHiddenAndTrayQuitWaitsForConfirmedAbort(t *testing.T) {
	ports := simulator.New()
	port := serial.Port{Name: "COM7", Serial: "A"}
	b := ports.Add(port, "书房桥接器")
	c := session.New(ports, t.TempDir())
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()
	screen := desktop.New(c)
	shell := &residentShell{loginLaunch: true}
	resident := desktop.NewResident(screen, shell)
	resident.Start()
	tt := ui.NewTester(screen.View, 460, 680)
	waitText(t, c, tt, "已同步")
	resident.Sync()
	if shell.visible || shell.tray.Connection != "断开桥接器" {
		t.Fatal("登录启动时应静默连接", shell)
	}
	resident.Show()
	if !shell.focused {
		t.Fatal("已有实例应显示并获得焦点")
	}
	if !resident.CloseRequested() || shell.visible {
		t.Fatal("窗口关闭应隐藏至托盘")
	}
	resident.ToggleLogin()
	if !shell.login || !shell.tray.Login {
		t.Fatal("托盘未回读开机自启动")
	}
	resident.ToggleConnection()
	waitText(t, c, tt, "已断开")
	resident.Sync()
	if shell.tray.Connection != "连接桥接器" {
		t.Fatal(shell.tray)
	}
	resident.ToggleConnection()
	waitText(t, c, tt, "已同步")
	if err := b.Emit(wire.Frame{Type: wire.RecvBegin, ID: 0x80000001, Payload: make([]byte, 24)}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "正在接收")
	resident.RequestQuit()
	tt.Frame()
	if !shell.visible || shell.quit || !tt.HasText("中止并退出") {
		t.Fatal("退出必须先唤出确认框", tt.Texts())
	}
	if err := tt.Click("继续传输"); err != nil {
		t.Fatal(err)
	}
	if shell.quit {
		t.Fatal("取消退出应维持会话")
	}
	resident.RequestQuit()
	tt.Frame()
	if err := tt.Click("中止并退出"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "已断开")
	resident.Sync()
	if !shell.quit || resident.CloseRequested() {
		t.Fatal("确认后应允许关闭窗口并结束进程")
	}
	var ending []byte
	for _, f := range b.Received() {
		if f.Type == wire.TransferAbort || f.Type == wire.Goodbye {
			ending = append(ending, f.Type)
		}
	}
	if !bytes.Equal(ending, []byte{wire.Goodbye, wire.TransferAbort, wire.Goodbye}) {
		t.Fatalf("退出顺序 %x", ending)
	}
	h, err := ports.Open(port)
	if err != nil {
		t.Fatal("退出前未释放串口", err)
	}
	h.Close()
}

func (s *residentShell) Notify(title, body string, click func()) error {
	s.notifications = append(s.notifications, title+" "+body)
	if click != nil {
		s.click = click
	}
	return nil
}

func TestHiddenReceivesNotifyEveryOutcomeAndOpenThePublishedFile(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "书房桥接器")
	c := session.New(ports, t.TempDir())
	shell := &residentShell{loginLaunch: true}
	screen := desktop.New(c)
	resident := desktop.NewResident(screen, shell)
	resident.Start()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()
	tt := ui.NewTester(screen.View, 460, 680)
	waitText(t, c, tt, "已同步")
	dir := t.TempDir()
	c.ChangeSaveDir(dir)
	waitText(t, c, tt, dir)
	emit := func(kind byte, id uint32, p []byte) {
		t.Helper()
		if err := b.Emit(wire.Frame{Type: kind, ID: id, Payload: p}); err != nil {
			t.Fatal(err)
		}
	}
	waitOutcome := func(id uint32) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			out := c.Snapshot().LastOutcome
			if out != nil && out.ID == id {
				return
			}
			select {
			case <-c.Changes():
			case <-deadline:
				t.Fatal("未收到传输结果")
			}
		}
	}
	emit(wire.PeerList, 0, append([]byte{1, 1, 2, 3, 4, 5, 6, 200, 1, 8}, []byte("Mac mini")...))
	begin := make([]byte, 24)
	copy(begin, []byte{1, 2, 3, 4, 5, 6})
	const id = 0x80000001
	emit(wire.RecvBegin, id, begin)
	var cpio []byte
	for _, name := range []string{"照片.txt", "记录.txt", "TRAILER!!!"} {
		header := fmt.Sprintf("07070700000100000110064400000000000000000100000000000000000%06o00000000000", len(name)+1)
		cpio = append(cpio, header+name+"\x00"...)
	}
	data := append(binary.BigEndian.AppendUint32(nil, 0x80000000|uint32(len(cpio))), cpio...)
	emit(wire.RecvData, id, data)
	end := binary.LittleEndian.AppendUint64(nil, uint64(len(data)))
	emit(wire.RecvEnd, id, binary.LittleEndian.AppendUint32(end, crc32.ChecksumIEEE(data)))
	waitOutcome(id)
	abort := func(id uint32) {
		emit(wire.RecvBegin, id, begin)
		emit(wire.TransferAbort, id, []byte{wire.StatusTimeout})
		waitOutcome(id)
	}
	abort(id + 1)
	resident.Sync()
	if len(shell.notifications) != 2 || !strings.Contains(shell.notifications[0], "Mac mini") || !strings.Contains(shell.notifications[0], "照片.txt 等 2 个文件") || !strings.Contains(shell.notifications[1], "超时") {
		t.Fatalf("接收通知 %v", shell.notifications)
	}
	if shell.click == nil {
		t.Fatal("成功通知缺少文件操作")
	}
	shell.click()
	if shell.opened != filepath.Join(dir, "照片.txt") {
		t.Fatal(shell.opened)
	}
	if _, err := os.Stat(shell.opened); err != nil {
		t.Fatal(err)
	}
	resident.Show()
	abort(id + 2)
	resident.Sync()
	if len(shell.notifications) != 2 {
		t.Fatal("前台收到多余通知")
	}
	resident.CloseRequested()
	c.SetReceiveNotifications(false)
	deadline := time.Now().Add(time.Second)
	for c.Snapshot().ReceiveNotifications && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	abort(id + 3)
	resident.Sync()
	if len(shell.notifications) != 2 {
		t.Fatal("通知已关闭，仍收到通知")
	}
}

func TestQuitConfirmationDoesNotAbortAReplacementReceiveWithTheSameWireID(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "书房桥接器")
	c := session.New(ports, t.TempDir())
	shell := &residentShell{}
	screen := desktop.New(c)
	resident := desktop.NewResident(screen, shell)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()
	tt := ui.NewTester(screen.View, 460, 680)
	resident.Start()
	waitText(t, c, tt, "已同步")
	const id = 0x80000001
	emit := func(kind byte, p []byte) {
		t.Helper()
		if err := b.Emit(wire.Frame{Type: kind, ID: id, Payload: p}); err != nil {
			t.Fatal(err)
		}
	}
	begin := make([]byte, 24)
	begin[6] = 1
	emit(wire.RecvBegin, begin)
	waitText(t, c, tt, "预计 1 个文件")
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	resident.RequestQuit()
	tt.Frame()
	if tt.HasText("外观主题") {
		t.Fatal("退出确认不能被设置遮挡")
	}
	emit(wire.TransferAbort, []byte{wire.StatusTimeout})
	begin[6] = 2
	emit(wire.RecvBegin, begin)
	waitText(t, c, tt, "预计 2 个文件")
	if err := tt.Click("中止并退出"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Second)
	for {
		resident.Sync()
		tt.Frame()
		if shell.quit {
			t.Fatal("上一次传输的确认中止了新的传输")
		}
		if tt.HasText("中止并退出") {
			break
		}
		select {
		case <-c.Changes():
		case <-deadline:
			t.Fatal("必须为新传输再次确认退出")
		}
	}
	if err := tt.Click("继续传输"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "预计 2 个文件", "正在接收")
}

func TestTrayQuitAbortsSendingBeforeGoodbye(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "书房桥接器")
	c := session.New(ports, t.TempDir())
	path := filepath.Join(t.TempDir(), "发给苹果设备.txt")
	if err := os.WriteFile(path, []byte("桌面文件"), 0600); err != nil {
		t.Fatal(err)
	}
	shell := &residentShell{fileShell: fileShell{next: path}}
	screen := desktop.New(c)
	resident := desktop.NewResident(screen, shell)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()
	tt := ui.NewTester(screen.View, 460, 680)
	resident.Start()
	waitText(t, c, tt, "已同步")
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: append([]byte{1, 1, 2, 3, 4, 5, 6, 205, 1, 3}, "Mac"...)}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "Mac")
	if err := tt.Click("向 Mac 发文件"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	var id uint32
	for id == 0 {
		if time.Now().After(deadline) {
			t.Fatal("没有发送 SEND_START")
		}
		for _, f := range b.Received() {
			if f.Type == wire.SendStart {
				id = f.ID
				break
			}
		}
		time.Sleep(time.Millisecond)
	}
	resident.CloseRequested()
	resident.RequestQuit()
	waitText(t, c, tt, "中止并退出")
	if err := tt.Click("中止并退出"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "已断开")
	resident.Sync()
	if !shell.quit {
		t.Fatal("未退出")
	}
	var ending []byte
	for _, f := range b.Received() {
		switch f.Type {
		case wire.TransferAbort:
			if f.ID != id {
				t.Fatalf("取消了错误的传输 %d", f.ID)
			}
			fallthrough
		case wire.Goodbye:
			ending = append(ending, f.Type)
		}
	}
	if !bytes.Equal(ending, []byte{wire.TransferAbort, wire.Goodbye}) {
		t.Fatalf("发送退出顺序 %x", ending)
	}
}
