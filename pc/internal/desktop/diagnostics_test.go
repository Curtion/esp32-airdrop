package desktop_test

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

func TestDiagnosticHardwareIdentityAndReconnect(t *testing.T) {
	ports := simulator.New()
	ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "工作台桥接器")
	controller, main := startDisplay(t, ports)
	waitText(t, controller, main, "已同步")
	controller.SetDiagnosticsOpen(true)
	window := ui.NewTester(desktop.NewDiagnostics(controller, nil, nil).View, 760, 540)
	waitText(t, controller, window, "工作台桥接器", "COM7", "固件版本", "00:00:00:00:00:00", "刷新快照")
	if err := main.Click("断开"); err != nil {
		t.Fatal(err)
	}
	waitText(t, controller, window, "桥接器已断开")
	if window.HasText("COM7") {
		t.Fatal("released port still displayed as connected")
	}
	waitText(t, controller, main, "串口已释放")
	if err := main.Click("连接"); err != nil {
		t.Fatal(err)
	}
	waitText(t, controller, window, "工作台桥接器", "COM7")
}

func TestDiagnosticSnapshotShowsLiveHealth(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "工作台桥接器")
	var p [40]byte
	binary.LittleEndian.PutUint32(p[0:], 3_723_456)
	binary.LittleEndian.PutUint32(p[4:], 96<<10)
	binary.LittleEndian.PutUint32(p[8:], 32<<10)
	binary.LittleEndian.PutUint32(p[12:], 6<<20)
	binary.LittleEndian.PutUint16(p[16:], 532)
	p[18], p[19], p[20], p[21] = 44, 1, 12, 1
	binary.LittleEndian.PutUint32(p[24:], 1234)
	binary.LittleEndian.PutUint32(p[28:], 56)
	binary.LittleEndian.PutUint32(p[32:], 17)
	binary.LittleEndian.PutUint32(p[36:], 8)
	b.SetStats(p)
	c, _ := startDisplay(t, ports)
	c.SetDiagnosticsOpen(true)
	w := ui.NewTester(desktop.NewDiagnostics(c, nil, nil).View, 760, 540)
	waitText(t, c, w, "01:02:03", "96.0 KiB", "32.0 KiB", "6.0 MiB", "53.2 °C", "44 · 已同步", "12", "接收中", "1234 / 56", "17", "8")
	for _, sample := range []struct {
		temp    int16
		display string
		dropped byte
		count   string
	}{
		{-24, "-2.4 °C", 19, "19"}, {-32768, "不可用", 23, "23"},
	} {
		binary.LittleEndian.PutUint16(p[16:], uint16(sample.temp))
		p[32] = sample.dropped
		b.SetStats(p)
		if err := w.Click("刷新快照"); err != nil {
			t.Fatal(err)
		}
		waitText(t, c, w, sample.display, sample.count)
	}
}

func TestDiagnosticLogLevelMenuChangesSession(t *testing.T) {
	ports := simulator.New()
	ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "工作台桥接器")
	c, _ := startDisplay(t, ports)
	c.SetDiagnosticsOpen(true)
	w := ui.NewTester(desktop.NewDiagnostics(c, nil, nil).View, 760, 540)
	waitText(t, c, w, "日志级别 · WARN")
	if err := w.Click("日志级别"); err != nil {
		t.Fatal(err)
	}
	if err := w.ChooseMenuItem("DEBUG"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, w, "日志级别 · DEBUG")
}

func emitLog(t *testing.T, b *simulator.Bridge, level, module byte, uptime uint32, body string) {
	t.Helper()
	p := []byte{level, module}
	p = binary.LittleEndian.AppendUint32(p, uptime)
	p = binary.LittleEndian.AppendUint16(p, uint16(len(body)))
	if err := b.Emit(wire.Frame{Type: wire.Log, Payload: append(p, body...)}); err != nil {
		t.Fatal(err)
	}
}

func TestDiagnosticFilterCopiesAndExportsOnlySelectedModule(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "工作台桥接器")
	c, main := startDisplay(t, ports)
	waitText(t, c, main, "已同步")
	c.SetDiagnosticsOpen(true)
	var copied string
	path := filepath.Join(t.TempDir(), "桥接器日志.txt")
	w := ui.NewTester(desktop.NewDiagnostics(c, func(v string) error { copied = v; return nil }, func() (string, error) { return path, nil }).View, 760, 540)
	for i, body := range []string{"系统启动", "开始同步", "浏览服务", "等待接收", "广播唤醒", "串口写入"} {
		emitLog(t, b, 2, byte(i), 1234+uint32(i), body)
	}
	timeout := time.After(2 * time.Second)
	for {
		w.Frame()
		if w.HasText("串口写入") {
			break
		}
		select {
		case <-c.LogChanges():
		case <-timeout:
			t.Fatalf("USB log not visible: %q", w.Texts())
		}
	}
	if err := w.Click("筛选 USB"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !w.HasText("串口写入") || w.HasText("开始同步") {
		t.Fatalf("filtered rows: %q", w.Texts())
	}
	if err := w.Click("复制"); err != nil {
		t.Fatal(err)
	}
	expected := "00:00:01.239 WARN USB 串口写入\n"
	if copied != expected {
		t.Fatalf("clipboard = %q", copied)
	}
	if err := w.Click("导出"); err != nil {
		t.Fatal(err)
	}
	exported, err := os.ReadFile(path)
	if err != nil || string(exported) != expected {
		t.Fatalf("export = %q, %v", exported, err)
	}
	if err := w.Click("筛选 全部"); err != nil {
		t.Fatal(err)
	}
	w.Frame()
	if !w.HasText("系统启动") {
		t.Fatalf("reset filter: %q", w.Texts())
	}
}

func TestDiagnosticLogCanPauseAndResumeFollowing(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "工作台桥接器")
	c, main := startDisplay(t, ports)
	waitText(t, c, main, "已同步")
	c.SetDiagnosticsOpen(true)
	w := ui.NewTester(desktop.NewDiagnostics(c, nil, nil).View, 760, 540)
	for i := 0; i < 50; i++ {
		emitLog(t, b, 2, 5, uint32(i), fmt.Sprintf("USB 消息 %03d", i))
	}
	waitLog := func(body string) {
		t.Helper()
		end := time.After(2 * time.Second)
		for {
			w.Frame()
			if w.HasText(body) {
				return
			}
			select {
			case <-c.LogChanges():
			case <-end:
				t.Fatalf("waiting for %s: %q", body, w.Texts())
			}
		}
	}
	waitLog("USB 消息 049")
	if err := w.Click("暂停滚底"); err != nil {
		t.Fatal(err)
	}
	for i := 50; i < 100; i++ {
		emitLog(t, b, 2, 5, uint32(i), fmt.Sprintf("USB 消息 %03d", i))
	}
	var stats [40]byte
	binary.LittleEndian.PutUint16(stats[16:], 347)
	b.SetStats(stats)
	if err := w.Click("刷新快照"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, w, "34.7 °C")
	if !w.HasText("USB 消息 049") || w.HasText("USB 消息 099") {
		t.Fatalf("paused viewport moved: %q", w.Texts())
	}
	if err := w.Click("恢复滚底"); err != nil {
		t.Fatal(err)
	}
	waitLog("USB 消息 099")
}
