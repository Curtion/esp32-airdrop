package desktop_test

import (
	"context"
	"encoding/json"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/egoist/mygo/ui"
)

func TestSettingsPersistAppearanceDirectoryAndBackgroundNotifications(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(t.TempDir(), "共享目录")
	c := session.New(simulator.New(), dir)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()
	screen := desktop.New(c)
	shell := &residentShell{fileShell: fileShell{next: dest}}
	resident := desktop.NewResident(screen, shell)
	resident.Start()
	tt := ui.NewTester(screen.View, 460, 680)
	waitText(t, c, tt, "设置")
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("设置")
	waitText(t, c, tt, "开机自启动", "默认保存目录", "后台接收系统通知", "外观主题", "跟随系统", "浅色", "深色")
	click("开机自启动")
	if !shell.login || !shell.tray.Login {
		t.Fatal("设置与托盘的开机自启动不一致")
	}
	click("选择目录")
	waitText(t, c, tt, dest)
	click("深色")
	click("后台接收系统通知")
	deadline := time.Now().Add(2 * time.Second)
	for {
		data, _ := os.ReadFile(filepath.Join(dir, "config.json"))
		var saved map[string]any
		_ = json.Unmarshal(data, &saved)
		if saved["theme"] == "dark" && saved["receive_notifications"] == false && saved["save_dir"] == dest {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("偏好设置未写入：%s", data)
		}
		time.Sleep(5 * time.Millisecond)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	dark := color.RGBA{0x1a, 0x1f, 0x28, 255}
	diag := ui.NewTester(desktop.NewDiagnostics(c, nil, nil).View, 760, 540)
	if tt.Image().RGBAAt(2, 2) != dark || tt.Image().RGBAAt(2, 340) != (color.RGBA{0x12, 0x15, 0x1b, 255}) || diag.Image().RGBAAt(2, 2) != dark {
		t.Fatal("主窗口与诊断窗口没有即时应用已选主题")
	}
	if tt.HasText("外观主题") {
		t.Fatal("Escape 未关闭设置")
	}
}

func TestStartupLoadsDarkAppearanceAndLeavesSystemLoginPreferenceAlone(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"theme":"dark","receive_notifications":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	c := session.New(simulator.New(), dir)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()
	screen := desktop.New(c)
	shell := &residentShell{login: true}
	resident := desktop.NewResident(screen, shell)
	resident.Start()
	if !shell.focused || !shell.tray.Login {
		t.Fatal("手动启动应显示窗口并回读开机自启动")
	}
	tt := ui.NewTester(screen.View, 460, 680)
	deadline := time.After(2 * time.Second)
	dark := color.RGBA{0x1a, 0x1f, 0x28, 255}
	for tt.Image().RGBAAt(2, 2) != dark {
		select {
		case <-c.Changes():
			tt.Frame()
		case <-deadline:
			t.Fatal("重新启动后未还原深色设置")
		}
	}
	shell.login = false // The user disabled the startup item in Windows.
	if err := tt.Click("设置"); err != nil {
		t.Fatal(err)
	}
	if shell.tray.Login {
		t.Fatal("打开设置时托盘未同步系统启动项")
	}
	shell.loginErr = os.ErrPermission
	if err := tt.Click("开机自启动"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if shell.tray.Login || !tt.HasText("未能更改开机自启动，请检查系统启动应用设置："+os.ErrPermission.Error()) {
		t.Fatal("系统拒绝写入时应恢复勾选状态并说明原因", tt.Texts())
	}
}
