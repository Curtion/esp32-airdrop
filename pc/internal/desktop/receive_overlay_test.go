package desktop_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

// The two testers represent independent windows. Only the native shell and the
// serial port are simulated. Both windows consume the same resident updates.
type overlayWindows struct {
	t     *testing.T
	c     *session.Controller
	b     *simulator.Bridge
	shell *residentShell
	main  *windowTester
	panel *ui.Tester
}

func startOverlayWindows(t *testing.T, foreground bool) *overlayWindows {
	t.Helper()
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "overlay"}, "桌边桥接器")
	c := session.New(ports, t.TempDir())
	shell := &residentShell{loginLaunch: !foreground}
	screen := desktop.New(c)
	r := desktop.NewResident(screen, shell)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	r.Start()
	main := &windowTester{}
	main.Tester = ui.NewTester(func() {
		ctx := ui.Current()
		main.postSync = func() { ctx.Post(r.Sync) }
		screen.View()
	}, 360, 440)
	waitText(t, c, main, "已同步")
	dir := t.TempDir()
	c.ChangeSaveDir(dir)
	waitSnapshot(t, c, func(s session.Snapshot) bool { return s.SaveDir == dir })
	return &overlayWindows{t: t, c: c, b: b, shell: shell, main: main}
}

func (w *overlayWindows) sync() {
	w.main.syncFrame()
	if w.shell.overlayVisible && w.panel == nil {
		panel := w.shell.overlay
		w.panel = ui.NewTester(panel.View, desktop.ReceiveOverlayWidth, desktop.ReceiveOverlayHeight)
	}
	if w.panel != nil {
		w.panel.Frame()
	}
}

func (w *overlayWindows) preferences(mode string, show, reveal bool) {
	w.t.Helper()
	w.c.SetReceiveMode(mode)
	w.c.SetShowReceiveOverlay(show)
	w.c.SetAutoOpenFolder(reveal)
	waitSnapshot(w.t, w.c, func(s session.Snapshot) bool {
		return s.ReceiveMode == mode && s.ShowReceiveOverlay == show && s.AutoOpenFolder == reveal
	})
}

// Make a stored DVZip block so a successful result and its paths come from
// archive publication, including the filesystem's normal collision handling.
type overlayBatch struct {
	id   uint32
	ask  wire.ReceiveAsk
	data []byte
}

func receiveBatch(id uint32, names ...string) overlayBatch {
	const size = 1024
	ask := wire.ReceiveAsk{MAC: [6]byte{2, 3, 4, 5, 6, 7}, Sender: "书房 Mac mini", Name: names[0], FileCount: uint16(len(names)), Total: uint64(len(names) * size)}
	var cpio []byte
	for _, name := range append(slices.Clone(names), "TRAILER!!!") {
		n := size
		if name == "TRAILER!!!" {
			n = 0
		}
		header := fmt.Sprintf("07070700000100000110064400000000000000000100000000000000000%06o%011o%s\x00", len(name)+1, n, name)
		cpio = append(cpio, header...)
		cpio = append(cpio, make([]byte, n)...)
	}
	return overlayBatch{id, ask, append(binary.BigEndian.AppendUint32(nil, 0x80000000|uint32(len(cpio))), cpio...)}
}

func (w *overlayWindows) emit(kind byte, id uint32, payload []byte) {
	w.t.Helper()
	if err := w.b.Emit(wire.Frame{Type: kind, ID: id, Payload: payload}); err != nil {
		w.t.Fatal(err)
	}
}

func (w *overlayWindows) accept(batch overlayBatch, onMain bool) {
	w.t.Helper()
	emitAsk(w.t, w.b, batch.id, batch.ask)
	if w.c.Snapshot().ReceiveMode == "manual" {
		waitSnapshot(w.t, w.c, func(s session.Snapshot) bool { return s.PendingReceive != nil })
		w.requirePanel(true, "接受", "拒绝", batch.ask.Name)
		if !w.main.HasExactText("接受") {
			w.t.Fatal("主窗口缺少授权条")
		}
		window := w.panel
		if onMain {
			window = w.main.Tester
		}
		if err := window.Click("接受"); err != nil {
			w.t.Fatal(err)
		}
	}
	waitSnapshot(w.t, w.c, func(s session.Snapshot) bool { return s.ReservedReceive != nil })
}

