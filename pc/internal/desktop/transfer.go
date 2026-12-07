package desktop

import (
	"fmt"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo/style"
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

func transferProgress(a session.Transfer) float64 {
	if a.Total == 0 {
		return -1
	}
	progress := min(1, float64(a.Bytes)/float64(a.Total))
	if a.Direction == session.Receiving {
		return min(0.99, progress)
	}
	return progress
}

func requestTransfer(r *session.ReceiveRequest) session.Transfer {
	return session.Transfer{
		Generation: r.Generation, ID: r.ID, Direction: session.Receiving,
		Peer: r.Peer, Name: r.Name, FileCount: r.FileCount, Total: r.Total,
	}
}

func (s *Screen) transferBar() {
	active := ui.NewMemo(func() session.Transfer {
		view := s.state.Get()
		if a := view.Active; a != nil {
			return *a
		}
		if r := view.ReservedReceive; r != nil {
			transfer := requestTransfer(r)
			transfer.Stage = "已接受，等待传输"
			return transfer
		}
		return session.Transfer{}
	})
	value := ui.NewMemo(func() float64 { return transferProgress(active.Get()) })
	ui.Column().Style(style.Width(style.Fill), style.Padding(8, 12, 9, 12), style.Gap(5), style.Background(style.Palette.Surface),
		style.BorderWidth(0, 0, 1, 0), style.BorderColor(style.Palette.Border)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text(func() string {
				a := active.Get()
				if a.Direction == session.Sending {
					return "发送 → " + a.Peer.DisplayName()
				}
				return "接收 ← " + a.Peer.DisplayName()
			}).Style(style.Grow(1), style.MinWidth(0), style.MaxLines(1), style.FontSize(12), style.FontWeight(600), style.TextColor(style.Palette.Accent))
			ui.Text(func() string { return active.Get().Stage }).Style(style.TextColor(style.Palette.TextMuted), style.FontSize(11))
			ui.DynamicOn(func() uint64 { return active.Get().Generation }, func(generation uint64) {
				displayed := active.Peek()
				danger := style.Of(style.BorderColor(style.Palette.Danger), style.Background(controlPalette.DangerSoft), style.TextColor(style.Palette.Danger))
				ui.ButtonBase().Key(generation).Label("取消").Style(style.Height(22), style.Padding(0, 8), style.Align(style.Center),
					style.Justify(style.Center), style.Radius(4), style.BorderWidth(1), style.BorderColor(controlPalette.BorderStrong),
					style.TextColor(style.Palette.TextMuted), style.Hover(danger), style.Pressed(danger)).Children(func() {
					ui.Text("取消").Style(style.FontSize(11))
				}).OnClick(func() { s.controller.CancelTransfer(&displayed) })
			})
		})
		label := ui.NewMemo(func() string {
			a := active.Get()
			if a.Direction == session.Receiving {
				return receiveTitle(a.Name, a.FileCount)
			}
			if a.Name == "" && a.FileCount > 0 {
				return fmt.Sprintf("预计 %d 个文件", a.FileCount)
			}
			return a.Name
		})
		ui.Show(func() bool { return label.Get() != "" }, func() { ui.Text(label).Style(style.FontSize(12), style.MaxLines(1)).Tooltip(label) })
		ui.ProgressBar(value).Style(style.Width(style.Fill), style.Height(4), style.Radius(2), style.Background(controlPalette.SurfaceAlt), style.TextColor(style.Palette.Accent)).Label("传输进度")
		// Fixed-width byte cells keep the percentage and rate aligned as digits change.
		ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center), style.Font("Consolas"), style.FontSize(11)).Children(func() {
			cell := style.Of(style.Width(72), style.TextAlign(style.End))
			ui.Text(func() string { return formatBytes(active.Get().Bytes) }).Style(cell)
			ui.Show(func() bool { return active.Get().Total > 0 }, func() {
				ui.Text("/").Style(style.TextColor(style.Palette.TextMuted))
				ui.Text(func() string { return formatBytes(active.Get().Total) }).Style(cell)
				ui.Text(func() string { return fmt.Sprintf("%d%%", int(value.Get()*100+0.000001)) }).Style(style.Width(30), style.TextAlign(style.End))
			})
			ui.Text(func() string { return formatBytes(uint64(max(0, active.Get().Rate))) + "/s" }).Style(style.Grow(1), style.TextAlign(style.End))
		})
	})
}

func (s *Screen) RequestDisconnect() {
	s.confirmQuit.Set(false)
	s.settingsOpen.Set(false)
	if a := s.controller.Snapshot().Active; a != nil {
		s.confirmedTransfer = a
		s.confirmDisconnect.Set(true)
		return
	}
	s.controller.DisconnectIf(0)
}

func (s *Screen) disconnectDialog() {
	dialog := func(open *ui.Signal[bool], action, message string, quit bool) {
		ui.AlertDialog(open, "中止当前传输？", message, ui.AlertButton{Label: "继续传输"},
			ui.AlertButton{Label: action, Destructive: true, OnClick: func() { s.controller.CloseSession(s.confirmedTransfer, quit) }})
	}
	dialog(s.confirmDisconnect, "中止并断开", "当前传输进行中，确定中止并断开桥接器？", false)
	dialog(s.confirmQuit, "中止并退出", "当前传输进行中，确定中止并退出隔空投送？", true)
}
