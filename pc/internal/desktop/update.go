package desktop

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	PortableExecutableName = "esp32-airdrop.exe"
	ReleaseTagURLPrefix    = "https://github.com/Curtion/esp32-airdrop/releases/tag/v"
	UpdateInitialDelay     = 15 * time.Second
	UpdateCheckInterval    = 24 * time.Hour
)

// ValidatePortableExecutable ensures the running executable keeps the fixed
// filename expected by MyGo's portable in-place archive swap and relaunch.
func ValidatePortableExecutable(exePath string) error {
	base := filepath.Base(strings.TrimSpace(exePath))
	if !strings.EqualFold(base, PortableExecutableName) {
		return fmt.Errorf("当前文件名为 %s，请改回 %s 后再更新", base, PortableExecutableName)
	}
	return nil
}

// ReleaseUpdate represents a verified newer release returned by UpdateService.
type ReleaseUpdate interface {
	Version() string
	Install(ctx context.Context, progress func(downloaded, total int64)) error
}

// UpdateService abstracts mygo.Updater so state transitions and UI can be tested offline.
type UpdateService interface {
	CurrentVersion() string
	CheckAvailability() error
	Check(ctx context.Context) (ReleaseUpdate, error)
}

type UpdatePhase int

const (
	UpdateIdle UpdatePhase = iota
	UpdateUnavailable
	UpdateChecking
	UpdateCurrent
	UpdateAvailable
	UpdateInstalling
	UpdateReady
	UpdateFailed
)

// UpdateSnapshot is the immutable update state projected onto UI signals.
type UpdateSnapshot struct {
	CurrentVersion   string
	Phase            UpdatePhase
	AvailableVersion string
	HasPendingUpdate bool
	Downloaded       int64
	Total            int64
	Message          string
	Manual           bool
	BannerDismissed  bool
}

// Updater runs periodic and manual self-update checks off the UI thread.
type Updater struct {
	InitialDelay  time.Duration
	CheckInterval time.Duration
	Now           func() time.Time

	service UpdateService
	changes chan struct{}
	resume  chan struct{}

	mu           sync.Mutex
	runCtx       context.Context
	wg           sync.WaitGroup
	state        UpdateSnapshot
	pending      ReleaseUpdate
	autoRelaunch bool
	lastCheck    time.Time
}

func NewUpdater(service UpdateService) *Updater {
	u := &Updater{
		InitialDelay:  UpdateInitialDelay,
		CheckInterval: UpdateCheckInterval,
		Now:           time.Now,
		service:       service,
		changes:       make(chan struct{}, 1),
	}
	u.resume = make(chan struct{}, 1)
	if service == nil {
		u.state = UpdateSnapshot{Phase: UpdateUnavailable, Message: "开发构建不支持自动更新"}
		return u
	}
	u.state.CurrentVersion = normalizeVersion(service.CurrentVersion())
	if err := service.CheckAvailability(); err != nil {
		u.state.Phase = UpdateUnavailable
		u.state.Message = err.Error()
	}
	return u
}

func normalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

func (u *Updater) Changes() <-chan struct{} { return u.changes }

func (u *Updater) Snapshot() UpdateSnapshot {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.state
}

func (u *Updater) changed() {
	select {
	case u.changes <- struct{}{}:
	default:
	}
}

func (u *Updater) now() time.Time {
	if u.Now != nil {
		return u.Now()
	}
	return time.Now()
}

func (u *Updater) baseContext() context.Context {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.runCtx != nil {
		return u.runCtx
	}
	return context.Background()
}

// Run schedules the startup and periodic background checks until ctx is canceled.
func (u *Updater) Run(ctx context.Context) {
	u.mu.Lock()
	u.runCtx = ctx
	u.mu.Unlock()
	defer func() {
		u.wg.Wait()
		u.mu.Lock()
		if u.runCtx == ctx {
			u.runCtx = nil
		}
		u.mu.Unlock()
	}()
	if u.service == nil || u.service.CheckAvailability() != nil {
		<-ctx.Done()
		return
	}
	delay := u.InitialDelay
	if delay < 0 {
		delay = 0
	}
	interval := u.CheckInterval
	if interval <= 0 {
		interval = UpdateCheckInterval
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	initialDone := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			initialDone = true
			u.Check(false)
			timer.Reset(interval)
		case <-u.resume:
			if !initialDone {
				continue
			}
			u.mu.Lock()
			last := u.lastCheck
			u.mu.Unlock()
			now := u.now()
			if last.IsZero() || last.After(now) || now.Sub(last) >= interval {
				u.Check(false)
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(interval)
			}
		}
	}
}

