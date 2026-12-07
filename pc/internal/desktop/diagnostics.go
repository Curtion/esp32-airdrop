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
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Diagnostics displays the current session in its own window.
type Diagnostics struct {
	controller *session.Controller
	copyText   func(string) error
	saveLog    func() (string, error)
	state      *ui.Signal[diagnosticSnapshot]
	logs       *ui.Signal[[]wire.LogEntry]
}

type diagnosticSnapshot struct {
	connected         bool
	port, theme       string
	info              wire.Capabilities
	hasStats          bool
	stats             wire.Statistics
	level             wire.LogLevel
	levelPending      bool
	statsMessage      string
	diagnosticMessage string
}

func diagnosticState(snapshot session.Snapshot) diagnosticSnapshot {
	return diagnosticSnapshot{
		connected: snapshot.Phase == session.Connected, port: snapshot.Port.Name,
		theme: snapshot.Theme, info: snapshot.Info, hasStats: snapshot.HasStats, stats: snapshot.Stats,
		level: snapshot.LogLevel, levelPending: snapshot.LevelPending,
		statsMessage: snapshot.StatsMessage, diagnosticMessage: snapshot.DiagnosticMessage,
	}
}

func NewDiagnostics(controller *session.Controller, copyText func(string) error, saveLog func() (string, error)) *Diagnostics {
	return &Diagnostics{
		controller: controller, copyText: copyText, saveLog: saveLog,
		state: ui.NewSignal(diagnosticState(controller.Snapshot())),
		logs:  ui.NewSignalFunc(controller.Logs(), slices.Equal[[]wire.LogEntry]),
	}
}

// Sync publishes the latest bridge state and log buffer on the window's UI thread.
func (d *Diagnostics) Sync() {
	d.state.Set(diagnosticState(d.controller.Snapshot()))
	d.logs.Set(d.controller.Logs())
}

func (d *Diagnostics) View() {
	c := ui.Current()
	light, dark := hardwareTheme(false), hardwareTheme(true)
	ui.Watch(func() string { return d.state.Get().theme }, func(mode, _ string) {
		applyTheme(c, mode, light, dark)
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Children(func() {
		d.header()
		ui.Show(func() bool {
			state := d.state.Get()
			return state.connected && state.hasStats
		}, func() {
			d.metrics()
		})
		ui.Show(func() bool {
			state := d.state.Get()
			return state.connected && !state.hasStats && state.statsMessage == ""
		}, func() {
			ui.Text("正在读取快照…").Style(s.Padding(12, 16), s.TextColor(s.Palette.TextMuted))
		})
		ui.Show(func() bool { return d.state.Get().statsMessage != "" }, func() {
			ui.Text(func() string { return d.state.Get().statsMessage }).Style(s.Padding(4, 16)).Role(ui.RoleStatus)
		})
		d.logSection(c, s.LightDark(light.Accent.Mix(light.Surface, 0.88), dark.Accent.Mix(dark.Surface, 0.88)))
	})
}

func (d *Diagnostics) header() {
	connected := func() bool { return d.state.Get().connected }
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Padding(12, 16), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
			ui.Show(connected, func() {
				ui.Text(func() string { return d.state.Get().info.Name }).Style(s.MaxLines(1), s.FontSize(16), s.FontWeight(600))
				ui.Row().Style(s.Gap(8)).Children(func() {
					ui.Text(func() string { return d.state.Get().port }).Style(s.Font("Consolas"))
					ui.Text("固件版本").Style(s.TextColor(s.Palette.TextMuted))
					ui.Text(func() string {
						if v := d.state.Get().info.Firmware; v != "" {
							return v
						}
						return "未知"
					}).Style(s.MinWidth(0), s.Shrink(1), s.MaxLines(1), s.Font("Consolas"))
					ui.Text("AWDL MAC").Style(s.TextColor(s.Palette.TextMuted))
					ui.Text(func() string {
						mac := d.state.Get().info.MAC
						return net.HardwareAddr(mac[:]).String()
					}).Style(s.Font("Consolas"))
				})
			}, func() {
				ui.Text("桥接器已断开").Style(s.FontSize(16), s.FontWeight(600))
				ui.Text("建立会话后将自动刷新快照").Style(s.TextColor(s.Palette.TextMuted))
			})
		})
		ui.Button("刷新快照").Disabled(func() bool { return !connected() }).OnClick(d.controller.RefreshStats)
	})
}