func (w *overlayWindows) begin(batch overlayBatch) {
	w.t.Helper()
	p := binary.LittleEndian.AppendUint16(slices.Clone(batch.ask.MAC[:]), batch.ask.FileCount)
	p = binary.LittleEndian.AppendUint64(p, uint64(len(batch.data)))
	w.emit(wire.RecvBegin, batch.id, binary.LittleEndian.AppendUint64(p, batch.ask.Total))
	waitSnapshot(w.t, w.c, func(s session.Snapshot) bool { return s.Active != nil && s.Active.ID == batch.id })
}

func (w *overlayWindows) finish(batch overlayBatch) string {
	w.t.Helper()
	w.emit(wire.RecvData, batch.id, batch.data)
	end := binary.LittleEndian.AppendUint64(nil, uint64(len(batch.data)))
	w.emit(wire.RecvEnd, batch.id, binary.LittleEndian.AppendUint32(end, crc32.ChecksumIEEE(batch.data)))
	out := w.outcome(batch.id)
	if out.Status != session.TransferSucceeded || len(out.Paths) != int(batch.ask.FileCount) {
		w.t.Fatalf("归档发布失败：%+v", out)
	}
	return out.Paths[0]
}

func (w *overlayWindows) outcome(id uint32) *session.Outcome {
	w.t.Helper()
	return waitSnapshot(w.t, w.c, func(s session.Snapshot) bool {
		return s.LastOutcome != nil && s.LastOutcome.ID == id && !s.TransferBusy()
	}).LastOutcome
}

func TestReceiveOverlayPreferenceCombinations(t *testing.T) {
	// Each scenario spells out whether the native window should ever open,
	// and whether success leaves the panel visible or opens Explorer.
	for _, tc := range []struct {
		mode            string
		show, autoOpen  bool
		visits          []bool
		details, reveal bool
	}{
		{"manual", true, false, []bool{true}, true, false},
		{"manual", true, true, []bool{true, false}, false, true},
		{"manual", false, false, []bool{true, false}, false, false},
		{"manual", false, true, []bool{true, false}, false, true},
		{"auto", true, false, []bool{true}, true, false},
		{"auto", true, true, []bool{true, false}, false, true},
		{"auto", false, false, nil, false, false},
		{"auto", false, true, nil, false, true},
	} {
		for _, foreground := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/show=%t/autoOpen=%t/foreground=%t", tc.mode, tc.show, tc.autoOpen, foreground), func(t *testing.T) {
				w := startOverlayWindows(t, foreground)
				w.preferences(tc.mode, tc.show, tc.autoOpen)
				batch := receiveBatch(0x80000001, "会议记录.pdf")
				w.accept(batch, foreground)
				w.requirePanel(tc.show)
				waitText(t, w.c, w.main, "已接受，等待传输", "接收 ← 书房 Mac mini", batch.ask.Name)
				if w.main.HasExactText("接受") || w.panel != nil && w.shell.overlayVisible && w.panel.HasExactText("接受") {
					t.Fatal("批准后仍显示授权按钮")
				}
				w.begin(batch)
				waitText(t, w.c, w.main, "正在接收", "接收 ← 书房 Mac mini", batch.ask.Name)
				if tc.show {
					w.requirePanel(true, "接收 ← 书房 Mac mini", "会议记录.pdf", "取消")
				} else {
					w.requirePanel(false)
				}
				first := w.finish(batch)
				w.requirePanel(tc.details)
				waitText(t, w.c, w.main, "就绪")
				if w.main.HasExactText("取消") {
					t.Fatal("完成后主窗口仍显示传输操作")
				}
				if tc.details {
					w.requirePanel(true, "接收完成", "会议记录.pdf", "打开")
				}
				if w.shell.visible != foreground || w.shell.focused != foreground || !slices.Equal(w.shell.overlayVisits, tc.visits) {
					t.Fatalf("主窗口可见 %t，焦点 %t；浮窗显隐 %v，希望 %v", w.shell.visible, w.shell.focused, w.shell.overlayVisits, tc.visits)
				}
				var expected []string
				if tc.reveal {
					expected = []string{first}
				}
				if !slices.Equal(w.shell.reveals, expected) || w.shell.opened != "" {
					t.Fatalf("打开 %q，定位 %q，预期定位 %q", w.shell.opened, w.shell.reveals, expected)
				}
				records := w.c.History().Records
				if len(records) != 1 || !slices.Contains(records[0].Paths, first) {
					t.Fatalf("接收记录 %v", records)
				}
			})
		}
	}
}