// NotifyResume prompts the scheduler to check after system wake if an interval has elapsed.
func (u *Updater) NotifyResume() {
	select {
	case u.resume <- struct{}{}:
	default:
	}
}

// Check queries the update feed. Background errors stay silent and preserve any
// previously discovered update.
func (u *Updater) Check(manual bool) {
	if u.service == nil {
		return
	}
	if err := u.service.CheckAvailability(); err != nil {
		u.mu.Lock()
		u.state.Phase = UpdateUnavailable
		u.state.Message = err.Error()
		u.state.Manual = manual
		u.pending = nil
		u.state.HasPendingUpdate = false
		u.mu.Unlock()
		u.changed()
		return
	}

	u.mu.Lock()
	if u.state.Phase == UpdateChecking || u.state.Phase == UpdateInstalling || u.state.Phase == UpdateReady {
		u.mu.Unlock()
		return
	}
	prevPhase := u.state.Phase
	prevPending := u.pending
	prevVersion := u.state.AvailableVersion
	prevDismissed := u.state.BannerDismissed
	u.state.Phase = UpdateChecking
	u.state.Manual = manual
	if manual {
		u.state.Message = ""
	}
	u.lastCheck = u.now()
	u.wg.Add(1)
	u.mu.Unlock()
	u.changed()

	ctx := u.baseContext()
	go func() {
		defer u.wg.Done()
		rel, err := u.service.Check(ctx)
		if ctx.Err() != nil {
			u.mu.Lock()
			if u.state.Phase == UpdateChecking {
				u.state.Phase = prevPhase
			}
			u.mu.Unlock()
			return
		}
		u.mu.Lock()
		u.lastCheck = u.now()
		switch {
		case err != nil:
			if manual {
				u.state.Phase = UpdateFailed
				u.state.Manual = true
				u.state.Message = "检查更新失败：" + err.Error()
				u.state.HasPendingUpdate = u.pending != nil
			} else if prevPending != nil {
				u.pending = prevPending
				u.state.Phase = UpdateAvailable
				u.state.AvailableVersion = prevVersion
				u.state.HasPendingUpdate = true
				u.state.BannerDismissed = prevDismissed
			} else {
				u.state.Phase = UpdateIdle
				u.state.Manual = false
			}
		case rel == nil:
			u.pending = nil
			u.state.Phase = UpdateCurrent
			u.state.AvailableVersion = ""
			u.state.HasPendingUpdate = false
			u.state.Message = ""
			u.state.Manual = manual
			u.state.BannerDismissed = false
		default:
			ver := normalizeVersion(rel.Version())
			u.pending = rel
			u.state.Phase = UpdateAvailable
			u.state.AvailableVersion = ver
			u.state.HasPendingUpdate = true
			u.state.Message = ""
			u.state.Manual = manual
			if manual || ver != prevVersion {
				u.state.BannerDismissed = false
			} else {
				u.state.BannerDismissed = prevDismissed
			}
		}
		u.mu.Unlock()
		u.changed()
	}()
}

