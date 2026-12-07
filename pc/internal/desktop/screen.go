package desktop

import (
	"fmt"
	"reflect"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Screen binds the native window to snapshots published on its UI thread.
type Screen struct {
	OpenDiagnostics func()
	OpenURL         func(string) error
	Files           FileShell

	controller  *session.Controller
	resident    *Resident
	updater     *Updater
	light, dark *ui.Theme
	peerUI      peerFeedback

	state              *ui.Signal[session.Snapshot]
	update             *ui.Signal[UpdateSnapshot]
	history            *ui.Signal[session.History]
	settingsOpen       *ui.Signal[bool]
	confirmDisconnect  *ui.Signal[bool]
	confirmQuit        *ui.Signal[bool]
	confirmedTransfer  *session.Transfer
	themeChoice        *ui.Signal[string]
	receiveMode        *ui.Signal[string]
	showReceiveOverlay *ui.Signal[bool]
	autoOpenFolder     *ui.Signal[bool]
	login              *ui.Signal[bool]
	loginError         *ui.Signal[string]
	notice             *ui.Signal[string]
	dismissedOutcome   *ui.Signal[time.Time]
}

func sameValue[T any](a, b T) bool { return reflect.DeepEqual(a, b) }

func New(controller *session.Controller) *Screen {
	state := controller.Snapshot()
	return &Screen{
		controller:         controller,
		state:              ui.NewSignalFunc(state, sameValue[session.Snapshot]),
		update:             ui.NewSignalFunc(UpdateSnapshot{Phase: UpdateUnavailable, Message: "开发构建不支持自动更新"}, sameValue[UpdateSnapshot]),
		history:            ui.NewSignalFunc(controller.History(), sameValue[session.History]),
		settingsOpen:       ui.NewSignal(false),
		confirmDisconnect:  ui.NewSignal(false),
		confirmQuit:        ui.NewSignal(false),
		themeChoice:        ui.NewSignal(state.Theme),
		receiveMode:        ui.NewSignal(state.ReceiveMode),
		showReceiveOverlay: ui.NewSignal(state.ShowReceiveOverlay),
		autoOpenFolder:     ui.NewSignal(state.AutoOpenFolder),
		login:              ui.NewSignal(false),
		loginError:         ui.NewSignal(""),
		notice:             ui.NewSignal(""),
		dismissedOutcome:   ui.NewSignal(time.Time{}),
		light:              hardwareTheme(false),
		dark:               hardwareTheme(true),
	}
}

// SetUpdater binds the self-update controller before the window starts rendering.
func (s *Screen) SetUpdater(u *Updater) {
	s.updater = u
	if u != nil {
		s.update.Set(u.Snapshot())
	}
}

// Sync publishes a controller update. Native callbacks and test hosts call it on the UI thread.
func (s *Screen) Sync() { s.sync(s.controller.Snapshot()) }

func (s *Screen) sync(state session.Snapshot) {
	s.state.Set(state)
	if s.updater != nil {
		s.update.Set(s.updater.Snapshot())
	}
	// Editing controls also return to the committed value when persistence fails.
	s.themeChoice.Set(state.Theme)
	s.receiveMode.Set(state.ReceiveMode)
	s.showReceiveOverlay.Set(state.ShowReceiveOverlay)
	s.autoOpenFolder.Set(state.AutoOpenFolder)
	s.history.Set(s.controller.History())
	if s.resident != nil {
		s.login.Set(s.resident.login)
		s.loginError.Set(s.resident.loginError)
	}
}

func (s *Screen) setNotice(message string) { s.notice.Set(message) }

func (s *Screen) View() {
	c := ui.Current()
	state := s.state.Get
	ui.Watch(func() string { return state().Theme }, func(mode, _ string) { applyTheme(c, mode, s.light, s.dark) })
	ui.WatchFunc(state, func(current, _ session.Snapshot) { s.syncPeerFeedback(c, current) }, nil)
	connected := func() bool { return state().Phase == session.Connected }
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Palette.Background)).Children(func() {
		s.header(c)
		s.updateBanner()
		s.receiveAuthorizationBar(c)
		s.noticeBar()
		ui.Show(func() bool {
			view := state()
			return view.Active != nil || view.ReservedReceive != nil
		}, s.transferBar)
		ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(9, 12), style.Gap(6),
				style.BorderWidth(0, 0, 1, 0), style.BorderColor(style.Palette.Border)).Children(func() {
				ui.Show(connected, func() {
					s.nearby(c, state)
				}, func() { s.offlineDeck(c) })
			})
			s.recentTransfers(s.history.Get)
		})
		s.directoryBar()
	})
	s.disconnectDialog()
	s.settingsDialog()
}

