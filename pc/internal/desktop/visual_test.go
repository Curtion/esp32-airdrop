package desktop_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Set AIRDROP_VISUAL_DIR to retain the full-resolution PNGs from this matrix.
// The production views use the system fonts and an in-memory serial peripheral.
func TestWindowVisualMatrix(t *testing.T) {
	// Keep the process-wide raster worker pool outside each virtual clock.
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	for _, state := range []string{"absent", "busy", "empty", "peers", "drag", "send", "receive", "authorization", "update", "settings", "diagnostics"} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { captureWindowState(t, state) })
		})
	}
}

func captureWindowState(t *testing.T, state string) {
	t.Helper()
	ports := simulator.New()
	var bridge *simulator.Bridge
	if state != "absent" {
		bridge = ports.Add(serial.Port{Name: "COM9", Serial: "visual"}, "ESP32-C5 桥接器")
		bridge.SetBusy(state == "busy")
		var stats [40]byte
		binary.LittleEndian.PutUint32(stats[0:], 3_723_456)
		binary.LittleEndian.PutUint32(stats[4:], 78<<10)
		binary.LittleEndian.PutUint32(stats[8:], 27<<10)
		binary.LittleEndian.PutUint32(stats[12:], 6<<20)
		binary.LittleEndian.PutUint16(stats[16:], 532)
		stats[18], stats[19], stats[20] = 6, 1, 2
		binary.LittleEndian.PutUint32(stats[24:], 12483)
		binary.LittleEndian.PutUint32(stats[28:], 63)
		bridge.SetStats(stats)
	}
	dir := t.TempDir()
	if state == "peers" || state == "drag" || state == "update" || state == "settings" {
		base := time.Date(2026, 12, 6, 9, 42, 0, 0, time.Local)
		seedHistory(t, dir,
			session.TransferRecord{ID: "v1", Direction: session.Receiving, Peer: wire.Peer{Name: "书房 Mac mini"}, Name: "工作台 照片.jpg", FileCount: 2, Paths: []string{"工作台 照片.jpg", "设备说明.pdf"}, Total: 3565158, Status: "success", Completed: base},
			session.TransferRecord{ID: "v2", Direction: session.Sending, Peer: wire.Peer{Name: "书房 Mac mini"}, Name: "固件验收报告_v2.pdf", FileCount: 1, Paths: []string{"固件验收报告_v2.pdf"}, Total: 14829102, Status: "success", Completed: base.Add(-24 * time.Minute)},
			session.TransferRecord{ID: "v3", Direction: session.Sending, Peer: wire.Peer{MAC: [6]byte{0, 0, 0, 0, 0xab, 0xcd}}, Name: "awdl_capture.pcapng", FileCount: 1, Total: 48234496, Status: "failed", Detail: "对方已拒绝接收", Completed: base.Add(-2 * time.Hour)},
			session.TransferRecord{ID: "v4", Direction: session.Receiving, Peer: wire.Peer{Name: "林屿的 iPhone"}, Name: "演示录屏.mov", FileCount: 1, Total: 194510848, Status: "cancelled", Completed: base.Add(-4 * time.Hour)},
			session.TransferRecord{ID: "v5", Direction: session.Receiving, Peer: wire.Peer{Name: "书房 Mac mini"}, Name: "客户发票汇总.zip", FileCount: 4, Paths: []string{"客户发票汇总.zip"}, Total: 892416, Status: "success", Completed: base.Add(-26 * time.Hour)},
			session.TransferRecord{ID: "v6", Direction: session.Sending, Peer: wire.Peer{Name: "书房 Mac mini"}, Name: "hardware_pinout.png", FileCount: 1, Paths: []string{"hardware_pinout.png"}, Total: 645120, Status: "success", Completed: base.Add(-30 * time.Hour)},
		)
	}
	c := session.New(ports, dir)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()
	synctest.Wait()
	main := desktop.New(c)
	var updater *desktop.Updater
	if state == "update" {
		updater = desktop.NewUpdater(&fakeUpdateService{
			version: "0.1.0",
			checkFn: func(_ context.Context, _ int) (desktop.ReleaseUpdate, error) {
				return &fakeRelease{version: "0.2.0"}, nil
			},
		})
		main.SetUpdater(updater)
		main.OpenURL = func(string) error { return nil }
	}
	desktop.NewResident(main, &residentShell{}).Start()
	tt := newWindowTester(main, 460, 680)
	sizes := []image.Point{{X: 460, Y: 680}, {X: 360, Y: 440}}
	switch state {
	case "absent":
		waitText(t, c, tt, "未检测到桥接器")
	case "busy":
		waitText(t, c, tt, "端口 COM9 正被其他程序占用", "重试")
	case "empty":
		waitText(t, c, tt, "暂无附近苹果设备", "刷新列表")
	default:
		name := "书房 Mac mini"
		peers := append([]byte{2, 2, 3, 4, 5, 6, 7, 210, 3, byte(len(name))}, name...)
		peers = append(peers, 2, 3, 4, 5, 0xab, 0xcd, 182, 2, 0)
		if err := bridge.Emit(wire.Frame{Type: wire.PeerList, Payload: peers}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		waitText(t, c, tt, name, "未命名苹果设备 (AB:CD)")
		tt.Advance(300 * time.Millisecond)
		tt.syncFrame()
		switch state {
		case "send", "receive":
			visualTransfer(t, c, tt, bridge, state == "send")
		case "authorization":
			emitAsk(t, bridge, 0x80000001, wire.ReceiveAsk{MAC: [6]byte{2, 3, 4, 5, 6, 7}, Sender: "书房 Mac mini", Name: "十二月设备测量记录与对照数据.pdf", FileCount: 2, Total: 1680000})
			waitText(t, c, tt, "等待确认", "拒绝", "接受")
		case "update":
			updater.Check(false)
			synctest.Wait()
			tt.syncFrame()
			waitText(t, c, tt, "发现新版本 v0.2.0", "更新说明", "更新并重启")
		case "settings":
			if err := tt.Click("设置"); err != nil {
				t.Fatal(err)
			}
			waitText(t, c, tt, "默认保存目录", "外观主题", "软件更新", "检查更新", "完成")
		case "diagnostics":
			sizes = []image.Point{{X: 760, Y: 540}, {X: 680, Y: 460}}
			c.SetDiagnosticsOpen(true)
			c.SetLogLevel(wire.LevelDebug)
			synctest.Wait()
			emitLog(t, bridge, byte(wire.LevelInfo), 0, 3_721_108, "桥接器会话已建立")
			emitLog(t, bridge, byte(wire.LevelDebug), 2, 3_722_250, "收到 _airdrop._tcp 服务广播")
			emitLog(t, bridge, byte(wire.LevelDebug), 5, 3_723_456, "已发送统计快照")
			synctest.Wait()
			view := desktop.NewDiagnostics(c, func(string) error { return nil }, func() (string, error) { return "", nil })
			tt = newWindowTester(view, sizes[0].X, sizes[0].Y)
			waitText(t, c, tt, "日志级别 · DEBUG", "已发送统计快照", "53.2 °C")
		}
	}

	for _, theme := range []string{"light", "dark"} {
		c.SetTheme(theme)
		synctest.Wait()
		tt.syncFrame()
		if state == "busy" && !tt.HasText("端口 COM9 正被其他程序占用，释放后点击重试") {
			t.Fatalf("存储主题后，占用的端口和恢复步骤消失：%v", tt.Texts())
		}
		for i, size := range sizes {
			tt.Resize(float32(size.X), float32(size.Y))
			if state == "peers" {
				checkBridgeName(t, tt)
			}
			for _, scale := range []float32{1, 1.5} {
				tt.SetScale(scale)
				if state == "receive" && scale == 1 {
					checkTextContrast(t, tt, "书房 Mac mini")
				}
				bitmap := renderWindowState(t, tt, state, theme, size, scale)
				if output := os.Getenv("AIRDROP_VISUAL_DIR"); output != "" {
					group := []string{"default", "minimum"}[i]
					saveVisualPNG(t, filepath.Join(output, group, fmt.Sprintf("%s-%g", theme, scale), state+".png"), bitmap)
				}
			}
		}
	}
	for _, warnings := range [][]string{tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects(), tt.StoreWrites()} {
		for _, warning := range warnings {
			t.Errorf("MyGo reactive diagnostics in %s: %s", state, warning)
		}
	}
}

func checkBridgeName(t *testing.T, tt *windowTester) {
	t.Helper()
	const name = "ESP32-C5 桥接器"
	font := style.Of(style.Font("Segoe UI, Microsoft YaHei UI"), style.FontSize(14), style.FontWeight(600))
	required := ui.ShapeRichText([]ui.Span{{Text: name}}, font, 1000).Width
	r, ok := tt.Find(name)
	if !ok || r.W+1 < required {
		t.Fatalf("桥接器名称仅有 %.1f DIP，需要 %.1f", r.W, required)
	}
}

func renderWindowState(t *testing.T, tt *windowTester, state, theme string, size image.Point, scale float32) *image.RGBA {
	t.Helper()
	var bitmap *image.RGBA
	if state == "drag" {
		target, ok := tt.Find("向 书房 Mac mini 发文件")
		if !ok || !tt.DragFiles(ui.Point{X: target.X + target.W/2, Y: target.Y + target.H/2}) {
			t.Fatal("cannot hover the file over the peer")
		}
		if over, _ := tt.Find("向 书房 Mac mini 发文件"); over != target {
			t.Fatalf("拖入文件时投放区域从 %v 移动到 %v", target, over)
		}
		bitmap = tt.Image()
		accent := color.RGBA{0x0f, 0x76, 0x6e, 0xff}
		if theme == "dark" {
			accent = color.RGBA{0x38, 0xbd, 0xb2, 0xff}
		}
		if pixel := bitmap.RGBAAt(int(target.X*scale), int((target.Y+target.H/2)*scale)); pixel != accent {
			t.Fatalf("拖放边框颜色 %v，期望 %v", pixel, accent)
		}
		tt.DragFilesOut()
	} else {
		bitmap = tt.Image()
	}
	if want := image.Pt(int(float32(size.X)*scale), int(float32(size.Y)*scale)); bitmap.Bounds().Size() != want {
		t.Fatalf("%s at %g×: got %v, want %v", state, scale, bitmap.Bounds().Size(), want)
	}
	if state == "authorization" || state == "update" || state == "settings" {
		labels := []string{"拒绝", "接受"}
		if state == "update" {
			labels = []string{"发现新版本 v0.2.0", "更新说明", "更新并重启", "收起更新提示"}
		} else if state == "settings" {
			labels = []string{"开机自启动", "选择目录", "手动接受", "自动接受", "显示接收浮窗", "接收完成后自动打开文件夹", "跟随系统", "浅色", "深色", "软件更新", "检查更新", "完成"}
		}
		for _, label := range labels {
			b, ok := tt.Find(label)
			if !ok || b.W <= 0 || b.H <= 0 || b.X < 0 || b.Y < 0 || b.X+b.W > float32(size.X) || b.Y+b.H > float32(size.Y) {
				t.Fatalf("%s 在 %v 窗口中不可见：%v", label, size, b)
			}
		}
	}
	if state == "settings" {
		if size.X == 360 {
			panel, ok := tt.AccessByRole(ui.RoleDialog, "")
			if !ok {
				t.Fatal("偏好设置对话框未显示")
			}
			y := int((panel.Bounds.Y + panel.Bounds.H/2) * scale)
			left := int(panel.Bounds.X*scale) - 2
			if bitmap.RGBAAt(left, y) != bitmap.RGBAAt(1, y) {
				t.Fatal("最小窗口中的设置面板外出现阴影")
			}
		}
	} else {
		deck := color.RGBA{0xff, 0xff, 0xff, 0xff}
		if theme == "dark" {
			deck = color.RGBA{0x1c, 0x1f, 0x22, 0xff}
		}
		if actual := bitmap.RGBAAt(2, 2); actual != deck {
			t.Fatalf("%s %s header pixel = %v", state, theme, actual)
		}
	}
	return bitmap
}

func saveVisualPNG(t *testing.T, path string, bitmap image.Image) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(file, bitmap)
	if closeErr := file.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
}
