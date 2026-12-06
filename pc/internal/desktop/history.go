package desktop

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo/ui"
)

func (s *Screen) recentTransfers(c *ui.Context) {
	h := s.controller.History()
	t := c.Theme()
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Text(c, "最近传输").FontSize(16).FontWeight(600).Grow(1)
		if ui.Button(c, "清空记录").Disabled(len(h.Records) == 0).Clicked() {
			s.controller.ClearHistory()
		}
	})
	if h.Message != "" {
		ui.Text(c, h.Message).Role(ui.RoleAlert).TextColor(t.Danger)
	}
	if len(h.Records) == 0 {
		ui.Text(c, "暂无传输记录").FillWidth().Padding(12).TextColor(t.TextMuted)
		return
	}
	if len(h.Records) == 1 {
		s.historyRow(c.Key(h.Records[0].ID), h.Records[0]).Background(t.Surface).Border(1, t.Border)
		return
	}
	s.historyList.Key = func(i int) any { return h.Records[i].ID }
	ui.List(c.Key("recent-transfers"), &s.historyList, len(h.Records), func(i int) {
		row := s.historyRow(c.Key(h.Records[i].ID), h.Records[i])
		if i > 0 {
			row.BorderWidth(1, 0, 0, 0).BorderColor(t.Border)
		}
	}).Height(float32(min(len(h.Records)*96, 270))).FillWidth().Background(t.Surface).Border(1, t.Border)
}

func (s *Screen) historyRow(c *ui.Context, record session.TransferRecord) ui.Element {
	t := c.Theme()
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
	return ui.Row(c).FillWidth().Gap(8).Padding(8, 12).Children(func() {
		ui.Text(c, arrow).FontSize(16).Width(16).TextColor(t.Accent)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, name).Grow(1).MinWidth(0).FontWeight(600).MaxLines(1).Tooltip(name)
				ui.Text(c, formatBytes(record.Total)).Font("Consolas").FontSize(12)
			})
			completed := record.Completed.Local()
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, peer).Grow(1).MinWidth(0).MaxLines(1).TextColor(t.TextMuted).FontSize(12).Tooltip(peer)
				ui.Text(c, record.Status.Label()).FontSize(12).TextColor(t.TextMuted)
				ui.Text(c, completed.Format("01-02 15:04")).Font("Consolas").FontSize(12).TextColor(t.TextMuted).Tooltip(completed.Format("2006-01-02 15:04:05"))
			})
			if record.Detail != "" {
				ui.Text(c, record.Detail).FontSize(12).TextColor(t.TextMuted)
			}
			if record.Status == session.TransferSucceeded && len(record.Paths) > 0 {
				ui.Row(c).Gap(6).Children(func() {
					if ui.Button(c, "打开文件").Padding(2, 6).Clicked() {
						s.openHistoryFile(record.Paths[0], false)
					}
					if ui.Button(c, "在文件夹中显示").Padding(2, 6).Clicked() {
						s.openHistoryFile(record.Paths[0], true)
					}
				})
			}
		})
	})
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