func (s *Screen) noticeBar() {
	notice := ui.NewMemo(func() string {
		state := s.state.Get()
		if message := s.notice.Get(); message != "" {
			return message
		}
		if state.Phase == session.Connected && state.Message != "" {
			return state.Message
		}
		if out := state.LastOutcome; state.Active == nil && out != nil && out.Status == session.TransferFailed && !out.Completed.Equal(s.dismissedOutcome.Get()) {
			return out.Detail
		}
		return ""
	})
	ui.Show(func() bool { return notice.Get() != "" }, func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(5, 12), style.Gap(8), style.Align(style.Center),
			style.Background(controlPalette.DangerSoft), style.BorderWidth(0, 0, 1, 0), style.BorderColor(style.Palette.Border)).Children(func() {
			ui.Text(notice).Style(style.Grow(1), style.MinWidth(0), style.FontSize(12), style.TextColor(style.Palette.Danger)).Role(ui.RoleAlert)
			ghostButton("收起").OnClick(func() {
				if out := s.state.Peek().LastOutcome; out != nil {
					s.dismissedOutcome.Set(out.Completed)
				}
				s.setNotice("")
				s.controller.DismissMessage()
			})
		})
	})
}

func (s *Screen) offlineDeck(c *ui.Context) {
	display := func() connectionDisplay { return describe(s.state.Get(), c.Theme()) }
	ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(4), style.Background(style.Palette.Surface),
		style.BorderWidth(1), style.BorderColor(controlPalette.BorderStrong), style.Radius(6)).Children(func() {
		ui.Text(func() string { return display().heading }).Style(style.FontSize(13), style.FontWeight(600))
		ui.Show(func() bool { return display().hint != "" }, func() {
			ui.Text(func() string { return display().hint }).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
		})
		ui.Show(func() bool { return s.state.Get().Phase == session.Choosing }, func() {
			ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6), style.Padding(4, 0, 0, 0)).Children(func() {
				ui.For(func() []session.Bridge { return s.state.Get().Bridges }, func(b session.Bridge) session.Bridge { return b }, func(b session.Bridge) {
					compactActionButton(bridgeLabel(b), false, false).OnClick(func() { s.controller.Select(b.Port) })
				})
			})
		})
	})
}

func bridgeLabel(b session.Bridge) string {
	if b.Name == "" {
		return "桥接器（" + b.Port.Name + "）"
	}
	return b.Name + "（" + b.Port.Name + "）"
}

type connectionDisplay struct {
	status, heading, hint string
	led                   style.Color
}

func describe(state session.Snapshot, t *ui.Theme) connectionDisplay {
	switch state.Phase {
	case session.Connected:
		return connectionDisplay{status: "就绪", led: t.Success}
	case session.Disconnected:
		return connectionDisplay{"已断开", "串口已释放，点击“连接”恢复", "", t.TextMuted}
	case session.Choosing:
		return connectionDisplay{"等待选择", "选择桥接器", "", t.Warning}
	case session.Busy:
		return connectionDisplay{"端口忙碌", "串口被占用", state.Message, t.Warning}
	case session.Incompatible:
		return connectionDisplay{"版本不兼容", "需要更新", state.Message, t.Danger}
	case session.Failed:
		return connectionDisplay{"连接失败", "无法连接桥接器", state.Message, t.Danger}
	case session.Connecting:
		return connectionDisplay{"连接中", "正在连接 " + state.Port.Name + "…", "", t.Warning}
	default:
		return connectionDisplay{"等待接入", "未检测到桥接器", "请通过 USB 连接", t.TextMuted}
	}
}