func (w *overlayWindows) requirePanel(visible bool, labels ...string) {
	w.t.Helper()
	w.sync()
	if w.shell.overlayVisible != visible {
		w.t.Fatalf("浮窗可见性 = %t，预期 %t，历次显隐 %v", w.shell.overlayVisible, visible, w.shell.overlayVisits)
	}
	for _, label := range labels {
		if !w.panel.HasText(label) {
			w.t.Fatalf("浮窗缺少 %q，实际显示 %q", label, w.panel.Texts())
		}
	}
}

func TestClosingReceiveAuthorizationRejectsInBothWindows(t *testing.T) {
	w := startOverlayWindows(t, false)
	const id = 0x80000001
	emitAsk(t, w.b, id, wire.ReceiveAsk{Sender: "书房 Mac", Name: "会议记录.pdf", FileCount: 1, Total: 8192})
	waitSnapshot(t, w.c, func(s session.Snapshot) bool { return s.PendingReceive != nil })
	w.requirePanel(true, "书房 Mac", "会议记录.pdf", "8.0 KiB", "60s", "拒绝", "接受")
	if err := w.panel.Hover("接受"); err != nil {
		t.Fatal(err)
	}
	w.panel.Advance(3 * time.Second)
	w.requirePanel(true, "57s")
	if err := w.panel.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, w.c, func(s session.Snapshot) bool { return s.PendingReceive == nil })
	w.requirePanel(false)
	if w.main.HasText("接受") || w.shell.visible || w.shell.focused {
		t.Fatal("拒绝后主窗口授权条或焦点状态错误")
	}
	for _, frame := range w.b.Received() {
		if frame.Type == wire.RecvAskReply && frame.ID == id && len(frame.Payload) == 1 && frame.Payload[0] == 0 {
			return
		}
	}
	t.Fatal("没有向桥接器拒绝该接收请求")
}

func TestReceiveOverlayPublishedFileActions(t *testing.T) {
	for _, action := range []string{"打开", "打开文件夹", "文件夹", "关闭"} {
		t.Run(action, func(t *testing.T) {
			w := startOverlayWindows(t, false)
			w.preferences("auto", true, false)
			names := []string{"照片.jpg"}
			if action == "文件夹" {
				names = append(names, "拍摄笔记.txt")
			}
			// Make the name advertised in ASK differ from the published path.
			if err := os.WriteFile(filepath.Join(w.c.Snapshot().SaveDir, names[0]), []byte("保留原件"), 0600); err != nil {
				t.Fatal(err)
			}
			batch := receiveBatch(0x80000001, names...)
			w.accept(batch, false)
			w.begin(batch)
			first := w.finish(batch)
			w.requirePanel(true, "接收完成", filepath.Base(first))
			if filepath.Base(first) == names[0] {
				t.Fatal("重名文件未另名发布")
			}
			for _, name := range []string{"打开", "打开文件夹", "文件夹"} {
				_, present := w.panel.AccessByRole(ui.RoleButton, name)
				want := (name == "文件夹") == (len(names) > 1)
				if present != want {
					t.Fatalf("%s 按钮可用性 = %t；应为 %t", name, present, want)
				}
			}
			if err := w.panel.Click(action); err != nil {
				t.Fatal(err)
			}
			w.requirePanel(false)
			var open string
			var reveals []string
			switch action {
			case "打开":
				open = first
			case "打开文件夹", "文件夹":
				reveals = []string{first}
			}
			if w.shell.opened != open || !slices.Equal(w.shell.reveals, reveals) {
				t.Fatalf("%s 打开 %q、定位 %v，应为 %q、%v", action, w.shell.opened, w.shell.reveals, open, reveals)
			}
		})
	}
}