func (d *Diagnostics) metrics() {
	metrics := ui.NewMemo(func() [11][2]string { return diagnosticMetrics(d.state.Get().stats) })
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 16), s.Gap(6)).Children(func() {
		for start := 0; start < 11; start += 4 {
			ui.Row().Style(s.Width(s.Fill)).Children(func() {
				for i := start; i < min(start+4, 11); i++ {
					ui.Column().Style(s.Width(s.Percent(25)), s.Gap(2)).Children(func() {
						ui.Text(metrics.Peek()[i][0]).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
						ui.Text(func() string { return metrics.Get()[i][1] }).Style(s.Font("Consolas"), s.FontSize(14))
					})
				}
			})
		}
	})
}

func diagnosticMetrics(stats wire.Statistics) [11][2]string {
	temp := "不可用"
	if stats.DieTempCX10 != -32768 {
		temp = fmt.Sprintf("%.1f °C", float64(stats.DieTempCX10)/10)
	}
	syncState := "未同步"
	if stats.Synced {
		syncState = "已同步"
	}
	transfer := "未知"
	if stats.ActiveTransfer <= 2 {
		transfer = [...]string{"空闲", "接收中", "发送中"}[stats.ActiveTransfer]
	}
	seconds := stats.UptimeMS / 1000
	return [11][2]string{
		{"运行时长", fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)},
		{"芯片温度", temp},
		{"内部 RAM 空闲", diagnosticMemory(stats.FreeInternalHeap)},
		{"内部 RAM 低水位", diagnosticMemory(stats.MinInternalHeap)},
		{"PSRAM 空闲", diagnosticMemory(stats.FreePSRAM)},
		{"AWDL 信道 / 同步", fmt.Sprintf("%d · %s", stats.Channel, syncState)},
		{"可见苹果设备", strconv.Itoa(int(stats.PeerCount))},
		{"活动传输", transfer},
		{"单播 ACK 成功 / 失败", fmt.Sprintf("%d / %d", stats.UcastOK, stats.UcastFail)},
		{"日志丢弃", strconv.FormatUint(uint64(stats.LogDropped), 10)},
		{"USB CRC 错误", strconv.FormatUint(uint64(stats.USBCRCErrors), 10)},
	}
}

func diagnosticMemory(n uint32) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
}

func (d *Diagnostics) levelMenu() {
	ui.DynamicOn(func() string {
		state := d.state.Get()
		if !state.connected {
			return "日志级别"
		}
		return "日志级别 · " + state.level.String()
	}, func(title string) {
		ui.MenuButton(title, func(m *ui.Menu) {
			for level := wire.LevelOff; level <= wire.LevelDebug; level++ {
				m.Item(level.String()).Radio(level == d.state.Peek().level).OnClick(func() { d.controller.SetLogLevel(level) })
			}
		}).Label("日志级别").Disabled(func() bool {
			state := d.state.Get()
			return !state.connected || state.levelPending
		})
	})
}

