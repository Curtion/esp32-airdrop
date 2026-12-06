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
	historyList       ui.ListState
	settingsOpen      bool
	notice            string
	dismissedOutcome  time.Time
	confirmDisconnect bool
	confirmedTransfer *session.Transfer
	controller        *session.Controller
	light, dark       *ui.Theme
	panel             *ui.Canvas
	seenHighlightSeq  uint64
	pendingFlash      map[[6]byte]bool
	seenRefreshErrSeq uint64
	refreshToastOpen  bool
	lastPeerCount     int
}

func New(controller *session.Controller) *Screen {
	return &Screen{controller: controller, light: hardwareTheme(false), dark: hardwareTheme(true), panel: ui.NewCanvas(96, 96)}
}

func (s *Screen) View(c *ui.Context) {
	state := s.controller.Snapshot()
	theme := selectTheme(c, state.Theme, s.light, s.dark)
	c.SetTheme(theme)
	s.syncRefreshToast(c, state)
	display := describe(state, theme)
	if state.Active != nil {
		display.status, display.led = "传输中", theme.Warning
	}
	ui.Column(c).Fill().Children(func() {
		s.header(c, state, display)
		notice := s.notice
		if notice == "" && state.Phase == session.Connected {
			notice = state.Message
		}
		if out := state.LastOutcome; notice == "" && state.Active == nil && out != nil && out.Status == session.TransferFailed && !out.Completed.Equal(s.dismissedOutcome) {
			notice = out.Detail
		}
		if notice != "" {
			ui.Row(c).FillWidth().Padding(6, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, notice).Grow(1).Role(ui.RoleAlert)
				if ui.Button(c, "收起").Clicked() {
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
		ui.Scroll(c).Grow(1).FillWidth().Children(func() {
			ui.Column(c).FillWidth().Padding(24, 20).Gap(12).Children(func() {
				if state.Phase == session.Connected {
					s.nearby(c, state)
				} else {
					ui.Text(c, display.heading).FontSize(16).FontWeight(600)
					ui.Text(c, display.hint).TextColor(theme.TextMuted)
					if state.Phase == session.Choosing {
						for _, b := range state.Bridges {
							if ui.Button(c.Key(b.Port.Name), bridgeLabel(b)).AlignSelf(ui.Start).Clicked() {
								s.controller.Select(b.Port)
							}
						}
					}
				}
				s.recentTransfers(c)
			})
		})
		s.directoryBar(c, state.SaveDir)
	})
	s.disconnectDialog(c)
	s.settingsDialog(c, state)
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
	name := state.Info.Name
	if name == "" {
		name = "桥接器"
	}
	width, _ := c.Size()
	padding, gap := float32(20), float32(12)
	if width < 420 {
		padding, gap = 16, 6
	}
	button := func(label string) ui.Element {
		b := ui.Button(c, label)
		if width < 420 {
			b.Padding(6, 7)
		}
		return b
	}
	ui.Column(c).FillWidth().Padding(16, padding).Gap(12).Background(t.Surface).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(gap).Children(func() {
			s.indicator(c, display.led)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				if state.Phase == session.Connected && len(state.Bridges) > 1 {
					ui.MenuButton(c.Key("bridge-selector"), name, func(m *ui.Menu) {
						for _, b := range state.Bridges {
							if m.Item(bridgeLabel(b)).Radio(b.Port == state.Port).Chosen() {
								s.controller.Select(b.Port)
							}
						}
					}).Label("切换桥接器").Disabled(state.Active != nil).AlignSelf(ui.Start)
				} else {
					ui.Text(c, name).FontSize(16).FontWeight(600).MaxLines(1).Tooltip(name)
				}
				ui.Text(c, display.status).TextColor(t.TextMuted).FontSize(12).Role(ui.RoleStatus)
			})
			if button("诊断").Clicked() && s.OpenDiagnostics != nil {
				s.OpenDiagnostics()
			}
			if button("设置").Clicked() {
				s.settingsOpen = true
				if s.resident != nil {
					s.resident.RefreshLogin()
				}
			}
			if state.Phase == session.Connected {
				if button("断开").Clicked() {
					s.RequestDisconnect()
				}
			} else {
				action := "连接"
				if state.Phase == session.Busy || state.Phase == session.Failed {
					action = "重试"
				}
				if button(action).Disabled(state.Phase == session.Choosing || state.Phase == session.Connecting).Clicked() {
					s.controller.Connect()
				}
			}
		})
		if state.Phase == session.Connected {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(12).Children(func() {
				ui.Text(c, state.Port.Name).Font("Consolas").TextColor(t.TextMuted)
				if state.HasStats {
					ui.Textf(c, "信道 %d", state.Stats.Channel).FontFeatures("tnum").FontSize(12)
					syncText := "等待同步"
					if state.Stats.Synced {
						syncText = "已同步"
					}
					ui.Text(c, syncText).FontSize(12).TextColor(t.TextMuted)
				}
			})
		}
	})
}

// The small board is drawn at twice its layout size for high-DPI displays.
// Its physical indicator follows the session status; adjacent text names it.
func (s *Screen) indicator(c *ui.Context, led ui.Color) {
	t := c.Theme()
	ui.Box(c).Size(48, 48).AccessHidden(true).Draw(func(p *ui.Painter, r ui.Rect) {
		s.panel.Draw(p, func(cp *ui.Painter) {
			cp.Fill(ui.Rect{X: 1, Y: 1, W: 94, H: 94}, t.Background, 10)
			cp.Stroke(ui.Rect{X: 1, Y: 1, W: 94, H: 94}, t.Border, 10, 2)
			cp.Stroke(ui.Rect{X: 22, Y: 18, W: 52, H: 59}, t.TextMuted, 6, 2.6)
			cp.Stroke(ui.Rect{X: 37, Y: 71, W: 22, H: 10}, t.TextMuted, 2, 2.6)
			cp.Fill(ui.Rect{X: 32, Y: 31, W: 18, H: 18}, t.Border, 2)
			cp.Fill(ui.Rect{X: 55, Y: 31, W: 10, H: 10}, led, 5)
			for i := 0; i < 4; i++ {
				x := float32(32 + i*9)
				cp.Line(x, 58, x, 63, 2, t.TextMuted)
			}
		})
		p.Image(s.panel.Bitmap(), r, ui.Contain)
	})
}
