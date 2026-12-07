package desktop_test

import (
	"context"
	"image/color"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/egoist/mygo/ui"
)

type windowTester struct {
	*ui.Tester
	postSync func()
}

// syncFrame delivers a controller update on the window's UI thread, as the
// production window does after receiving a change from the session.
func (w *windowTester) syncFrame() {
	w.postSync()
	w.Frame()
}

func newWindowTester(view interface {
	View()
	Sync()
}, width, height int) *windowTester {
	w := &windowTester{}
	w.Tester = ui.NewTester(func() {
		ctx := ui.Current()
		w.postSync = func() { ctx.Post(view.Sync) }
		view.View()
	}, float32(width), float32(height))
	return w
}

func startDisplay(t *testing.T, ports *simulator.Transport) (*session.Controller, *windowTester) {
	t.Helper()
	c := session.New(ports, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return c, newWindowTester(desktop.New(c), 460, 680)
}

func waitText(t *testing.T, c *session.Controller, tt *windowTester, texts ...string) {
	t.Helper()
	expiry := time.NewTimer(3 * time.Second)
	defer expiry.Stop()
	for {
		tt.syncFrame()
		found := true
		for _, text := range texts {
			found = found && tt.HasText(text)
		}
		if found {
			return
		}
		select {
		case <-c.Changes():
		case <-expiry.C:
			t.Fatalf("waiting for %q, displayed %q", texts, tt.Texts())
		}
	}
}

func TestMissingBridgeShowsUSBInstruction(t *testing.T) {
	c, tt := startDisplay(t, simulator.New())
	waitText(t, c, tt, "未检测到桥接器", "请用 USB 数据线将 ESP32-C5 桥接器连接到电脑。")
}

func TestConnectedBridgeShowsLiveRadioStatus(t *testing.T) {
	ports := simulator.New()
	ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桌边桥接器")
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "桌边桥接器", "COM7", "信道 6", "已同步", "断开")
}
func TestDisconnectReleasesPortAndConnectsAgain(t *testing.T) {
	ports := simulator.New()
	port := serial.Port{Name: "COM7", Serial: "A"}
	ports.Add(port, "桌边桥接器")
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "桌边桥接器", "已同步")
	if err := tt.Click("断开"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "已断开", "串口已释放")
	handle, err := ports.Open(port)
	if err != nil {
		t.Fatalf("open released port: %v", err)
	}
	if err = handle.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("连接"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "桌边桥接器", "已同步", "断开")
}
func TestChooseThenSwitchBridgeFromStatusStrip(t *testing.T) {
	ports := simulator.New()
	ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桌边桥接器")
	ports.Add(serial.Port{Name: "COM8", Serial: "B"}, "客厅桥接器")
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "选择桥接器", "桌边桥接器（COM7）", "客厅桥接器（COM8）")
	if err := tt.Click("桌边桥接器（COM7）"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "信道 6", "COM7")
	if err := tt.Click("切换桥接器"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("客厅桥接器（COM8）"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "信道 6", "COM8", "客厅桥接器")
}
func TestBusyPortCanRetryAfterAnotherAppReleasesIt(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM9", Serial: "C"}, "客厅桥接器")
	b.SetBusy(true)
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "端口 COM9 正被其他程序占用，释放后点击重试", "重试")
	b.SetBusy(false)
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "客厅桥接器", "已同步")
}
func TestIncompatibleFirmwareShowsRemedy(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM8", Serial: "B"}, "客厅桥接器")
	b.SetVersion(2)
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "协议版本不兼容", "请更新桥接器固件或上位机")
}

func TestWindowFollowsSystemAppearance(t *testing.T) {
	_, tt := startDisplay(t, simulator.New())
	for _, view := range []struct {
		dark          bool
		chassis, deck color.RGBA
	}{
		{false, color.RGBA{0xf4, 0xf5, 0xf6, 255}, color.RGBA{0xff, 0xff, 0xff, 255}},
		{true, color.RGBA{0x14, 0x16, 0x18, 255}, color.RGBA{0x1c, 0x1f, 0x22, 255}},
	} {
		tt.SetDark(view.dark)
		frame := tt.Image()
		body, header, footer := frame.RGBAAt(2, 340), frame.RGBAAt(2, 2), frame.RGBAAt(2, 670)
		if body != view.chassis || header != view.deck || footer != view.deck {
			t.Fatalf("dark=%t: window %v, hardware strip %v, directory bar %v", view.dark, body, header, footer)
		}
	}
}
