package desktop_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

type fakeRelease struct {
	version string
	install func(ctx context.Context, progress func(downloaded, total int64)) error
}

func (f *fakeRelease) Version() string { return f.version }
func (f *fakeRelease) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	if f.install != nil {
		return f.install(ctx, progress)
	}
	if progress != nil {
		progress(100, 100)
	}
	return nil
}

type fakeUpdateService struct {
	mu           sync.Mutex
	version      string
	availability error
	checks       int
	checkFn      func(ctx context.Context, call int) (desktop.ReleaseUpdate, error)
}

func (s *fakeUpdateService) CurrentVersion() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.version
}

func (s *fakeUpdateService) CheckAvailability() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.availability
}

func (s *fakeUpdateService) Check(ctx context.Context) (desktop.ReleaseUpdate, error) {
	s.mu.Lock()
	s.checks++
	call := s.checks
	fn := s.checkFn
	s.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(ctx, call)
}

func (s *fakeUpdateService) CheckCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checks
}

func waitUpdateText(t *testing.T, c *session.Controller, u *desktop.Updater, r *desktop.Resident, tt *windowTester, texts ...string) {
	t.Helper()
	expiry := time.NewTimer(3 * time.Second)
	defer expiry.Stop()
	for {
		if r != nil {
			r.Sync()
		}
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
		case <-u.Changes():
		case <-expiry.C:
			t.Fatalf("waiting for %q, displayed %q", texts, tt.Texts())
		}
	}
}

func TestValidatePortableExecutable(t *testing.T) {
	for _, valid := range []string{`C:\Tools\esp32-airdrop.exe`, `D:\Apps\ESP32-AIRDROP.EXE`, "esp32-airdrop.exe"} {
		if err := desktop.ValidatePortableExecutable(valid); err != nil {
			t.Fatalf("expected %q to be valid, got %v", valid, err)
		}
	}
	for _, invalid := range []string{
		`C:\Users\Downloads\esp32-airdrop (1).exe`,
		`C:\Users\Downloads\esp32-airdrop-windows-amd64-v0.0.4.exe`,
		`D:\隔空投送.exe`,
	} {
		err := desktop.ValidatePortableExecutable(invalid)
		if err == nil || !strings.Contains(err.Error(), desktop.PortableExecutableName) {
			t.Fatalf("expected rename warning for %q, got %v", invalid, err)
		}
	}
}

func TestBackgroundScheduledCheckFindsUpdateSilentlyAndHandlesDismissal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := &fakeUpdateService{
			version: "0.1.0",
			checkFn: func(_ context.Context, call int) (desktop.ReleaseUpdate, error) {
				switch call {
				case 1:
					return &fakeRelease{version: "0.2.0"}, nil
				case 2:
					return nil, errors.New("offline")
				case 3:
					return &fakeRelease{version: "0.2.0"}, nil
				default:
					return &fakeRelease{version: "0.2.1"}, nil
				}
			},
		}
		c := session.New(simulator.New(), t.TempDir())
		ctx, stop := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Go(func() { c.Run(ctx) })
		u := desktop.NewUpdater(svc)
		wg.Go(func() { u.Run(ctx) })
		defer func() { stop(); wg.Wait() }()

		screen := desktop.New(c)
		screen.SetUpdater(u)
		var opened []string
		screen.OpenURL = func(raw string) error {
			opened = append(opened, raw)
			return nil
		}
		shell := &residentShell{loginLaunch: true}
		resident := desktop.NewResident(screen, shell)
		resident.Start()
		tt := newWindowTester(screen, 460, 680)
		synctest.Wait()

		if svc.CheckCount() != 0 {
			t.Fatalf("启动后未等待初始延迟即触发检查：%d", svc.CheckCount())
		}
		time.Sleep(desktop.UpdateInitialDelay)
		synctest.Wait()
		resident.Sync()
		tt.syncFrame()

		if shell.visible || shell.focused {
			t.Fatal("后台发现新版本不得主动弹出隐藏在托盘的主窗口")
		}
		if !tt.HasText("发现新版本 v0.2.0") || !tt.HasText("更新并重启") {
			t.Fatalf("主窗口未显示顶部新版本横幅：%v", tt.Texts())
		}
		if err := tt.Click("更新说明"); err != nil {
			t.Fatal(err)
		}
		if len(opened) != 1 || opened[0] != "https://github.com/Curtion/esp32-airdrop/releases/tag/v0.2.0" {
			t.Fatalf("更新说明外链错误：%v", opened)
		}

		// Dismiss for the remainder of this run.
		if err := tt.Click("收起更新提示"); err != nil {
			t.Fatal(err)
		}
		tt.syncFrame()
		if tt.HasText("发现新版本 v0.2.0") {
			t.Fatal("收起后顶部更新横幅应隐藏")
		}

		// Background failure 24h later must stay silent and keep the pending update.
		time.Sleep(desktop.UpdateCheckInterval)
		synctest.Wait()
		resident.Sync()
		tt.syncFrame()
		if svc.CheckCount() != 2 {
			t.Fatalf("24 小时定时检查未触发：%d", svc.CheckCount())
		}
		if tt.HasText("检查更新失败") || tt.HasText("发现新版本 v0.2.0") {
			t.Fatalf("后台检查失败不应弹出报错横幅或重新展开已收起横幅：%v", tt.Texts())
		}
		if snap := u.Snapshot(); snap.Phase != desktop.UpdateAvailable || snap.AvailableVersion != "0.2.0" {
			t.Fatalf("后台瞬断不应丢失已知新版本：%+v", snap)
		}

		// Same version 24h later remains dismissed.
		time.Sleep(desktop.UpdateCheckInterval)
		synctest.Wait()
		resident.Sync()
		tt.syncFrame()
		if svc.CheckCount() != 3 || tt.HasText("发现新版本 v0.2.0") {
			t.Fatalf("同版本再次检查不应打扰已收起横幅：count=%d texts=%v", svc.CheckCount(), tt.Texts())
		}

		// Resume after >= 24h discovers newer v0.2.1 and re-opens the banner.
		time.Sleep(desktop.UpdateCheckInterval)
		u.NotifyResume()
		synctest.Wait()
		resident.Sync()
		tt.syncFrame()
		if !tt.HasText("发现新版本 v0.2.1") {
			t.Fatalf("发现更高版本后横幅应重新出现：%v", tt.Texts())
		}
	})
}

