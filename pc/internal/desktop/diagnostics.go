package desktop

import (
	"fmt"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

// Diagnostics displays the current session in its own window.
type Diagnostics struct {
	controller  *session.Controller
	copyText    func(string) error
	saveLog     func() (string, error)
	light, dark *ui.Theme
	filter      int // -1 shows every module
	list        ui.ListState
	feedback    string
}

func NewDiagnostics(controller *session.Controller, copyText func(string) error, saveLog func() (string, error)) *Diagnostics {
	return &Diagnostics{
		controller: controller, copyText: copyText, saveLog: saveLog,
		light: hardwareTheme(false), dark: hardwareTheme(true),
		filter: -1, list: ui.ListState{FollowEnd: true},
	}
}

func (d *Diagnostics) View(c *ui.Context) {
	s := d.controller.Snapshot()
	t := selectTheme(c, s.Theme, d.light, d.dark)
	c.SetTheme(t)
	ui.Column(c).Fill().Background(t.Background).Children(func() {
		d.header(c, s)
		if s.Phase == session.Connected {
			if s.HasStats {
				diagnosticMetrics(c, s.Stats)
			} else if s.StatsMessage == "" {
				ui.Text(c, "正在读取快照…").Padding(12, 16).TextColor(t.TextMuted)
			}
		}
		if s.StatsMessage != "" {
			ui.Text(c, s.StatsMessage).Padding(4, 16).Role(ui.RoleStatus)
		}
		d.logSection(c, s)
	})
}

func (d *Diagnostics) header(c *ui.Context, s session.Snapshot) {
	t := c.Theme()
	connected := s.Phase == session.Connected
	ui.Row(c).FillWidth().Gap(12).Padding(12, 16).AlignItems(ui.Center).Background(t.Surface).BorderColor(t.Border).BorderWidth(0, 0, 1, 0).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			if !connected {
				ui.Text(c, "桥接器已断开").FontSize(16).FontWeight(600)
				ui.Text(c, "建立会话后将自动刷新快照").TextColor(t.TextMuted)
				return
			}
			ui.Text(c, s.Info.Name).MaxLines(1).FontSize(16).FontWeight(600)
			firmware := s.Info.Firmware
			if firmware == "" {
				firmware = "未知"
			}
			ui.Row(c).Gap(8).Children(func() {
				ui.Text(c, s.Port.Name).Font("Consolas")
				ui.Text(c, "固件版本").TextColor(t.TextMuted)
				ui.Text(c, firmware).MinWidth(0).Shrink(1).MaxLines(1).Font("Consolas")
				ui.Text(c, "AWDL MAC").TextColor(t.TextMuted)
				ui.Text(c, net.HardwareAddr(s.Info.MAC[:]).String()).Font("Consolas")
			})
		})
		if ui.Button(c, "刷新快照").Disabled(!connected).Clicked() {
			d.controller.RefreshStats()
		}
	})
}

func diagnosticMetrics(c *ui.Context, s wire.Statistics) {
	t := c.Theme()
	temp := "不可用"
	if s.DieTempCX10 != -32768 {
		temp = fmt.Sprintf("%.1f °C", float64(s.DieTempCX10)/10)
	}
	syncState := "未同步"
	if s.Synced {
		syncState = "已同步"
	}
	transfer := "未知"
	if s.ActiveTransfer <= 2 {
		transfer = [...]string{"空闲", "接收中", "发送中"}[s.ActiveTransfer]
	}
	seconds := s.UptimeMS / 1000
	metrics := [][2]string{
		{"运行时长", fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)},
		{"芯片温度", temp},
		{"内部 RAM 空闲", diagnosticMemory(s.FreeInternalHeap)},
		{"内部 RAM 低水位", diagnosticMemory(s.MinInternalHeap)},
		{"PSRAM 空闲", diagnosticMemory(s.FreePSRAM)},
		{"AWDL 信道 / 同步", fmt.Sprintf("%d · %s", s.Channel, syncState)},
		{"可见苹果设备", strconv.Itoa(int(s.PeerCount))},
		{"活动传输", transfer},
		{"单播 ACK 成功 / 失败", fmt.Sprintf("%d / %d", s.UcastOK, s.UcastFail)},
		{"日志丢弃", strconv.FormatUint(uint64(s.LogDropped), 10)},
		{"USB CRC 错误", strconv.FormatUint(uint64(s.USBCRCErrors), 10)},
	}
	ui.Column(c).FillWidth().Padding(10, 16).Gap(6).Children(func() {
		for start := 0; start < len(metrics); start += 4 {
			ui.Row(c).FillWidth().Children(func() {
				for _, m := range metrics[start:min(start+4, len(metrics))] {
					ui.Column(c).WidthPercent(25).Gap(2).Children(func() {
						ui.Text(c, m[0]).FontSize(12).TextColor(t.TextMuted)
						ui.Text(c, m[1]).Font("Consolas").FontSize(14)
					})
				}
			})
		}
	})
}

func diagnosticMemory(n uint32) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
}

