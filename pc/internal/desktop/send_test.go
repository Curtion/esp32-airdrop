package desktop_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

func TestPickerAndDropUseTheSelectedPeer(t *testing.T) {
	for _, entry := range []string{"选择文件", "拖放"} {
		t.Run(entry, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "发送 测试.txt")
			if err := os.WriteFile(path, []byte("12345"), 0600); err != nil {
				t.Fatal(err)
			}
			ports := simulator.New()
			b := ports.Add(serial.Port{Name: "COM9", Serial: "test"}, "桥接器")
			c := session.New(ports, dir)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); c.Run(ctx) }()
			defer func() { cancel(); <-done }()
			s := desktop.New(c)
			s.Files = &fileShell{next: path}
			tt := newWindowTester(s, 460, 680)
			waitText(t, c, tt, "已同步")
			err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: append([]byte{1, 1, 2, 3, 4, 5, 6, 205, 1, 3}, "Mac"...)})
			if err != nil {
				t.Fatal(err)
			}
			waitText(t, c, tt, "Mac", "发文件")
			row, ok := tt.Find("向 Mac 发文件")
			if !ok {
				t.Fatal("无法定位设备行")
			}
			if entry == "选择文件" {
				if err := tt.Click("向 Mac 发文件"); err != nil {
					t.Fatal(err)
				}
			} else {
				x, y := row.X+row.W/2, row.Y+row.H/2
				if !tt.DragFiles(ui.Point{X: x, Y: y}) || !tt.DropFiles(ui.Point{X: x, Y: y}, path) {
					t.Fatal("设备行没有接收文件拖放")
				}
			}
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				for _, f := range b.Received() {
					if f.Type == wire.SendStart {
						if len(f.Payload) < 18 || f.Payload[0] != 1 || f.Payload[5] != 6 || string(f.Payload[18:]) != "发送 测试.txt" {
							t.Fatalf("SEND_START = %x", f.Payload)
						}
						return
					}
				}
				time.Sleep(time.Millisecond)
			}
			t.Fatalf("发送请求未到达桥接器，窗口内容 %v", tt.Texts())
		})
	}
}

func TestDroppedMultipleFilesAndDirectoryShowReason(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桥接器")
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "已同步")
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: append([]byte{1, 1, 2, 3, 4, 5, 6, 205, 1, 3}, "Mac"...)}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "Mac")
	dir := t.TempDir()
	for _, tc := range []struct {
		paths []string
		hint  string
	}{
		{[]string{filepath.Join(dir, "one"), filepath.Join(dir, "two")}, "一个"},
		{[]string{dir}, "文件夹"},
	} {
		row, ok := tt.Find("向 Mac 发文件")
		if !ok || !tt.DropFiles(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2}, tc.paths...) {
			t.Fatal("设备行没有接收拖放")
		}
		waitText(t, c, tt, tc.hint, "收起")
		if err := tt.Click("收起"); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for tt.HasText("收起") {
			if time.Now().After(deadline) {
				t.Fatal("反馈横幅未关闭")
			}
			time.Sleep(time.Millisecond)
			tt.syncFrame()
		}
	}
	for _, f := range b.Received() {
		if f.Type == wire.SendStart {
			t.Fatal("无效输入启动了发送")
		}
	}
}