func TestManualCheckInSettingsAndRenamedExecutableWarning(t *testing.T) {
	t.Run("manual check states", func(t *testing.T) {
		svc := &fakeUpdateService{
			version: "0.1.0",
			checkFn: func(_ context.Context, call int) (desktop.ReleaseUpdate, error) {
				switch call {
				case 1:
					return nil, errors.New("network timeout")
				case 2:
					return nil, nil
				default:
					return &fakeRelease{version: "0.2.0"}, nil
				}
			},
		}
		c := session.New(simulator.New(), t.TempDir())
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); c.Run(ctx) }()
		defer func() { stop(); <-done }()

		u := desktop.NewUpdater(svc)
		screen := desktop.New(c)
		screen.SetUpdater(u)
		screen.OpenURL = func(string) error { return nil }
		tt := newWindowTester(screen, 460, 680)
		waitText(t, c, tt, "设置")

		if err := tt.Click("设置"); err != nil {
			t.Fatal(err)
		}
		waitUpdateText(t, c, u, nil, tt, "软件更新", "v0.1.0", "检查更新")

		if err := tt.Click("检查更新"); err != nil {
			t.Fatal(err)
		}
		waitUpdateText(t, c, u, nil, tt, "检查更新失败：network timeout")

		if err := tt.Click("检查更新"); err != nil {
			t.Fatal(err)
		}
		waitUpdateText(t, c, u, nil, tt, "已是最新版本")

		if err := tt.Click("检查更新"); err != nil {
			t.Fatal(err)
		}
		waitUpdateText(t, c, u, nil, tt, "发现新版本 v0.2.0", "更新说明", "更新并重启")
	})

	t.Run("renamed executable warns and skips background check", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			svc := &fakeUpdateService{
				version:      "0.1.0",
				availability: desktop.ValidatePortableExecutable(`C:\Downloads\esp32-airdrop (1).exe`),
			}
			c := session.New(simulator.New(), t.TempDir())
			ctx, stop := context.WithCancel(context.Background())
			var wg sync.WaitGroup
			wg.Go(func() { c.Run(ctx) })
			u := desktop.NewUpdater(svc)
			wg.Go(func() { u.Run(ctx) })
			defer func() { stop(); wg.Wait() }()

			screen := desktop.New(c)
			screen.SetUpdater(u)
			tt := newWindowTester(screen, 460, 680)
			time.Sleep(desktop.UpdateInitialDelay + time.Second)
			synctest.Wait()
			if svc.CheckCount() != 0 {
				t.Fatalf("文件名不匹配时不应触发后台检查：%d", svc.CheckCount())
			}
			if err := tt.Click("设置"); err != nil {
				t.Fatal(err)
			}
			tt.syncFrame()
			if !tt.HasText("当前文件名为 esp32-airdrop (1).exe，请改回 esp32-airdrop.exe 后再更新") {
				t.Fatalf("设置弹窗未提示便携版文件名不符：%v", tt.Texts())
			}
			if btn, ok := tt.AccessNamed("检查更新"); !ok || !btn.Disabled {
				t.Fatalf("不可更新时检查更新按钮应禁用：%+v", btn)
			}
		})
	})
}

