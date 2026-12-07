package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	st "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (s *Screen) recentTransfers(history func() session.History) {
	t := st.Palette
	count := ui.NewMemo(func() int { return len(history().Records) })
	ui.Column().Style(st.Width(st.Fill), st.Grow(1), st.MinHeight(0), st.Padding(9, 12, 8, 12), st.Gap(6)).Children(func() {
		ui.Row().Style(st.Width(st.Fill), st.Gap(6), st.Align(st.Center)).Children(func() {
			ui.Text("最近传输").Style(st.FontSize(12.5), st.FontWeight(600))
			countBadge(func() string { return strconv.Itoa(count.Get()) })
			ui.Spacer()
			ghostButton("清空记录").Key("clear-history").Disabled(func() bool { return count.Get() == 0 }).OnClick(s.controller.ClearHistory)
		})
		ui.Show(func() bool { return history().Message != "" }, func() {
			ui.Text(func() string { return history().Message }).Style(st.FontSize(12), st.TextColor(t.Danger)).Role(ui.RoleAlert)
		})
		ui.Show(func() bool { return count.Get() == 0 }, func() {
			ui.Box().Style(st.Width(st.Fill), st.Padding(14, 12), st.Background(t.Surface), st.BorderWidth(1), st.BorderColor(t.Border), st.Radius(6)).Children(func() {
				ui.Text("暂无传输记录").Style(st.FontSize(12), st.TextColor(t.TextMuted))
			})
		}, func() {
			// The viewport takes the remaining height; the card inside hugs its last row.
			ui.ScrollView().Key("recent-transfers").Style(st.Width(st.Fill), st.Grow(1), st.MinHeight(0)).Children(func() {
				ui.Column().Style(st.Width(st.Fill), st.Background(t.Surface), st.BorderWidth(1), st.BorderColor(t.Border), st.Radius(6), st.Overflow(st.Clip)).Children(func() {
					records := func() []session.TransferRecord { return history().Records }
					ui.For(records, func(record session.TransferRecord) string { return record.ID }, func(record session.TransferRecord) {
						s.historyRow(record, func() bool {
							rows := records()
							return len(rows) != 0 && rows[0].ID != record.ID
						})
					})
				})
			})
		})
	})
}