func TestReceiveOverlayDismissKeepsReceivingAndSuppressesItsResult(t *testing.T) {
	for _, tc := range []struct {
		name         string
		fail, reveal bool
	}{
		{"success", false, false}, {"success-with-auto-open", false, true}, {"failure", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := startOverlayWindows(t, false)
			w.preferences("auto", true, tc.reveal)
			batch := receiveBatch(0x80000001, "报告.pdf")
			w.accept(batch, false)
			w.begin(batch)
			w.requirePanel(true, "取消")
			if err := w.panel.Click("关闭"); err != nil {
				t.Fatal(err)
			}
			w.requirePanel(false)
			var reveals []string
			if tc.fail {
				w.emit(wire.TransferAbort, batch.id, []byte{wire.StatusTimeout})
				if out := w.outcome(batch.id); out.Status != session.TransferFailed {
					t.Fatalf("接收结果 %+v", out)
				}
			} else {
				path := w.finish(batch)
				if tc.reveal {
					reveals = []string{path}
				}
			}
			w.requirePanel(false)
			for _, f := range w.b.Received() {
				if f.Type == wire.TransferAbort && f.ID == batch.id {
					t.Fatal("关闭进度浮窗时中止了传输")
				}
			}
			if !slices.Equal(w.shell.reveals, reveals) || !slices.Equal(w.shell.overlayVisits, []bool{true, false}) {
				t.Fatalf("关闭后的显隐 %v，定位文件 %v", w.shell.overlayVisits, w.shell.reveals)
			}
		})
	}
}

func TestReceiveOverlayFailureAndCancel(t *testing.T) {
	for _, localCancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", localCancel), func(t *testing.T) {
			w := startOverlayWindows(t, false)
			w.preferences("auto", true, true)
			batch := receiveBatch(0x80000001, "测量报告.csv")
			w.accept(batch, false)
			w.begin(batch)
			w.requirePanel(true, "取消")
			status := session.TransferFailed
			label := "接收超时"
			if localCancel {
				status, label = session.TransferCancelled, "已取消"
				if err := w.panel.Click("取消"); err != nil {
					t.Fatal(err)
				}
			} else {
				w.emit(wire.TransferAbort, batch.id, []byte{wire.StatusTimeout})
			}
			if got := w.outcome(batch.id); got.Status != status || len(got.Paths) > 0 {
				t.Fatalf("异常结果 %+v", got)
			}
			if localCancel {
				frame := waitVisualSendFrame(t, w.b, wire.TransferAbort)
				if frame.ID != batch.id || !slices.Equal(frame.Payload, []byte{wire.StatusAborted}) {
					t.Fatalf("错误中止帧 %+v", frame)
				}
			}
			w.requirePanel(true, label)
			if w.panel.HasText("打开") || w.panel.HasExactText("文件夹") || len(w.shell.reveals) > 0 {
				t.Fatal("异常接收提供了打开文件操作")
			}
			w.panel.MoveTo(ui.Point{X: -1, Y: -1})
			w.panel.Advance(4 * time.Second)
			running := w.panel.Image()
			bar, ok := w.panel.AccessByRole(ui.RoleProgress, "剩余时间")
			if !ok || bar.Bounds.W <= 0 || bar.Bounds.H <= 0 {
				t.Fatalf("未找到倒计时细轨 %+v", bar)
			}
			x, y := int(bar.Bounds.X)+4, int(bar.Bounds.Y+bar.Bounds.H/2)
			if err := w.panel.Hover("关闭"); err != nil {
				t.Fatal(err)
			}
			w.panel.Advance(12 * time.Second)
			w.requirePanel(true, "已暂停")
			if running.RGBAAt(x, y) == w.panel.Image().RGBAAt(x, y) {
				t.Fatal("悬停时倒计时底轨的填充未变淡")
			}
			w.panel.MoveTo(ui.Point{X: -1, Y: -1})
			w.panel.Advance(5 * time.Second)
			w.requirePanel(true)
			w.panel.Advance(time.Second)
			w.requirePanel(false)
		})
	}
}