// Install downloads and applies the pending update, requesting automatic relaunch
// upon completion unless a transfer becomes active before restart.
func (u *Updater) Install() {
	if u.service == nil {
		return
	}
	if err := u.service.CheckAvailability(); err != nil {
		u.mu.Lock()
		u.state.Phase = UpdateUnavailable
		u.state.Message = err.Error()
		u.state.Manual = true
		u.mu.Unlock()
		u.changed()
		return
	}
	u.mu.Lock()
	rel := u.pending
	if rel == nil || (u.state.Phase != UpdateAvailable && u.state.Phase != UpdateFailed) {
		u.mu.Unlock()
		return
	}
	u.state.Phase = UpdateInstalling
	u.state.Downloaded = 0
	u.state.Total = 0
	u.state.Message = ""
	u.state.Manual = true
	u.state.BannerDismissed = false
	u.autoRelaunch = false
	u.wg.Add(1)
	u.mu.Unlock()
	u.changed()

	ctx := u.baseContext()
	go func() {
		defer u.wg.Done()
		lastPercent := -1
		var lastBytes int64
		err := rel.Install(ctx, func(downloaded, total int64) {
			notify := false
			if total > 0 {
				percent := int(downloaded * 100 / total)
				if percent != lastPercent {
					lastPercent = percent
					notify = true
				}
			} else if downloaded-lastBytes >= 128<<10 || lastBytes == 0 {
				lastBytes = downloaded
				notify = true
			}
			u.mu.Lock()
			u.state.Downloaded = downloaded
			u.state.Total = total
			u.mu.Unlock()
			if notify {
				u.changed()
			}
		})
		if ctx.Err() != nil {
			u.mu.Lock()
			if u.state.Phase == UpdateInstalling {
				u.state.Phase = UpdateAvailable
			}
			u.mu.Unlock()
			return
		}
		u.mu.Lock()
		if err != nil {
			u.state.Phase = UpdateFailed
			u.state.Manual = true
			u.state.Message = "更新失败：" + err.Error()
			u.state.HasPendingUpdate = u.pending != nil
			u.state.BannerDismissed = false
		} else {
			u.state.Phase = UpdateReady
			u.state.Message = ""
			u.state.BannerDismissed = false
			u.autoRelaunch = true
		}
		u.mu.Unlock()
		u.changed()
	}()
}

// TakeAutoRelaunch reports once that an update just finished installing and
// requested an automatic relaunch.
func (u *Updater) TakeAutoRelaunch() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.autoRelaunch {
		return false
	}
	u.autoRelaunch = false
	return true
}

// DismissBanner hides the top update banner for the remainder of this run.
func (u *Updater) DismissBanner() {
	u.mu.Lock()
	if u.state.Phase == UpdateInstalling || u.state.Phase == UpdateReady {
		u.mu.Unlock()
		return
	}
	u.state.BannerDismissed = true
	u.mu.Unlock()
	u.changed()
}

func (s *Screen) startUpdate() {
	if s.updater == nil || s.state.Peek().TransferBusy() {
		return
	}
	s.updater.Install()
}

func (s *Screen) relaunchForUpdate() {
	if s.resident == nil || s.state.Peek().TransferBusy() {
		return
	}
	s.resident.RequestRelaunch()
}

func (s *Screen) openReleaseNotes(version string) {
	version = normalizeVersion(version)
	if version == "" || s.OpenURL == nil {
		return
	}
	if err := s.OpenURL(ReleaseTagURLPrefix + version); err != nil {
		s.setNotice("无法打开更新说明：" + err.Error())
	}
}

func updateProgressText(u UpdateSnapshot) string {
	switch {
	case u.Total > 0 && u.Downloaded >= u.Total:
		return "正在替换…"
	case u.Total > 0:
		return fmt.Sprintf("%d%%", int(u.Downloaded*100/u.Total))
	case u.Downloaded > 0:
		return formatBytes(uint64(u.Downloaded))
	default:
		return "准备下载…"
	}
}

func updateProgressValue(u UpdateSnapshot) float64 {
	if u.Total <= 0 {
		return -1
	}
	return min(1, float64(u.Downloaded)/float64(u.Total))
}

