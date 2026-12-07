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

func TestSettingsPersistAllSixPreferences(t *testing.T) {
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
	tt := newWindowTester(screen, 460, 680)
	waitText(t, c, tt, "设置")
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("设置")
	waitText(t, c, tt, "开机自启动", "默认保存目录", "接收方式", "手动接受", "自动接受", "显示接收浮窗", "接收完成后自动打开文件夹", "外观主题", "跟随系统", "浅色", "深色")
	click("开机自启动")
	if !shell.login || !shell.tray.Login {
		t.Fatal("设置与托盘的开机自启动不一致")
	}
	click("选择目录")
	waitText(t, c, tt, dest)
	click("深色")
	click("自动接受")
	click("显示接收浮窗")
	click("接收完成后自动打开文件夹")
	// Opening config.json while Windows is replacing it can deny the rename.
	// The controller publishes these preferences after the atomic save succeeds.
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		state := c.Snapshot()
		if state.PreferenceError != "" {
			t.Fatal(state.PreferenceError)
		}
		if state.Theme == "dark" && state.ReceiveMode == "auto" && !state.ShowReceiveOverlay && state.AutoOpenFolder && state.SaveDir == dest {
			break
		}
		select {
		case <-c.Changes():
		case <-deadline.C:
			t.Fatalf("等待设置提交超时：%+v", state)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved["theme"] != "dark" || saved["receive_mode"] != "auto" || saved["show_receive_overlay"] != false || saved["auto_open_folder"] != true || saved["save_dir"] != dest {
		t.Fatalf("偏好设置未写入：%s", data)
	}
	tt.Key(0, ui.KeyEscape)
	tt.syncFrame()
	dark := color.RGBA{0x1c, 0x1f, 0x22, 255}
	diag := newWindowTester(desktop.NewDiagnostics(c, nil, nil), 760, 540)
	if tt.Image().RGBAAt(2, 2) != dark || tt.Image().RGBAAt(2, 340) != (color.RGBA{0x14, 0x16, 0x18, 255}) || diag.Image().RGBAAt(2, 2) != dark {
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
	tt := newWindowTester(screen, 460, 680)
	deadline := time.After(2 * time.Second)
	dark := color.RGBA{0x1c, 0x1f, 0x22, 255}
	for tt.Image().RGBAAt(2, 2) != dark {
		select {
		case <-c.Changes():
			tt.syncFrame()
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
	tt.syncFrame()
	if shell.tray.Login || !tt.HasText("未能更改开机自启动，请检查系统启动应用设置："+os.ErrPermission.Error()) {
		t.Fatal("系统拒绝写入时应恢复勾选状态并说明原因", tt.Texts())
	}
}

func TestFailedPreferenceSaveRestoresSelectedControls(t *testing.T) {
	for _, tc := range []struct {
		label       string
		wantChecked bool
	}{
		{"深色", false},
		{"自动接受", false},
		{"显示接收浮窗", true},
		{"接收完成后自动打开文件夹", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			dir := t.TempDir()
			// A directory at the file destination makes replacement fail on every platform.
			if err := os.Mkdir(filepath.Join(dir, "config.json"), 0700); err != nil {
				t.Fatal(err)
			}
			c := session.New(simulator.New(), dir)
			ctx, stop := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); c.Run(ctx) }()
			defer func() { stop(); <-done }()
			tt := newWindowTester(desktop.New(c), 460, 680)
			home, err := os.UserHomeDir()
			if err != nil {
				t.Fatal(err)
			}
			waitText(t, c, tt, filepath.Join(home, "Downloads", "AirDrop"))
			if err := tt.Click("设置"); err != nil {
				t.Fatal(err)
			}
			if err := tt.Click(tc.label); err != nil {
				t.Fatal(err)
			}
			waitText(t, c, tt, "无法保存偏好设置，请检查配置目录权限")
			if control, ok := tt.AccessNamed(tc.label); !ok || control.Checked != tc.wantChecked {
				t.Fatalf("%s 在保存失败后应恢复已提交值 %v，实际为 %+v", tc.label, tc.wantChecked, control)
			}
		})
	}
}