func TestReceiveOverlayResultKeepsHoverFromProgress(t *testing.T) {
	w := startOverlayWindows(t, false)
	w.preferences("auto", true, false)
	batch := receiveBatch(0x80000001, "会议记录.pdf")
	w.accept(batch, false)
	w.begin(batch)
	w.requirePanel(true, "会议记录.pdf")
	if err := w.panel.Hover("会议记录.pdf"); err != nil {
		t.Fatal(err)
	}
	w.finish(batch)
	w.requirePanel(true, "已暂停", "接收完成")
	w.panel.Advance(12 * time.Second)
	w.requirePanel(true, "已暂停")
	w.panel.MoveTo(ui.Point{X: -1, Y: -1})
	w.panel.Advance(9 * time.Second)
	w.requirePanel(true)
	w.panel.Advance(time.Second)
	w.requirePanel(false)
}

func TestReceiveOverlayNewRequestTakesOverOldResult(t *testing.T) {
	w := startOverlayWindows(t, false)
	w.preferences("auto", true, false)
	first := receiveBatch(0x80000001, "先前的报告.pdf")
	w.accept(first, false)
	w.begin(first)
	w.finish(first)
	w.requirePanel(true, "接收完成")
	w.panel.Advance(7 * time.Second)
	w.preferences("manual", true, false)
	// The bridge may reuse an ID after reconnect. Only this request's
	// identity and deadline may own the panel after it takes over.
	next := receiveBatch(first.id, "新的报告.pdf")
	emitAsk(t, w.b, next.id, next.ask)
	waitSnapshot(t, w.c, func(s session.Snapshot) bool { return s.PendingReceive != nil })
	w.requirePanel(true, "接受", next.ask.Name)
	w.panel.Advance(5 * time.Second)
	w.requirePanel(true, "接受", next.ask.Name)
	if w.panel.HasText(first.ask.Name) || len(w.shell.overlayVisits) != 1 {
		t.Fatal("新授权未在同一浮窗接管")
	}
	if err := w.main.Click("拒绝"); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, w.c, func(s session.Snapshot) bool { return s.PendingReceive == nil })
	w.requirePanel(false)
}

