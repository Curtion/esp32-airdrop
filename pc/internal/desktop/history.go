package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo/ui"
)

func (s *Screen) recentTransfers(c *ui.Context) {
	h := s.controller.History()
	t := c.Theme()
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(9, 12, 8, 12).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "最近传输").FontSize(12.5).FontWeight(600)
			countBadge(c, strconv.Itoa(len(h.Records)))
			ui.Spacer(c)
			if ghostButton(c.Key("clear-history"), "清空记录", len(h.Records) == 0).Clicked() {
				s.controller.ClearHistory()
			}
		})
		if h.Message != "" {
			ui.Text(c, h.Message).FontSize(12).Role(ui.RoleAlert).TextColor(t.Danger)
		}
		if len(h.Records) == 0 {
			ui.Box(c).FillWidth().Padding(14, 12).Background(t.Surface).Border(1, t.Border).Radius(6).Children(func() {
				ui.Text(c, "暂无传输记录").FontSize(12).TextColor(t.TextMuted)
			})
			return
		}
		// Render the rounded surface card inside the flex-fill Scroll viewport so
		// short lists hug the last row with zero trailing blank space while long
		// lists scroll smoothly within the remaining window height.
		ui.Scroll(c.Key("recent-transfers")).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Background(t.Surface).Border(1, t.Border).Radius(6).Clip().Children(func() {
				for i, record := range h.Records {
					s.historyRow(c.Key(record.ID), record, i > 0)
				}
			})
		})
	})
}

func (s *Screen) historyRow(c *ui.Context, record session.TransferRecord, divider bool) ui.Element {
	t := c.Theme()
	p := uiPalette(t)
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

	row := ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Padding(6, 10)
	if divider {
		row.BorderWidth(1, 0, 0, 0).BorderColor(t.Border)
	}
	if canAct {
		row.Focusable()
	}
	hovered := row.Hovered()
	showActions := canAct && (hovered || row.Focused() || row.FocusWithin())
	if hovered {
		row.Background(p.Hover)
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
		ui.Box(c).Size(20, 20).Center().Background(chipBG).Radius(4).AccessHidden(true).Children(func() {
			ui.Text(c, arrow).FontSize(11).FontWeight(700).TextColor(chipFG)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, name).FontSize(12.5).FontWeight(500).MaxLines(1).Tooltip(name)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, peer).Grow(1).MinWidth(0).MaxLines(1).TextColor(t.TextMuted).FontSize(11).Tooltip(peer)
				switch record.Status {
				case session.TransferFailed:
					reason := record.Detail
					if reason == "" {
						reason = record.Status.Label()
					}
					ui.Text(c, reason).FontSize(11).TextColor(t.Danger).MaxLines(1).Tooltip(reason)
				case session.TransferCancelled:
					ui.Text(c, record.Status.Label()).FontSize(11).TextColor(t.Warning)
				default:
					if record.Detail != "" {
						ui.Text(c, record.Detail).FontSize(11).TextColor(t.TextMuted).MaxLines(1)
					}
				}
			})
		})
		if showActions {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				openBtn := ui.ButtonBase(c.Key("open")).Label("打开文件").Tooltip("打开文件").
					Height(24).Padding(0, 8).Center().Radius(4).
					Background(t.Surface).Border(1, p.BorderStrong)
				openFG := t.Text
				if openBtn.Hovered() || openBtn.Pressed() {
					openBtn.BorderColor(t.Accent).Background(p.AccentSoft)
					openFG = t.Accent
				}
				openBtn.Children(func() {
					ui.Text(c, "打开").FontSize(11).TextColor(openFG)
				})
				if openBtn.Clicked() {
					s.openHistoryFile(record.Paths[0], false)
				}

				revealBtn := ui.ButtonBase(c.Key("reveal")).Label("在文件夹中显示").Tooltip("在文件夹中显示").
					Size(24, 24).Center().Radius(4).
					Background(t.Surface).Border(1, p.BorderStrong)
				revealFG := t.TextMuted
				if revealBtn.Hovered() || revealBtn.Pressed() {
					revealBtn.BorderColor(t.Accent).Background(p.AccentSoft)
					revealFG = t.Accent
				}
				revealBtn.Children(func() {
					ui.Icon(c, iconFolder).Size(12, 12).TextColor(revealFG)
				})
				if revealBtn.Clicked() {
					s.openHistoryFile(record.Paths[0], true)
				}
			})
		} else {
			ui.Column(c).AlignItems(ui.End).Gap(1).Children(func() {
				ui.Text(c, formatBytes(record.Total)).Font("Consolas").FontSize(11.5).TextColor(t.Text)
				ui.Text(c, completed.Format("01-02 15:04")).Font("Consolas").FontSize(11).TextColor(t.TextMuted).
					Tooltip(completed.Format("2006-01-02 15:04:05"))
			})
		}
	})
	return row
}

func (s *Screen) openHistoryFile(path string, reveal bool) {
	info, err := os.Stat(path)
	switch {
	case os.IsNotExist(err), err == nil && !info.Mode().IsRegular():
		s.notice = "文件已被移动或删除：" + filepath.Base(path)
	case err != nil:
		s.notice = "无法访问文件：" + err.Error()
	case s.Files == nil:
		s.notice = "无法访问桌面文件管理器"
	case reveal:
		s.Files.RevealPath(path)
	default:
		if err := s.Files.OpenPath(path); err != nil {
			s.notice = "无法打开文件：" + err.Error()
		}
	}
}
