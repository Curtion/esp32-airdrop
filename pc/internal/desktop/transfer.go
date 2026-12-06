package desktop

import (
	"fmt"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo/ui"
)

func formatBytes(n uint64) string {
	const kib = 1024
	switch {
	case n >= kib*kib*kib:
		return fmt.Sprintf("%.2f GiB", float64(n)/(kib*kib*kib))
	case n >= kib*kib:
		return fmt.Sprintf("%.2f MiB", float64(n)/(kib*kib))
	case n >= kib:
		return fmt.Sprintf("%.1f KiB", float64(n)/kib)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func (s *Screen) transferBar(c *ui.Context, a *session.Transfer) {
	t := c.Theme()
	p := uiPalette(t)
	direction := "接收 ← "
	if a.Direction == session.Sending {
		direction = "发送 → "
	}
	ui.Column(c).FillWidth().Padding(8, 12, 9, 12).Gap(5).
		Background(t.Surface).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Text(c, direction+a.Peer.DisplayName()).Grow(1).MinWidth(0).MaxLines(1).FontSize(12).FontWeight(600).TextColor(t.Accent)
			ui.Text(c, a.Stage).TextColor(t.TextMuted).FontSize(11)
			cancelBtn := ui.ButtonBase(c.Key(a.Generation)).Label("取消").Height(22).Padding(0, 8).Center().Radius(4).
				Border(1, p.BorderStrong)
			cancelFG := t.TextMuted
			if cancelBtn.Hovered() || cancelBtn.Pressed() {
				cancelBtn.BorderColor(t.Danger).Background(p.DangerSoft)
				cancelFG = t.Danger
			}
			cancelBtn.Children(func() {
				ui.Text(c, "取消").FontSize(11).TextColor(cancelFG)
			})
			if cancelBtn.Clicked() {
				s.controller.CancelTransfer(a)
			}
		})
		label := a.Name
		if label == "" && a.FileCount > 0 {
			label = fmt.Sprintf("预计 %d 个文件", a.FileCount)
		}
		if label != "" {
			ui.Text(c, label).FontSize(12).MaxLines(1).Tooltip(label)
		}
		value := -1.0
		if a.Total > 0 {
			value = min(1, float64(a.Bytes)/float64(a.Total))
			if a.Direction == session.Receiving {
				value = min(0.99, value)
			}
		}
		ui.Progress(c, value).FillWidth().Height(4).Radius(2).Background(p.SurfaceAlt).TextColor(t.Accent).Label("传输进度")
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			// Fixed-width cells hold up to "1024.00 MiB" at 11 DIP Consolas so
			// growing digits expand leftward and keep percent/rate steady.
			ui.Text(c, formatBytes(a.Bytes)).Width(72).Font("Consolas").FontSize(11).TextAlign(ui.End)
			if a.Total > 0 {
				ui.Text(c, "/").Font("Consolas").FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, formatBytes(a.Total)).Width(72).Font("Consolas").FontSize(11).TextAlign(ui.End)
				ui.Textf(c, "%d%%", int(value*100+0.000001)).Width(30).Font("Consolas").FontSize(11).TextAlign(ui.End)
			}
			ui.Text(c, formatBytes(uint64(max(0, a.Rate)))+"/s").Grow(1).Font("Consolas").FontSize(11).TextAlign(ui.End)
		})
	})
}

func (s *Screen) RequestDisconnect() {
	s.confirmQuit = false
	s.settingsOpen = false
	if a := s.controller.Snapshot().Active; a != nil {
		s.confirmDisconnect = true
		s.confirmedTransfer = a
		return
	}
	s.controller.DisconnectIf(0)
}

func (s *Screen) disconnectDialog(c *ui.Context) {
	action, message := "中止并断开", "当前传输进行中，确定中止并断开桥接器？"
	if s.confirmQuit {
		action, message = "中止并退出", "当前传输进行中，确定中止并退出隔空投送？"
	}
	if ui.AlertDialogWith(c, &s.confirmDisconnect, "中止当前传输？", message,
		ui.AlertButton{Label: "继续传输"}, ui.AlertButton{Label: action, Destructive: true}) == 1 {
		s.controller.CloseSession(s.confirmedTransfer, s.confirmQuit)
	}
}