func (d *Diagnostics) logSection(c *ui.Context, s session.Snapshot) {
	t := c.Theme()
	logs := d.controller.Logs()
	if d.filter >= 0 {
		logs = slices.DeleteFunc(logs, func(entry wire.LogEntry) bool { return int(entry.Module) != d.filter })
	}
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(10, 16).Gap(8).Background(t.Surface).BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, "实时日志").FontSize(16).FontWeight(600).Grow(1)
			title := "日志级别 · " + s.LogLevel.String()
			if s.Phase != session.Connected {
				title = "日志级别"
			}
			ui.MenuButton(c.Key("diagnostic-level"), title, func(m *ui.Menu) {
				for level := wire.LevelOff; level <= wire.LevelDebug; level++ {
					if m.Item(level.String()).Radio(level == s.LogLevel).Chosen() {
						d.controller.SetLogLevel(level)
					}
				}
			}).Label("日志级别").Disabled(s.Phase != session.Connected || s.LevelPending)
			scrollLabel := "恢复滚底"
			if d.list.FollowEnd {
				scrollLabel = "暂停滚底"
			}
			if ui.Button(c, scrollLabel).Clicked() {
				d.list.FollowEnd = !d.list.FollowEnd
				if d.list.FollowEnd {
					d.list.ScrollToEnd()
				} else {
					d.list.HoldPlace()
				}
			}
			if ui.Button(c, "复制").Disabled(len(logs) == 0 || d.copyText == nil).Clicked() {
				if err := d.copyText(logText(logs)); err != nil {
					d.feedback = "复制日志失败：" + err.Error()
				} else {
					d.feedback = fmt.Sprintf("已复制 %d 条日志", len(logs))
				}
			}
			if ui.Button(c, "导出").Disabled(len(logs) == 0 || d.saveLog == nil).Clicked() {
				d.export(logs)
			}
		})
		if s.LevelPending {
			ui.Text(c, "正在调整日志级别…").TextColor(t.TextMuted).Role(ui.RoleStatus)
		}
		if s.DiagnosticMessage != "" {
			ui.Text(c, s.DiagnosticMessage).Role(ui.RoleStatus)
		}
		ui.Row(c).Gap(4).FillWidth().Children(func() {
			for i := -1; i < 6; i++ {
				label := "全部"
				if i >= 0 {
					label = wire.LogModule(i).String()
				}
				b := ui.Button(c.Key(label), label).Label("筛选 "+label).Radius(12).Padding(3, 10).AccessSelected(i == d.filter)
				if i == d.filter {
					b.Background(t.Accent.Mix(t.Surface, 0.88)).Border(1, t.Accent).TextColor(t.Accent)
				}
				if b.Clicked() {
					d.filter = i
					d.feedback = ""
					if d.list.FollowEnd {
						d.list.ScrollToEnd()
					}
				}
			}
		})
		if d.feedback != "" {
			ui.Text(c, d.feedback).FontSize(12).TextColor(t.TextMuted).Role(ui.RoleStatus)
		}
		if len(logs) == 0 {
			ui.Text(c, "暂无日志").TextColor(t.TextMuted)
			return
		}
		d.list.Key = func(i int) any { return logs[i].Sequence }
		ui.List(c.Key("diagnostic-logs"), &d.list, len(logs), func(i int) {
			entry := logs[i]
			ui.Row(c).FillWidth().Gap(10).Padding(2, 4).Children(func() {
				ui.Text(c, logTime(entry.UptimeMS)).Font("Consolas").TextColor(t.TextMuted)
				levelColor := t.Text
				switch entry.Level {
				case wire.LevelError:
					levelColor = t.Danger.Mix(t.Text, 0.35)
				case wire.LevelWarn:
					levelColor = t.Warning.Mix(t.Text, 0.35)
				case wire.LevelDebug:
					levelColor = t.TextMuted
				}
				ui.Text(c, entry.Level.String()).Width(44).Font("Consolas").TextColor(levelColor)
				ui.Text(c, entry.Module.String()).Width(52).Font("Consolas").TextColor(t.TextMuted)
				ui.Text(c, entry.Text).Grow(1).MinWidth(0).Font("Consolas")
			})
		}).Grow(1).MinHeight(0).FillWidth().Border(1, t.Border)
	})
}

func logTime(ms uint32) string {
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
}

func logText(logs []wire.LogEntry) string {
	var b strings.Builder
	for _, entry := range logs {
		fmt.Fprintf(&b, "%s %s %s %s\n", logTime(entry.UptimeMS), entry.Level, entry.Module, entry.Text)
	}
	return b.String()
}

func (d *Diagnostics) export(logs []wire.LogEntry) {
	path, err := d.saveLog()
	if err == nil && path == "" {
		return
	}
	if err == nil {
		err = os.WriteFile(path, []byte(logText(logs)), 0600)
	}
	if err != nil {
		d.feedback = "导出日志失败：" + err.Error()
		return
	}
	d.feedback = fmt.Sprintf("已导出 %d 条日志", len(logs))
}