func (d *Diagnostics) logSection(c *ui.Context, selectedBackground s.Color) {
	filter := ui.NewSignal(-1)
	follow := ui.NewSignal(true)
	feedback := ui.NewSignal("")
	logs := ui.NewMemoFunc(func() []wire.LogEntry {
		all, module := d.logs.Get(), filter.Get()
		if module < 0 {
			return all
		}
		var result []wire.LogEntry
		for _, entry := range all {
			if int(entry.Module) == module {
				result = append(result, entry)
			}
		}
		return result
	}, slices.Equal[[]wire.LogEntry])
	var list *ui.ListElement[wire.LogEntry, uint64]
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(10, 16), s.Gap(8), s.Background(s.Palette.Surface), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text("实时日志").Style(s.FontSize(16), s.FontWeight(600), s.Grow(1))
			d.levelMenu()
			ui.Button(func() string {
				if follow.Get() {
					return "暂停滚底"
				}
				return "恢复滚底"
			}).OnClick(func() {
				follow.Set(!follow.Peek())
				if list != nil {
					if follow.Peek() {
						list.ScrollToEnd()
					} else {
						list.HoldPlace()
					}
				}
			})
			ui.Button("复制").Disabled(func() bool { return len(logs.Get()) == 0 || d.copyText == nil }).OnClick(func() {
				rows := logs.Peek()
				if err := d.copyText(logText(rows)); err != nil {
					feedback.Set("复制日志失败：" + err.Error())
				} else {
					feedback.Set(fmt.Sprintf("已复制 %d 条日志", len(rows)))
				}
			})
			ui.Button("导出").Disabled(func() bool { return len(logs.Get()) == 0 || d.saveLog == nil }).OnClick(func() {
				rows := logs.Peek()
				path, err := d.saveLog()
				if err == nil && path == "" {
					return
				}
				if err == nil {
					err = os.WriteFile(path, []byte(logText(rows)), 0600)
				}
				if err != nil {
					feedback.Set("导出日志失败：" + err.Error())
				} else {
					feedback.Set(fmt.Sprintf("已导出 %d 条日志", len(rows)))
				}
			})
		})
		ui.Show(func() bool { return d.state.Get().levelPending }, func() {
			ui.Text("正在调整日志级别…").Style(s.TextColor(s.Palette.TextMuted)).Role(ui.RoleStatus)
		})
		ui.Show(func() bool { return d.state.Get().diagnosticMessage != "" }, func() {
			ui.Text(func() string { return d.state.Get().diagnosticMessage }).Role(ui.RoleStatus)
		})
		ui.Row().Style(s.Gap(4), s.Width(s.Fill)).Children(func() {
			for i := -1; i < 6; i++ {
				label := "全部"
				if i >= 0 {
					label = wire.LogModule(i).String()
				}
				selected := func() bool { return filter.Get() == i }
				ui.Button(label).Label("筛选 "+label).AccessSelected(selected).
					Style(s.Radius(12), s.Padding(3, 10), s.When(selected,
						s.Background(selectedBackground),
						s.BorderWidth(1), s.BorderColor(s.Palette.Accent), s.TextColor(s.Palette.Accent))).
					OnClick(func() {
						filter.Set(i)
						feedback.Set("")
						if follow.Peek() && list != nil {
							list.FollowEnd()
						}
					})
			}
		})
		ui.Show(func() bool { return feedback.Get() != "" }, func() {
			ui.Text(feedback).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted)).Role(ui.RoleStatus)
		})
		ui.Show(func() bool { return len(logs.Get()) > 0 }, func() {
			list = ui.List(logs, func(e wire.LogEntry) uint64 { return e.Sequence }, func(e wire.LogEntry, _ ui.ListRow) {
				logRow(c, e)
			}).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).FollowEnd()
			ui.OnCleanup(func() { list = nil })
			// HoldPlace applies to the next layout. Keep the viewport anchored on
			// each append when the user explicitly paused following the log.
			ui.Watch(func() uint64 {
				rows := logs.Get()
				if len(rows) > 0 {
					return rows[len(rows)-1].Sequence
				}
				return 0
			}, func(_, _ uint64) {
				if !follow.Peek() {
					list.HoldPlace()
				}
			})
		}, func() {
			ui.Text("暂无日志").Style(s.TextColor(s.Palette.TextMuted))
		})
	})
}

func logRow(c *ui.Context, entry wire.LogEntry) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Padding(2, 4)).Children(func() {
		ui.Text(logTime(entry.UptimeMS)).Style(s.Font("Consolas"), s.TextColor(s.Palette.TextMuted))
		ui.Text(entry.Level.String()).Style(s.Width(44), s.Font("Consolas"), s.TextColor(func() s.Color {
			t := c.Theme()
			switch entry.Level {
			case wire.LevelError:
				return t.Danger.Mix(t.Text, 0.35)
			case wire.LevelWarn:
				return t.Warning.Mix(t.Text, 0.35)
			case wire.LevelDebug:
				return t.TextMuted
			default:
				return t.Text
			}
		}))
		ui.Text(entry.Module.String()).Style(s.Width(52), s.Font("Consolas"), s.TextColor(s.Palette.TextMuted))
		ui.Text(entry.Text).Style(s.Grow(1), s.MinWidth(0), s.Font("Consolas"))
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