func (s *Screen) historyRow(record session.TransferRecord, divider func() bool) {
	t, p := st.Palette, controlPalette
	name := record.Name
	if name == "" {
		name = "接收的文件"
	}
	if record.FileCount > 1 {
		name = fmt.Sprintf("%s 等 %d 个文件", name, record.FileCount)
	}
	arrow, peer := "↓", "来自 "+record.Peer.DisplayName()
	if record.Direction == session.Sending {
		arrow, peer = "↑", "发往 "+record.Peer.DisplayName()
	}
	canAct := record.Status == session.TransferSucceeded && len(record.Paths) > 0
	row := ui.Row().Style(st.Width(st.Fill), st.Align(st.Center), st.Gap(8), st.Padding(6, 10),
		st.When(divider, st.BorderWidth(1, 0, 0, 0), st.BorderColor(t.Border)), st.Hover(st.Background(p.Hover)))
	hovered := ui.NewSignal(false)
	if canAct {
		row.Focusable().OnHover(hovered.Set)
	}

	chipBG, chipFG := p.AccentSoft, t.Accent
	switch {
	case record.Status == session.TransferFailed:
		chipBG, chipFG = p.DangerSoft, t.Danger
	case record.Status == session.TransferCancelled:
		chipBG, chipFG = p.SurfaceAlt, t.TextMuted
	case record.Direction == session.Receiving:
		chipBG, chipFG = p.SuccessSoft, t.Success
	}
	completed := record.Completed.Local()
	row.Children(func() {
		ui.Box().Style(st.Width(20), st.Height(20), st.Align(st.Center), st.Justify(st.Center), st.Background(chipBG), st.Radius(4)).AccessHidden(true).Children(func() {
			ui.Text(arrow).Style(st.FontSize(11), st.FontWeight(700), st.TextColor(chipFG))
		})
		ui.Column().Style(st.Grow(1), st.MinWidth(0), st.Gap(1)).Children(func() {
			ui.Text(name).Style(st.FontSize(12.5), st.FontWeight(500), st.MaxLines(1)).Tooltip(name)
			ui.Row().Style(st.Width(st.Fill), st.Align(st.Center), st.Gap(6)).Children(func() {
				ui.Text(peer).Style(st.Grow(1), st.MinWidth(0), st.MaxLines(1), st.TextColor(t.TextMuted), st.FontSize(11)).Tooltip(peer)
				switch record.Status {
				case session.TransferFailed:
					reason := record.Detail
					if reason == "" {
						reason = record.Status.Label()
					}
					ui.Text(reason).Style(st.FontSize(11), st.TextColor(t.Danger), st.MaxLines(1)).Tooltip(reason)
				case session.TransferCancelled:
					ui.Text(record.Status.Label()).Style(st.FontSize(11), st.TextColor(t.Warning))
				default:
					if record.Detail != "" {
						ui.Text(record.Detail).Style(st.FontSize(11), st.TextColor(t.TextMuted), st.MaxLines(1)).Tooltip(record.Detail)
					}
				}
			})
		})
		summary := func() {
			ui.Column().Style(st.Align(st.End), st.Gap(1)).Children(func() {
				ui.Text(formatBytes(record.Total)).Style(st.Font("Consolas"), st.FontSize(11.5), st.TextColor(t.Text))
				ui.Text(completed.Format("01-02 15:04")).Style(st.Font("Consolas"), st.FontSize(11), st.TextColor(t.TextMuted)).Tooltip(completed.Format("2006-01-02 15:04:05"))
			})
		}
		if !canAct {
			summary()
			return
		}
		ui.Show(func() bool { return hovered.Get() || row.FocusWithin() }, func() {
			ui.Row().Style(st.Gap(4), st.Align(st.Center)).Children(func() {
				highlight := st.Of(st.BorderColor(t.Accent), st.Background(p.AccentSoft), st.TextColor(t.Accent))
				button := st.Of(st.Height(24), st.Align(st.Center), st.Justify(st.Center), st.Radius(4), st.Background(t.Surface),
					st.BorderWidth(1), st.BorderColor(p.BorderStrong), st.Hover(highlight), st.Pressed(highlight))
				ui.ButtonBase().Key("open").Label("打开文件").Tooltip("打开文件").Style(st.TextColor(t.Text), button, st.Padding(0, 8)).
					OnClick(func() { s.openHistoryFile(record.Paths[0], false) }).Children(func() { ui.Text("打开").Style(st.FontSize(11)) })
				ui.ButtonBase().Key("reveal").Label("在文件夹中显示").Tooltip("在文件夹中显示").Style(st.TextColor(t.TextMuted), button, st.Width(24)).
					OnClick(func() { s.openHistoryFile(record.Paths[0], true) }).Children(func() { ui.Icon(iconFolder).Style(st.Width(12), st.Height(12)) })
			})
		}, summary)
	})
}

func (s *Screen) openHistoryFile(path string, reveal bool) {
	info, err := os.Stat(path)
	switch {
	case os.IsNotExist(err), err == nil && !info.Mode().IsRegular():
		s.setNotice("文件已被移动或删除：" + filepath.Base(path))
	case err != nil:
		s.setNotice("无法访问文件：" + err.Error())
	case s.Files == nil:
		s.setNotice("无法访问桌面文件管理器")
	case reveal:
		s.Files.RevealPath(path)
	default:
		if err := s.Files.OpenPath(path); err != nil {
			s.setNotice("无法打开文件：" + err.Error())
		}
	}
}