func TestUpdateButtonDisabledWhileBusyAndGracefullyRelaunchesWhenIdle(t *testing.T) {
	ports := simulator.New()
	port := serial.Port{Name: "COM7", Serial: "A"}
	bridge := ports.Add(port, "书房桥接器")
	c := session.New(ports, t.TempDir())
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()

	var installs int
	svc := &fakeUpdateService{
		version: "0.1.0",
		checkFn: func(_ context.Context, _ int) (desktop.ReleaseUpdate, error) {
			return &fakeRelease{
				version: "0.2.0",
				install: func(_ context.Context, progress func(downloaded, total int64)) error {
					installs++
					progress(40, 100)
					progress(100, 100)
					return nil
				},
			}, nil
		},
	}
	u := desktop.NewUpdater(svc)
	screen := desktop.New(c)
	screen.SetUpdater(u)
	shell := &residentShell{}
	resident := desktop.NewResident(screen, shell)
	resident.Start()
	tt := newWindowTester(screen, 460, 680)
	waitText(t, c, tt, "已同步")

	u.Check(false)
	waitUpdateText(t, c, u, resident, tt, "发现新版本 v0.2.0", "更新并重启")

	// Pending receive authorization disables "更新并重启".
	emitAsk(t, bridge, 0x80000001, wire.ReceiveAsk{MAC: [6]byte{1, 2, 3, 4, 5, 6}, Sender: "Mac", Name: "doc.pdf", FileCount: 1, Total: 1024})
	waitUpdateText(t, c, u, resident, tt, "等待确认", "拒绝", "接受")
	if btn, ok := tt.AccessNamed("更新并重启"); !ok || !btn.Disabled {
		t.Fatalf("待确认接收授权时必须禁用更新并重启按钮：%+v", btn)
	}
	if err := tt.Click("拒绝"); err != nil {
		t.Fatal(err)
	}
	waitUpdateText(t, c, u, resident, tt, "就绪")

	// Active receive transfer also disables "更新并重启".
	beginReceive(t, bridge, c, 0x80000002, make([]byte, 24))
	waitUpdateText(t, c, u, resident, tt, "正在接收")
	if btn, ok := tt.AccessNamed("更新并重启"); !ok || !btn.Disabled {
		t.Fatalf("活动传输期间必须禁用更新并重启按钮：%+v", btn)
	}
	if err := bridge.Emit(wire.Frame{Type: wire.TransferAbort, ID: 0x80000002, Payload: []byte{wire.StatusTimeout}}); err != nil {
		t.Fatal(err)
	}
	waitUpdateText(t, c, u, resident, tt, "就绪")

	if btn, ok := tt.AccessNamed("更新并重启"); !ok || btn.Disabled {
		t.Fatalf("传输结束后应恢复更新并重启按钮：%+v", btn)
	}
	if err := tt.Click("更新并重启"); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(3 * time.Second)
	for !shell.relaunch {
		resident.Sync()
		tt.syncFrame()
		select {
		case <-c.Changes():
		case <-u.Changes():
		case <-deadline:
			t.Fatalf("更新完成后未触发优雅重启：relaunch=%v quit=%v texts=%v", shell.relaunch, shell.quit, tt.Texts())
		}
	}
	if installs != 1 || shell.quit {
		t.Fatalf("期望安装一次并调用 Relaunch 而非 Quit：installs=%d quit=%v", installs, shell.quit)
	}
	var goodbyes []byte
	for _, f := range bridge.Received() {
		if f.Type == wire.Goodbye {
			goodbyes = append(goodbyes, f.Type)
		}
	}
	if !bytes.Equal(goodbyes, []byte{wire.Goodbye}) {
		t.Fatalf("重启前必须优雅发送 GOODBYE 关闭会话：%x", goodbyes)
	}
	h, err := ports.Open(port)
	if err != nil {
		t.Fatalf("重启前未释放串口：%v", err)
	}
	h.Close()
}

