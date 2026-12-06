package desktop

import (
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo/ui"
)

// Screen draws the main window from the current bridge session.
type Screen struct {
	resident          *Resident
	confirmQuit       bool
	OpenDiagnostics   func()
	Files             FileShell
	settingsOpen      bool
	notice            string
	dismissedOutcome  time.Time
	confirmDisconnect bool
	confirmedTransfer *session.Transfer
	controller        *session.Controller
	light, dark       *ui.Theme
	ledBadge          *ui.Canvas
	peerUI            peerFeedback
}

func New(controller *session.Controller) *Screen {
	return &Screen{
		controller: controller,
		light:      hardwareTheme(false),
		dark:       hardwareTheme(true),
		ledBadge:   ui.NewCanvas(48, 48),
	}
}

func (s *Screen) View(c *ui.Context) {
	state := s.controller.Snapshot()
	theme := selectTheme(c, state.Theme, s.light, s.dark)
	c.SetTheme(theme)
	p := uiPalette(theme)
	s.syncPeerFeedback(c, state)
	display := describe(state, theme)
	if state.Active != nil {
		display.status, display.led = "传输中", theme.Warning
	}
	ui.Column(c).Fill().Background(theme.Background).Children(func() {
		s.header(c, state, display)
		notice := s.notice
		if notice == "" && state.Phase == session.Connected {
			notice = state.Message
		}
		if out := state.LastOutcome; notice == "" && state.Active == nil && out != nil && out.Status == session.TransferFailed && !out.Completed.Equal(s.dismissedOutcome) {
			notice = out.Detail
		}
		if notice != "" {
			ui.Row(c).FillWidth().Padding(5, 12).Gap(8).AlignItems(ui.Center).
				Background(p.DangerSoft).BorderWidth(0, 0, 1, 0).BorderColor(theme.Border).Children(func() {
				ui.Text(c, notice).Grow(1).MinWidth(0).FontSize(12).TextColor(theme.Danger).Role(ui.RoleAlert)
				if ghostButton(c, "收起", false).Clicked() {
					s.notice = ""
					if state.LastOutcome != nil {
						s.dismissedOutcome = state.LastOutcome.Completed
					}
					s.controller.DismissMessage()
				}
			})
		}
		if state.Active != nil {
			s.transferBar(c, state.Active)
		}
		// Split-deck body: top fixed/natural peers deck + bottom flex-fill history ledger.
		ui.Column(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(9, 12).Gap(6).
				BorderWidth(0, 0, 1, 0).BorderColor(theme.Border).Children(func() {
				if state.Phase == session.Connected {
					s.nearby(c, state)
				} else {
					s.offlineDeck(c, state, display)
				}
			})
			s.recentTransfers(c)
		})
		s.directoryBar(c, state.SaveDir)
	})
	s.disconnectDialog(c)
	s.settingsDialog(c, state)
}

