package desktop_test

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

// The settings matrix in TestWindowVisualMatrix exercises the same preferences
// in the main window. These renders exercise the panel's independent context.
func TestReceiveOverlayVisualMatrix(t *testing.T) {
	// MyGo's process-wide raster pool must stay outside each virtual clock.
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	for _, state := range []string{"authorization", "progress", "single", "multiple", "failed"} {
		for _, theme := range []string{"light", "dark"} {
			t.Run(state+"/"+theme, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) { captureReceiveOverlay(t, state, theme) })
			})
		}
	}
}

func captureReceiveOverlay(t *testing.T, state, theme string) {
	w := startOverlayWindows(t, false)
	names := []string{"设备测量报告.pdf"}
	if state == "multiple" || state == "authorization" {
		names = append(names, "十二月原始读数.csv")
	}
	batch := receiveBatch(0x80000001, names...)
	var actions []string
	var labels []string
	switch state {
	case "authorization":
		emitAsk(t, w.b, batch.id, batch.ask)
		waitSnapshot(t, w.c, func(s session.Snapshot) bool { return s.PendingReceive != nil })
		actions = []string{"拒绝", "接受"}
		labels = []string{"书房 Mac mini", "设备测量报告.pdf", "2 个文件", "2.0 KiB"}
	default:
		w.preferences("auto", true, false)
		w.accept(batch, false)
		w.begin(batch)
		switch state {
		case "progress":
			half := len(batch.data) / 2
			w.emit(wire.RecvData, batch.id, batch.data[:half])
			waitSnapshot(t, w.c, func(s session.Snapshot) bool {
				return s.Active != nil && s.Active.Bytes == uint64(half) && s.Active.Rate > 0
			})
			actions = []string{"取消"}
			labels = []string{"接收 ← 书房 Mac mini", names[0], "/s"}
		case "failed":
			w.emit(wire.TransferAbort, batch.id, []byte{wire.StatusTimeout})
			w.outcome(batch.id)
			labels = []string{names[0], "接收超时"}
		default:
			w.finish(batch)
			labels = []string{"接收完成", names[0]}
			actions = []string{"打开", "打开文件夹"}
			if state == "multiple" {
				actions = []string{"文件夹"}
			}
		}
	}
	// Change the app preference while the panel is already showing;
	// its explicit theme must override the OS setting in either direction.
	w.requirePanel(true, labels...)
	w.panel.SetDark(theme != "dark")
	w.c.SetTheme(theme)
	waitSnapshot(t, w.c, func(s session.Snapshot) bool { return s.Theme == theme })
	w.requirePanel(true, labels...)
	for _, action := range append(actions, "关闭") {
		button, ok := w.panel.AccessByRole(ui.RoleButton, action)
		box := button.Bounds
		if !ok || button.Disabled || box.W <= 0 || box.H <= 0 || box.X < 0 || box.Y < 0 || box.X+box.W > 332 || box.Y+box.H > desktop.ReceiveOverlayHeight {
			t.Fatalf("%s 按钮不可达 %+v", action, button)
		}
	}
	if state == "authorization" {
		accept, _ := w.panel.AccessByRole(ui.RoleButton, "接受")
		reject, _ := w.panel.AccessByRole(ui.RoleButton, "拒绝")
		if accept.Bounds.W != reject.Bounds.W || accept.Bounds.X < reject.Bounds.X+reject.Bounds.W {
			t.Fatalf("授权按钮几何 %v / %v", reject.Bounds, accept.Bounds)
		}
	}
	bitmap := ui.Render(w.shell.overlay.View, desktop.ReceiveOverlayWidth, desktop.ReceiveOverlayHeight, 1)
	if got := bitmap.Bounds().Size(); got != image.Pt(332, desktop.ReceiveOverlayHeight) {
		t.Fatalf("面板尺寸 %v", got)
	}
	want := color.RGBA{255, 255, 255, 255}
	if theme == "dark" {
		want = color.RGBA{0x1c, 0x1f, 0x22, 255}
	}
	for _, img := range []*image.RGBA{w.panel.Image(), bitmap} {
		// The unoccupied middle of the left margin is a surface sample.
		if got := img.RGBAAt(5, img.Bounds().Dy()/2); got != want {
			t.Fatalf("%s 面板背景 %v，希望 %v", theme, got, want)
		}
	}
	if dir := os.Getenv("AIRDROP_VISUAL_DIR"); dir != "" {
		saveVisualPNG(t, filepath.Join(dir, "overlay", theme, state+".png"), bitmap)
	}
}