func TestTransferStartingMidDownloadDefersRelaunchUntilIdle(t *testing.T) {
	ports := simulator.New()
	bridge := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "书房桥接器")
	c := session.New(ports, t.TempDir())
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()

	started := make(chan struct{})
	finishInstall := make(chan error, 1)
	svc := &fakeUpdateService{
		version: "0.1.0",
		checkFn: func(_ context.Context, _ int) (desktop.ReleaseUpdate, error) {
			return &fakeRelease{
				version: "0.2.0",
				install: func(_ context.Context, progress func(downloaded, total int64)) error {
					progress(50, 100)
					close(started)
					err := <-finishInstall
					if err == nil {
						progress(100, 100)
					}
					return err
				},
			}, nil
		},
	}
	u := desktop.NewUpdater(svc)
	screen := desktop.New(c)
	screen.SetUpdater(u)
	shell := &residentShell{}
	resident := desktop.NewResident(screen, shell)
	resident.Start()
	tt := newWindowTester(screen, 460, 680)
	waitText(t, c, tt, "已同步")

	u.Check(false)
	waitUpdateText(t, c, u, resident, tt, "更新并重启")
	if err := tt.Click("更新并重启"); err != nil {
		t.Fatal(err)
	}
	<-started
	waitUpdateText(t, c, u, resident, tt, "正在更新至 v0.2.0", "50%")

	// A transfer starts while the update archive is downloading.
	beginReceive(t, bridge, c, 0x80000003, make([]byte, 24))
	waitUpdateText(t, c, u, resident, tt, "正在接收")

	// Install finishes during the active transfer: must NOT interrupt or relaunch.
	finishInstall <- nil
	waitUpdateText(t, c, u, resident, tt, "v0.2.0 已就绪，待传输结束后重启", "立即重启")
	if shell.relaunch || shell.quit {
		t.Fatal("下载期间开始的新传输不得被自动重启中断")
	}
	if btn, ok := tt.AccessNamed("立即重启"); !ok || !btn.Disabled {
		t.Fatalf("传输期间立即重启按钮必须禁用：%+v", btn)
	}

	// Once the transfer ends, user can click "立即重启".
	if err := bridge.Emit(wire.Frame{Type: wire.TransferAbort, ID: 0x80000003, Payload: []byte{wire.StatusTimeout}}); err != nil {
		t.Fatal(err)
	}
	waitUpdateText(t, c, u, resident, tt, "v0.2.0 已安装，重启后生效")
	if btn, ok := tt.AccessNamed("立即重启"); !ok || btn.Disabled {
		t.Fatalf("传输结束后立即重启按钮应恢复可用：%+v", btn)
	}
	if err := tt.Click("立即重启"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for !shell.relaunch {
		resident.Sync()
		tt.syncFrame()
		select {
		case <-c.Changes():
		case <-deadline:
			t.Fatal("点击立即重启后未触发重启")
		}
	}
}

func TestFailedInstallShowsRetryBannerAndSucceedsOnRetry(t *testing.T) {
	c := session.New(simulator.New(), t.TempDir())
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	defer func() { stop(); <-done }()

	attempts := 0
	svc := &fakeUpdateService{
		version: "0.1.0",
		checkFn: func(_ context.Context, _ int) (desktop.ReleaseUpdate, error) {
			return &fakeRelease{
				version: "0.2.0",
				install: func(_ context.Context, _ func(int64, int64)) error {
					attempts++
					if attempts == 1 {
						return errors.New("signature mismatch")
					}
					return nil
				},
			}, nil
		},
	}
	u := desktop.NewUpdater(svc)
	screen := desktop.New(c)
	screen.SetUpdater(u)
	shell := &residentShell{}
	resident := desktop.NewResident(screen, shell)
	resident.Start()
	tt := newWindowTester(screen, 460, 680)

	u.Check(false)
	waitUpdateText(t, c, u, resident, tt, "更新并重启")
	if err := tt.Click("更新并重启"); err != nil {
		t.Fatal(err)
	}
	waitUpdateText(t, c, u, resident, tt, "更新失败：signature mismatch", "重试")
	if shell.relaunch {
		t.Fatal("安装失败不应触发重启")
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for !shell.relaunch {
		resident.Sync()
		tt.syncFrame()
		select {
		case <-c.Changes():
		case <-u.Changes():
		case <-deadline:
			t.Fatal("重试安装成功后未触发重启")
		}
	}
}