func (s *Screen) updateBanner() {
	bannerKind := func() UpdatePhase {
		u := s.update.Get()
		switch u.Phase {
		case UpdateAvailable:
			if u.BannerDismissed {
				return UpdateIdle
			}
			return UpdateAvailable
		case UpdateInstalling:
			return UpdateInstalling
		case UpdateReady:
			return UpdateReady
		case UpdateFailed:
			if u.HasPendingUpdate && !u.BannerDismissed {
				return UpdateFailed
			}
			return UpdateIdle
		default:
			return UpdateIdle
		}
	}
	busy := func() bool { return s.state.Get().TransferBusy() }
	ui.DynamicOn(bannerKind, func(kind UpdatePhase) {
		switch kind {
		case UpdateAvailable:
			ui.Row().Key("update-banner-available").Style(style.Width(style.Fill), style.Padding(5, 12), style.Gap(6), style.Align(style.Center),
				style.Background(controlPalette.AccentSoft), style.BorderWidth(0, 0, 1, 0), style.BorderColor(controlPalette.AccentBorder)).Children(func() {
				ui.Text(func() string { return "发现新版本 v" + s.update.Get().AvailableVersion }).
					Style(style.Grow(1), style.MinWidth(0), style.MaxLines(1), style.FontSize(12), style.FontWeight(600), style.TextColor(style.Palette.Accent))
				ui.Show(func() bool { return s.OpenURL != nil }, func() {
					ghostButton("更新说明").OnClick(func() { s.openReleaseNotes(s.update.Peek().AvailableVersion) })
				})
				compactActionButton("更新并重启", true, false).Key("update-install").Disabled(busy).
					Tooltip(func() string {
						if busy() {
							return "传输进行中，完成后可更新"
						}
						return ""
					}).OnClick(s.startUpdate)
				iconButton(iconClose, "收起更新提示", "收起").Style(style.Width(22), style.Height(22)).OnClick(func() {
					if s.updater != nil {
						s.updater.DismissBanner()
					}
				})
			})
		case UpdateInstalling:
			ui.Column().Key("update-banner-installing").Style(style.Width(style.Fill), style.Padding(6, 12), style.Gap(4),
				style.Background(controlPalette.AccentSoft), style.BorderWidth(0, 0, 1, 0), style.BorderColor(controlPalette.AccentBorder)).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
					ui.Text(func() string { return "正在更新至 v" + s.update.Get().AvailableVersion }).
						Style(style.Grow(1), style.MinWidth(0), style.MaxLines(1), style.FontSize(12), style.FontWeight(600), style.TextColor(style.Palette.Accent))
					ui.Text(func() string { return updateProgressText(s.update.Get()) }).
						Style(style.Font("Consolas"), style.FontSize(11), style.TextColor(style.Palette.TextMuted))
				})
				ui.ProgressBar(func() float64 { return updateProgressValue(s.update.Get()) }).
					Style(style.Width(style.Fill), style.Height(3), style.Radius(1.5), style.Background(controlPalette.SurfaceAlt), style.TextColor(style.Palette.Accent)).
					Label("更新进度")
			})
		case UpdateReady:
			ui.Row().Key("update-banner-ready").Style(style.Width(style.Fill), style.Padding(5, 12), style.Gap(6), style.Align(style.Center),
				style.Background(controlPalette.SuccessSoft), style.BorderWidth(0, 0, 1, 0), style.BorderColor(style.Palette.Border)).Children(func() {
				ui.Text(func() string {
					ver := s.update.Get().AvailableVersion
					if busy() {
						return "v" + ver + " 已就绪，待传输结束后重启"
					}
					return "v" + ver + " 已安装，重启后生效"
				}).Style(style.Grow(1), style.MinWidth(0), style.MaxLines(1), style.FontSize(12), style.FontWeight(600), style.TextColor(style.Palette.Success))
				compactActionButton("立即重启", true, false).Key("update-relaunch").Disabled(busy).
					Tooltip(func() string {
						if busy() {
							return "传输进行中，完成后可重启"
						}
						return ""
					}).OnClick(s.relaunchForUpdate)
			})
		case UpdateFailed:
			ui.Row().Key("update-banner-failed").Style(style.Width(style.Fill), style.Padding(5, 12), style.Gap(6), style.Align(style.Center),
				style.Background(controlPalette.DangerSoft), style.BorderWidth(0, 0, 1, 0), style.BorderColor(style.Palette.Border)).Children(func() {
				ui.Text(func() string { return s.update.Get().Message }).Role(ui.RoleAlert).
					Style(style.Grow(1), style.MinWidth(0), style.MaxLines(2), style.FontSize(12), style.TextColor(style.Palette.Danger))
				compactActionButton("重试", false, false).Key("update-retry").Disabled(busy).OnClick(s.startUpdate)
				ghostButton("收起").OnClick(func() {
					if s.updater != nil {
						s.updater.DismissBanner()
					}
				})
			})
		}
	})
}

