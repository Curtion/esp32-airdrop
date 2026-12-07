package desktop_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

func emitAsk(t *testing.T, b *simulator.Bridge, id uint32, ask wire.ReceiveAsk) {
	t.Helper()
	payload, err := ask.Payload()
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Emit(wire.Frame{Type: wire.RecvAsk, ID: id, Payload: payload}); err != nil {
		t.Fatal(err)
	}
}

func waitSnapshot(t *testing.T, c *session.Controller, matches func(session.Snapshot) bool) session.Snapshot {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		if state := c.Snapshot(); matches(state) {
			return state
		}
		select {
		case <-c.Changes():
		case <-timeout:
			t.Fatalf("等待会话状态超时：%+v", c.Snapshot())
		}
	}
}

// Existing streaming fixtures start with an authorized request, as the v2 bridge does.
func beginReceive(t *testing.T, b *simulator.Bridge, c *session.Controller, id uint32, begin []byte) {
	t.Helper()
	emitAsk(t, b, id, wire.ReceiveAsk{
		MAC: [6]byte(begin[:6]), FileCount: binary.LittleEndian.Uint16(begin[6:]),
		Total: binary.LittleEndian.Uint64(begin[16:]),
	})
	pending := waitSnapshot(t, c, func(s session.Snapshot) bool {
		return s.PendingReceive != nil && s.PendingReceive.ID == id
	}).PendingReceive
	c.AcceptReceive(pending.Generation, id)
	waitSnapshot(t, c, func(s session.Snapshot) bool { return s.ReservedReceive != nil })
	if err := b.Emit(wire.Frame{Type: wire.RecvBegin, ID: id, Payload: begin}); err != nil {
		t.Fatal(err)
	}
}

func TestMainWindowDecidesReceiveAndLocksNearbyDevices(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桌边桥接器")
	c, view := startDisplay(t, ports)
	view.Resize(360, 440)
	waitText(t, c, view, "已同步")
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: append([]byte{1, 1, 2, 3, 4, 5, 6, 205, 1, 3}, "Mac"...)}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, view, "向 Mac 发文件")
	const id = 0x80000001
	ask := wire.ReceiveAsk{MAC: [6]byte{1, 2, 3, 4, 5, 6}, Sender: "书房 Mac", Name: "会议记录.pdf", FileCount: 2, Total: 8192}
	emitAsk(t, b, id, ask)
	waitText(t, c, view, "等待确认", "接收授权 ← 书房 Mac", "会议记录.pdf 等 2 个文件", "8.0 KiB", "60s", "接受", "拒绝")
	view.Advance(3 * time.Second)
	if !view.HasText("57s") {
		t.Fatal("授权倒计时未更新", view.Texts())
	}
	for _, label := range []string{"向 Mac 发文件", "刷新列表", "更多刷新选项"} {
		if control, ok := view.AccessNamed(label); !ok || !control.Disabled {
			t.Fatalf("授权期间应锁定 %s", label)
		}
	}
	row, _ := view.Find("向 Mac 发文件")
	if view.DropFiles(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2}, "送出.txt") {
		t.Fatal("授权期间仍可拖放")
	}
	if err := view.Click("拒绝"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, view, "就绪")
	if button, _ := view.AccessNamed("刷新列表"); button.Disabled {
		t.Fatal("拒绝后刷新仍禁用")
	}

	emitAsk(t, b, id+1, ask)
	waitText(t, c, view, "等待确认")
	if err := view.Click("接受"); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, c, func(s session.Snapshot) bool { return s.ReservedReceive != nil })
	view.syncFrame()
	if view.HasText("拒绝") {
		t.Fatal("接受后仍显示授权条")
	}
	if button, _ := view.AccessNamed("刷新列表"); !button.Disabled {
		t.Fatal("预约尚未开始传输时刷新已解锁")
	}
	begin := make([]byte, 24)
	copy(begin, ask.MAC[:])
	if err := b.Emit(wire.Frame{Type: wire.RecvBegin, ID: id + 1, Payload: begin}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, view, "正在接收", "接收 ← 书房 Mac", "会议记录.pdf 等 2 个文件", "8.0 KiB")
}

func TestMainReceiveAuthorizationKeepsSizeVisibleBesideLongFilename(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桥接器")
	c, view := startDisplay(t, ports)
	view.Resize(960, 680)
	waitText(t, c, view, "已同步")
	const name = "测量报告 十二月现场记录与原始读数 十二月现场记录与原始读数 十二月现场记录与原始读数 1.bin"
	const size = "22.9 KiB"
	emitAsk(t, b, 0x80000001, wire.ReceiveAsk{Name: name, FileCount: 1, Total: 23456})
	waitText(t, c, view, name, size)
	full, ok := view.Find(size)
	if !ok {
		t.Fatal("缺少文件大小")
	}
	view.Resize(360, 440)
	label, foundSize := view.Find(size)
	filename, foundName := view.Find(name)
	if !foundSize || !foundName || label.W < full.W || label.H != full.H ||
		filename.X+filename.W > label.X || label.X+label.W > 360 {
		t.Fatalf("窄窗口应缩略文件名并完整保留单行大小：文件名 %v，大小 %v，宽窗口大小 %v", filename, label, full)
	}
}