func (s *Screen) offlineDeck(c *ui.Context, state session.Snapshot, display connectionDisplay) {
	t := c.Theme()
	p := uiPalette(t)
	ui.Column(c).FillWidth().Padding(10, 12).Gap(4).
		Background(t.Surface).Border(1, p.BorderStrong).Radius(6).Children(func() {
		ui.Text(c, display.heading).FontSize(13).FontWeight(600)
		ui.Text(c, display.hint).FontSize(12).TextColor(t.TextMuted)
		if state.Phase == session.Choosing {
			ui.Row(c).FillWidth().Wrap().Gap(6).Padding(4, 0, 0, 0).Children(func() {
				for _, b := range state.Bridges {
					if compactActionButton(c.Key(b.Port.Name), bridgeLabel(b), false, false).Clicked() {
						s.controller.Select(b.Port)
					}
				}
			})
		}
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
	led                   ui.Color
}

func describe(state session.Snapshot, t *ui.Theme) connectionDisplay {
	switch state.Phase {
	case session.Connected:
		return connectionDisplay{status: "就绪", led: t.Success}
	case session.Disconnected:
		return connectionDisplay{"已断开", "串口已释放", "自动连接已暂停。点击“连接”即可恢复会话。", t.TextMuted}
	case session.Choosing:
		return connectionDisplay{"等待选择", "选择桥接器", "检测到多个桥接器。选择本次使用的桥接器。", t.Warning}
	case session.Busy:
		return connectionDisplay{"端口忙碌", "串口被占用", state.Message, t.Warning}
	case session.Incompatible:
		return connectionDisplay{"版本不兼容", "需要更新", state.Message, t.Danger}
	case session.Failed:
		return connectionDisplay{"连接失败", "无法连接桥接器", state.Message, t.Danger}
	case session.Connecting:
		return connectionDisplay{"连接中", "正在连接桥接器", "正在通过 " + state.Port.Name + " 建立会话。", t.Warning}
	default:
		return connectionDisplay{"等待接入", "未检测到桥接器", "请用 USB 数据线将 ESP32-C5 桥接器连接到电脑。", t.TextMuted}
	}
}

func (s *Screen) header(c *ui.Context, state session.Snapshot, display connectionDisplay) {
	t := c.Theme()
	p := uiPalette(t)
	name := state.Info.Name
	if name == "" {
		name = "桥接器"
	}
	sep := func() {
		ui.Box(c).Size(1, 9).Background(p.BorderStrong).AccessHidden(true)
	}
	ui.Row(c).FillWidth().Padding(8, 12).AlignItems(ui.Center).Gap(8).
		Background(t.Surface).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		s.indicator(c, display.led, state.Phase == session.Connected || state.Active != nil)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			if state.Phase == session.Connected && len(state.Bridges) > 1 {
				sw := ui.ButtonBase(c.Key("bridge-selector")).Label("切换桥接器").Disabled(state.Active != nil).
					Row().AlignItems(ui.Center).Gap(3).Padding(1, 4).Radius(4).AlignSelf(ui.Start)
				if sw.Hovered() && state.Active == nil {
					sw.Background(p.Hover)
				}
				sw.Children(func() {
					ui.Text(c, name).FontSize(14).FontWeight(600).MaxLines(1).MinWidth(0).Shrink(1).Tooltip(name)
					ui.Icon(c, iconChevronDown).Size(12, 12).TextColor(t.TextMuted)
				})
				sw.Menu(func(m *ui.Menu) {
					for _, b := range state.Bridges {
						if m.Item(bridgeLabel(b)).Radio(b.Port == state.Port).Chosen() {
							s.controller.Select(b.Port)
						}
					}
				})
			} else {
				ui.Text(c, name).FontSize(14).FontWeight(600).MaxLines(1).Tooltip(name)
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, display.status).TextColor(t.TextMuted).FontSize(11).Role(ui.RoleStatus)
				if state.Phase == session.Connected {
					sep()
					ui.Text(c, state.Port.Name).Font("Consolas").FontSize(11).TextColor(t.TextMuted)
					if state.HasStats {
						sep()
						ui.Textf(c, "信道 %d", state.Stats.Channel).FontFeatures("tnum").FontSize(11).TextColor(t.TextMuted)
						sep()
						syncText := "等待同步"
						if state.Stats.Synced {
							syncText = "已同步"
						}
						ui.Text(c, syncText).FontSize(11).TextColor(t.TextMuted)
					}
				}
			})
		})
		ui.Row(c).AlignItems(ui.Center).Gap(2).Children(func() {
			if iconButton(c.Key("diag"), iconDiagnostics, "诊断", "桥接器诊断").Clicked() && s.OpenDiagnostics != nil {
				s.OpenDiagnostics()
			}
			if iconButton(c.Key("settings"), iconSettings, "设置", "设置").Clicked() {
				s.settingsOpen = true
				if s.resident != nil {
					s.resident.RefreshLogin()
				}
			}
			ui.Box(c).Width(2).AccessHidden(true)
			if state.Phase == session.Connected {
				if compactActionButton(c.Key("disconnect"), "断开", false, false).Clicked() {
					s.RequestDisconnect()
				}
			} else {
				action := "连接"
				if state.Phase == session.Busy || state.Phase == session.Failed {
					action = "重试"
				}
				disabled := state.Phase == session.Choosing || state.Phase == session.Connecting
				if compactActionButton(c.Key("connect"), action, true, disabled).Clicked() {
					s.controller.Connect()
				}
			}
		})
	})
}

// indicator draws the compact hardware LED bezel at 2x for crisp high-DPI rendering.
func (s *Screen) indicator(c *ui.Context, led ui.Color, lit bool) {
	t := c.Theme()
	p := uiPalette(t)
	ui.Box(c).Size(24, 24).AccessHidden(true).Draw(func(painter *ui.Painter, r ui.Rect) {
		s.ledBadge.Draw(painter, func(cp *ui.Painter) {
			cp.Fill(ui.Rect{X: 1, Y: 1, W: 46, H: 46}, p.SurfaceAlt, 12)
			cp.Stroke(ui.Rect{X: 1, Y: 1, W: 46, H: 46}, t.Border, 12, 2)
			if lit {
				halo := led.Mix(p.SurfaceAlt, 0.72)
				cp.Fill(ui.Rect{X: 11, Y: 11, W: 26, H: 26}, halo, 13)
			}
			cp.Fill(ui.Rect{X: 16, Y: 16, W: 16, H: 16}, led, 8)
		})
		painter.Image(s.ledBadge.Bitmap(), r, ui.Contain)
	})
}
