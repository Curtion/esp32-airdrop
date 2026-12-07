package desktop_test

import (
	"image/color"
	"math"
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

func TestLongHistoryPeerLeavesStatusAndTimeVisible(t *testing.T) {
	cfg := t.TempDir()
	peer := strings.Repeat("工作室", 12) + " MacBook Pro"
	seedHistory(t, cfg, session.TransferRecord{
		ID: "cancel", Direction: session.Receiving, Peer: wire.Peer{Name: peer},
		Name: "设备照片.jpg", FileCount: 1, Total: 4096, Status: "cancelled",
		Completed: time.Date(2026, 12, 6, 11, 12, 0, 0, time.Local),
	})
	c, window, stop := offlineHistory(t, cfg, &fileShell{})
	defer stop()
	window.Resize(360, 440)
	waitText(t, c, window, "设备照片.jpg")
	device, deviceOK := window.Find("来自 " + peer)
	status, statusOK := window.Find("已取消")
	date, dateOK := window.Find("12-06 11:12")
	size, sizeOK := window.Find("4.0 KiB")
	if !deviceOK || !statusOK || !dateOK || !sizeOK || device.X+device.W > status.X || status.X+status.W > date.X ||
		date.X+date.W > 360 || date.Y+date.H > 440 || size.X+size.W != date.X+date.W {
		t.Fatalf("history row clipped or misaligned: device %v, status %v, time %v, size %v", device, status, date, size)
	}
	window.MoveTo(ui.Point{X: device.X + device.W/2, Y: device.Y + device.H/2})
	window.Advance(2 * time.Second)
	window.syncFrame()
	// The retained tooltip exposes its label in a text child of the tooltip.
	nodes := window.Access().Nodes
	for _, node := range nodes {
		if node.Parent >= 0 && nodes[node.Parent].Role == ui.RoleTooltip && node.Label == "来自 "+peer {
			return
		}
	}
	t.Fatal("hovering over the abbreviated device name did not reveal the full name in the tooltip")
}

func TestDiagnosticSeverityTextContrast(t *testing.T) {
	ports := simulator.New()
	bridge := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "工作台桥接器")
	c, main := startDisplay(t, ports)
	waitText(t, c, main, "已同步")
	c.SetDiagnosticsOpen(true)
	emitLog(t, bridge, byte(wire.LevelWarn), 1, 2000, "正在等待同步")
	emitLog(t, bridge, byte(wire.LevelError), 5, 3000, "帧校验失败")
	deadline := time.After(2 * time.Second)
	for len(c.Logs()) < 2 {
		select {
		case <-c.LogChanges():
		case <-deadline:
			t.Fatal("test log entries did not arrive")
		}
	}
	window := newWindowTester(desktop.NewDiagnostics(c, nil, nil), 680, 460)
	for _, dark := range []bool{false, true} {
		window.SetDark(dark)
		checkTextContrast(t, window, "WARN")
		checkTextContrast(t, window, "ERROR")
	}
}

func checkTextContrast(t *testing.T, window *windowTester, label string) {
	t.Helper()
	box, ok := window.Find(label)
	if !ok {
		t.Fatalf("missing %s", label)
	}
	frame := window.Image()
	// At 1× the gap before the label is the background behind its glyphs.
	background := luminance(frame.RGBAAt(int(box.X)-1, int(box.Y+box.H/2)))
	var contrast float64
	for y := int(box.Y); y < int(box.Y+box.H); y++ {
		for x := int(box.X); x < int(box.X+box.W); x++ {
			ink := luminance(frame.RGBAAt(x, y))
			contrast = max(contrast, (max(ink, background)+0.05)/(min(ink, background)+0.05))
		}
	}
	if contrast < 4.5 {
		t.Fatalf("rendered %s contrast %.2f:1, want at least 4.5:1", label, contrast)
	}
}

func luminance(c color.RGBA) float64 {
	linear := func(v uint8) float64 {
		n := float64(v) / 255
		if n <= 0.04045 {
			return n / 12.92
		}
		return math.Pow((n+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}