func TestSendingNeverOpensReceiveOverlayOrFolder(t *testing.T) {
	w := startOverlayWindows(t, true)
	w.preferences("auto", true, true)
	w.emit(wire.PeerList, 0, append([]byte{1, 1, 2, 3, 4, 5, 6, 205, 1, 3}, "Mac"...))
	waitText(t, w.c, w.main, "向 Mac 发文件")
	path := filepath.Join(t.TempDir(), "发送.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	w.shell.next = path
	if err := w.main.Click("向 Mac 发文件"); err != nil {
		t.Fatal(err)
	}
	id := waitVisualSendFrame(t, w.b, wire.SendStart).ID
	w.requirePanel(false)
	w.emit(wire.CmdAck, id, []byte{wire.StatusOK, 0})
	w.emit(wire.SendState, id, []byte{wire.SendTransferring, wire.StatusOK})
	credit := binary.LittleEndian.AppendUint64(nil, 5)
	w.emit(wire.SendCredit, id, binary.LittleEndian.AppendUint64(credit, 0))
	waitVisualSendFrame(t, w.b, wire.SendEnd)
	w.requirePanel(false)
	w.emit(wire.SendCredit, id, binary.LittleEndian.AppendUint64(credit, 5))
	w.emit(wire.SendState, id, []byte{wire.SendDone, wire.StatusOK})
	if out := w.outcome(id); out.Status != session.TransferSucceeded || out.Direction != session.Sending {
		t.Fatalf("发送结果 %+v", out)
	}
	w.requirePanel(false)
	if len(w.shell.overlayVisits) != 0 || len(w.shell.reveals) != 0 || w.shell.opened != "" {
		t.Fatal("发送触发了接收浮窗或文件操作")
	}
}

func TestNewReceiveSupersedesEvenWhenAskAndRejectionCoalesce(t *testing.T) {
	w := startOverlayWindows(t, false)
	w.preferences("auto", true, false)
	first := receiveBatch(0x80000001, "先前的报告.pdf")
	w.accept(first, false)
	w.begin(first)
	w.requirePanel(true, "取消")
	w.finish(first)
	// Simulate a busy UI thread: completion, a newer ASK and its rejection
	// all arrive before the resident has had a chance to drain updates.
	w.preferences("manual", true, false)
	second := receiveBatch(first.id+1, "被拒绝的报告.pdf")
	emitAsk(t, w.b, second.id, second.ask)
	pending := waitSnapshot(t, w.c, func(s session.Snapshot) bool { return s.PendingReceive != nil }).PendingReceive
	w.c.RejectReceive(pending.Generation, pending.ID)
	waitSnapshot(t, w.c, func(s session.Snapshot) bool { return s.PendingReceive == nil })
	w.requirePanel(false)
	if len(w.c.History().Records) != 1 {
		t.Fatal("未开始传输的请求不应进入历史")
	}
}

func TestSuccessiveAutoReceivesHaveIndependentDeadlines(t *testing.T) {
	w := startOverlayWindows(t, false)
	w.preferences("auto", true, false)
	for i, name := range []string{"先前的报告.pdf", "新的报告.pdf"} {
		batch := receiveBatch(0x80000001, name)
		w.accept(batch, false)
		w.begin(batch)
		w.requirePanel(true, "取消", name)
		w.finish(batch)
		w.requirePanel(true, "接收完成", name)
		if i == 0 {
			w.panel.Advance(7 * time.Second)
		}
	}
	w.panel.Advance(4 * time.Second)
	w.requirePanel(true, "接收完成", "新的报告.pdf")
	w.panel.Advance(5 * time.Second)
	w.requirePanel(true)
	w.panel.Advance(time.Second)
	w.requirePanel(false)
	if !slices.Equal(w.shell.overlayVisits, []bool{true, false}) || len(w.c.History().Records) != 2 {
		t.Fatalf("相继接收的浮窗显隐 %v、历史 %v", w.shell.overlayVisits, w.c.History().Records)
	}
}

func TestReceiveOverlayCanCancelBeforeTheUploadBegins(t *testing.T) {
	w := startOverlayWindows(t, true)
	w.preferences("manual", true, true)
	first := receiveBatch(0x80000001, "已批准的报告.pdf")
	w.accept(first, false)
	w.requirePanel(true, "取消", first.ask.Name)
	if err := w.panel.Click("取消"); err != nil {
		t.Fatal(err)
	}
	waitSnapshot(t, w.c, func(s session.Snapshot) bool { return !s.TransferBusy() })
	w.requirePanel(false)
	abort := waitVisualSendFrame(t, w.b, wire.TransferAbort)
	if abort.ID != first.id || !slices.Equal(abort.Payload, []byte{wire.StatusAborted}) {
		t.Fatalf("取消预约时发送了错误的中止帧 %+v", abort)
	}
	if w.main.HasExactText("取消") || len(w.c.History().Records) != 0 || len(w.shell.reveals) != 0 {
		t.Fatal("已取消的预约仍占用界面、产生接收记录或打开了目录")
	}

	next := receiveBatch(first.id, "替换后的报告.pdf")
	w.accept(next, true)
	w.begin(next)
	firstPath := w.finish(next)
	w.requirePanel(false)
	if !slices.Equal(w.shell.reveals, []string{firstPath}) || len(w.c.History().Records) != 1 {
		t.Fatal("重新使用相同编号的接收未按正常流程完成")
	}
}