func TestHeldAcceptCannotAuthorizeReplacementRequest(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桥接器")
	c, view := startDisplay(t, ports)
	waitText(t, c, view, "已同步")
	const id = 0x80000001
	emitAsk(t, b, id, wire.ReceiveAsk{Name: "旧请求.txt"})
	waitText(t, c, view, "旧请求.txt")
	button, ok := view.Find("接受")
	if !ok {
		t.Fatal("缺少接受按钮")
	}
	point := button.Center()
	view.Press(point, 0)
	if err := b.Emit(wire.Frame{Type: wire.TransferAbort, ID: id, Payload: []byte{wire.StatusAborted}}); err != nil {
		t.Fatal(err)
	}
	emitAsk(t, b, id, wire.ReceiveAsk{Name: "新请求.txt"})
	waitText(t, c, view, "新请求.txt")
	view.Release(point)
	// A subsequent command forms a barrier behind any decision from the release.
	dir := t.TempDir()
	c.ChangeSaveDir(dir)
	waitText(t, c, view, dir)
	if pending := c.Snapshot().PendingReceive; pending == nil || pending.Name != "新请求.txt" {
		t.Fatal("旧授权按钮接受了替换后的请求")
	}
}

func TestPendingReceiveCanDisconnectOrQuitDirectly(t *testing.T) {
	for _, action := range []string{"断开", "退出"} {
		t.Run(action, func(t *testing.T) {
			ports := simulator.New()
			b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桥接器")
			c := session.New(ports, t.TempDir())
			s := desktop.New(c)
			shell := &residentShell{loginLaunch: true}
			r := desktop.NewResident(s, shell)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); c.Run(ctx) }()
			defer func() { cancel(); <-done }()
			r.Start()
			view := newWindowTester(s, 360, 440)
			waitText(t, c, view, "已同步")
			const id = 0x80000001
			emitAsk(t, b, id, wire.ReceiveAsk{Name: "测试.txt"})
			waitText(t, c, view, "等待确认")
			if action == "断开" {
				if err := view.Click("断开"); err != nil {
					t.Fatal(err)
				}
			} else {
				r.RequestQuit()
			}
			waitText(t, c, view, "已断开")
			r.Sync()
			if shell.visible || shell.quit != (action == "退出") || view.HasText("中止当前传输？") {
				t.Fatalf("意外打开确认框或退出状态不符: %+v", shell)
			}
			var ending []byte
			for _, f := range b.Received() {
				switch f.Type {
				case wire.RecvAskReply:
					if f.ID != id || !bytes.Equal(f.Payload, wire.ReceiveDecisionPayload(false)) {
						t.Fatalf("拒绝帧 %+v", f)
					}
					ending = append(ending, f.Type)
				case wire.TransferAbort, wire.Goodbye:
					ending = append(ending, f.Type)
				}
			}
			if !bytes.Equal(ending, []byte{wire.RecvAskReply, wire.Goodbye}) {
				t.Fatalf("断开顺序 %x", ending)
			}
		})
	}
}

func TestMainCancelOnlyAbortsDisplayedReservation(t *testing.T) {
	w := startOverlayWindows(t, true)
	w.preferences("auto", false, false)
	first := receiveBatch(0x80000001, "先前的报告.pdf")
	w.accept(first, true)
	waitText(t, w.c, w.main, first.ask.Name, "取消")
	button, ok := w.main.Find("取消")
	if !ok {
		t.Fatal("主窗口缺少取消按钮")
	}
	point := button.Center()
	w.main.Press(point, 0)
	w.emit(wire.TransferAbort, first.id, []byte{wire.StatusTimeout})
	waitSnapshot(t, w.c, func(s session.Snapshot) bool { return !s.TransferBusy() })

	// A replacement can reuse the wire ID before the next UI update.
	next := receiveBatch(first.id, "新的报告.pdf")
	w.accept(next, true)
	waitText(t, w.c, w.main, next.ask.Name, "取消")
	w.main.Release(point)
	dir := t.TempDir()
	w.c.ChangeSaveDir(dir)
	waitText(t, w.c, w.main, dir, next.ask.Name)
	if err := w.main.Click("取消"); err != nil {
		t.Fatal(err)
	}
	waitText(t, w.c, w.main, "就绪")
	abort := waitVisualSendFrame(t, w.b, wire.TransferAbort)
	if abort.ID != next.id || !bytes.Equal(abort.Payload, []byte{wire.StatusAborted}) {
		t.Fatalf("取消预约时发送了错误的中止帧 %+v", abort)
	}
	if w.main.HasText(next.ask.Name) || w.main.HasExactText("取消") || len(w.shell.overlayVisits) != 0 {
		t.Fatal("取消后接收条或浮窗仍在显示")
	}
}