func (s *Screen) updateSettingsSection() {
	busy := func() bool { return s.state.Get().TransferBusy() }
	versionLabel := func() string {
		if v := s.update.Get().CurrentVersion; v != "" {
			return "v" + v
		}
		return "开发构建"
	}
	ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text("软件更新").Style(style.FontSize(12), style.FontWeight(500), style.TextColor(style.Palette.TextMuted))
			ui.Text(versionLabel).Style(style.Font("Consolas"), style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
			ui.Spacer()
			ui.DynamicOn(func() UpdatePhase { return s.update.Get().Phase }, func(phase UpdatePhase) {
				switch phase {
				case UpdateUnavailable:
					compactActionButton("检查更新", false, true).Key("settings-check-update").
						Tooltip(func() string { return s.update.Get().Message })
				case UpdateChecking:
					compactActionButton("检查中…", false, true).Key("settings-check-update")
				case UpdateAvailable:
					compactActionButton("更新并重启", true, false).Key("settings-install-update").Disabled(busy).
						OnClick(func() {
							s.settingsOpen.Set(false)
							s.startUpdate()
						})
				case UpdateInstalling:
					compactActionButton("更新中…", false, true).Key("settings-install-update")
				case UpdateReady:
					compactActionButton("立即重启", true, false).Key("settings-relaunch-update").Disabled(busy).
						OnClick(s.relaunchForUpdate)
				default:
					compactActionButton("检查更新", false, false).Key("settings-check-update").OnClick(func() {
						if s.updater != nil {
							s.updater.Check(true)
						}
					})
				}
			})
		})
		ui.DynamicOn(func() UpdatePhase {
			u := s.update.Get()
			switch u.Phase {
			case UpdateUnavailable:
				if u.CurrentVersion != "" && u.Message != "" {
					return UpdateUnavailable
				}
			case UpdateCurrent:
				if u.Manual {
					return UpdateCurrent
				}
			case UpdateAvailable:
				return UpdateAvailable
			case UpdateInstalling:
				return UpdateInstalling
			case UpdateReady:
				return UpdateReady
			case UpdateFailed:
				if u.Manual && u.Message != "" {
					return UpdateFailed
				}
			}
			return UpdateIdle
		}, func(phase UpdatePhase) {
			switch phase {
			case UpdateUnavailable:
				ui.Text(func() string { return s.update.Get().Message }).Role(ui.RoleAlert).
					Style(style.FontSize(11.5), style.TextColor(style.Palette.Warning))
			case UpdateCurrent:
				ui.Text("已是最新版本").Role(ui.RoleStatus).
					Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
			case UpdateAvailable:
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
					ui.Text(func() string {
						ver := s.update.Get().AvailableVersion
						if busy() {
							return "发现新版本 v" + ver + "（传输完成后可更新）"
						}
						return "发现新版本 v" + ver
					}).Style(style.Grow(1), style.MinWidth(0), style.FontSize(11.5), style.TextColor(style.Palette.Accent))
					ui.Show(func() bool { return s.OpenURL != nil }, func() {
						ghostButton("更新说明").OnClick(func() { s.openReleaseNotes(s.update.Peek().AvailableVersion) })
					})
				})
			case UpdateInstalling:
				ui.Text(func() string {
					return "正在更新至 v" + s.update.Get().AvailableVersion + " · " + updateProgressText(s.update.Get())
				}).Style(style.FontSize(11.5), style.TextColor(style.Palette.Accent))
			case UpdateReady:
				ui.Text(func() string {
					ver := s.update.Get().AvailableVersion
					if busy() {
						return "v" + ver + " 已就绪，待传输结束后可重启"
					}
					return "v" + ver + " 已安装，重启后生效"
				}).Style(style.FontSize(11.5), style.TextColor(style.Palette.Success))
			case UpdateFailed:
				ui.Text(func() string { return s.update.Get().Message }).Role(ui.RoleAlert).
					Style(style.FontSize(11.5), style.TextColor(style.Palette.Danger))
			}
		})
	})
}