func (s *Screen) header(c *ui.Context) {
	state := s.state.Get
	connected := func() bool { return state().Phase == session.Connected }
	name := func() string {
		if n := state().Info.Name; n != "" {
			return n
		}
		return "桥接器"
	}
	display := ui.NewMemo(func() connectionDisplay {
		view := state()
		d := describe(view, c.Theme())
		switch {
		case view.PendingReceive != nil:
			d.status, d.led = "等待确认", c.Theme().Warning
		case view.Active != nil:
			d.status, d.led = "传输中", c.Theme().Warning
		case view.ReservedReceive != nil:
			d.status, d.led = "等待接收", c.Theme().Warning
		}
		return d
	})
	sep := func() {
		ui.Box().Style(style.Width(1), style.Height(9), style.Background(controlPalette.BorderStrong)).AccessHidden(true)
	}
	title := func() {
		ui.Text(name).Tooltip(name).Style(style.FontSize(14), style.FontWeight(600), style.MaxLines(1), style.MinWidth(0), style.Shrink(1))
	}
	ui.Row().Style(style.Width(style.Fill), style.Padding(8, 12), style.Align(style.Center), style.Gap(8),
		style.Background(style.Palette.Surface), style.BorderWidth(0, 0, 1, 0), style.BorderColor(style.Palette.Border)).Children(func() {
		indicator(c, 24, func() style.Color { return display.Get().led }, func() bool { return connected() || state().Active != nil })
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
			ui.Show(func() bool { return connected() && len(state().Bridges) > 1 }, func() {
				switcher := ui.ButtonBase().Key("bridge-selector").Label("切换桥接器").Disabled(func() bool { return state().TransferBusy() }).
					Style(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(3), style.Padding(1, 4),
						style.Radius(4), style.AlignSelf(style.Start), style.Hover(style.Background(controlPalette.Hover)))
				switcher.Children(func() {
					title()
					ui.Icon(iconChevronDown).Style(style.Width(12), style.Height(12), style.TextColor(style.Palette.TextMuted))
				})
				switcher.Menu(func(m *ui.Menu) {
					view := s.state.Peek()
					for _, b := range view.Bridges {
						m.Item(bridgeLabel(b)).Radio(b.Port == view.Port).OnClick(func() { s.controller.Select(b.Port) })
					}
				})
			}, title)
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6), style.FontSize(11), style.TextColor(style.Palette.TextMuted)).Children(func() {
				ui.Text(func() string { return display.Get().status }).Role(ui.RoleStatus)
				ui.Show(connected, func() {
					sep()
					ui.Text(func() string { return state().Port.Name }).Style(style.Font("Consolas"))
					ui.Show(func() bool { return state().HasStats }, func() {
						sep()
						ui.Text(func() string { return fmt.Sprintf("信道 %d", state().Stats.Channel) }).Style(style.FontFeatures("tnum"))
						sep()
						ui.Text(func() string {
							if state().Stats.Synced {
								return "已同步"
							}
							return "等待同步"
						})
					})
				})
			})
		})
		ui.Row().Style(style.Align(style.Center), style.Gap(2)).Children(func() {
			iconButton(iconDiagnostics, "诊断", "桥接器诊断").Key("diag").OnClick(func() {
				if s.OpenDiagnostics != nil {
					s.OpenDiagnostics()
				}
			})
			iconButton(iconSettings, "设置", "设置").Key("settings").OnClick(func() {
				if s.resident != nil {
					s.resident.RefreshLogin()
				}
				s.settingsOpen.Set(true)
			})
			ui.Box().Style(style.Width(2)).AccessHidden(true)
			ui.DynamicOn(func() session.Phase { return state().Phase }, func(phase session.Phase) {
				if phase == session.Connected {
					compactActionButton("断开", false, false).Key("disconnect").OnClick(s.RequestDisconnect)
					return
				}
				action := "连接"
				if phase == session.Busy || phase == session.Failed {
					action = "重试"
				}
				compactActionButton(action, true, phase == session.Choosing || phase == session.Connecting).Key("connect").OnClick(s.controller.Connect)
			})
		})
	})
}

// Paint the LED at 2x and update it only when its color, theme or active state changes.
func indicator(c *ui.Context, size float32, color func() style.Color, lit func() bool) {
	type indicatorState struct {
		theme *ui.Theme
		led   style.Color
		lit   bool
	}
	appearance := ui.NewMemo(func() indicatorState { return indicatorState{c.Theme(), color(), lit()} })
	badge := ui.NewCanvas(48, 48)
	element := ui.Box().Style(style.Width(size), style.Height(size)).AccessHidden(true)
	ui.Watch(appearance.Get, func(_, _ indicatorState) { element.Repaint() })
	element.Draw(func(painter *ui.Painter, r ui.Rect) {
		current := appearance.Peek()
		surface := uiPalette(current.theme).SurfaceAlt
		badge.Draw(painter, func(cp *ui.Painter) {
			cp.Fill(ui.Rect{X: 1, Y: 1, W: 46, H: 46}, surface, 12)
			cp.Border(ui.Rect{X: 1, Y: 1, W: 46, H: 46}, current.theme.Border, 2, 12)
			if current.lit {
				cp.Fill(ui.Rect{X: 11, Y: 11, W: 26, H: 26}, current.led.Mix(surface, 0.72), 13)
			}
			cp.Fill(ui.Rect{X: 16, Y: 16, W: 16, H: 16}, current.led, 8)
		})
		painter.Image(badge.Bitmap(), r, ui.Contain)
	})
}
