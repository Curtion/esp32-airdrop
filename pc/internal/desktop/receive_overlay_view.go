package desktop

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const resultStay = 10 * time.Second

// View mounts the native panel in its own MyGo window context.
func (o *ReceiveOverlay) View() {
	c := ui.Current()
	s := o.resident.screen
	ui.Watch(func() string { return s.state.Get().Theme }, func(mode, _ string) { applyTheme(c, mode, s.light, s.dark) })
	ui.Show(func() bool { return o.content.Get().stage != overlayHidden }, func() {
		hovered := ui.NewSignal(false)
		// Retain the hover target across stage changes. The pointer may already
		// be resting on the progress panel when the result arrives.
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Palette.Surface)).
			OnHover(hovered.Set).Children(func() {
			type page struct {
				stage      overlayStage
				generation uint64
			}
			ui.DynamicOn(func() page {
				d := o.content.Get()
				return page{d.stage, d.Generation}
			}, func(p page) {
				if p.stage != overlayHidden {
					o.draw(c, o.content.Peek(), hovered)
				}
			})
		})
	})
}

func (o *ReceiveOverlay) draw(c *ui.Context, d overlayContent, hovered *ui.Signal[bool]) {
	result := d.stage == overlayDone || d.stage == overlayFailed
	paused := func() bool { return result && hovered.Get() }
	var clock func() time.Duration
	rail := func() float64 { return transferProgress(o.content.Get().Transfer) }
	railLabel := "接收进度"
	if d.stage != overlayProgress {
		duration, start := resultStay, resultStay
		if d.stage == overlayAsk {
			duration, start = time.Minute, max(0, time.Until(d.deadline))
		}
		clock = overlayClock(c, start, paused, func() {
			if result && o.stillShowing(d) {
				o.Dismiss()
			}
		})
		rail = func() float64 { return float64(clock()) / float64(duration) }
		railLabel = "剩余时间"
	}

	color := style.Palette.Accent
	header := func() string { return "接收 ← " + o.content.Get().Peer.DisplayName() }
	closeTip := "隐藏浮窗，后台继续接收"
	switch d.stage {
	case overlayAsk:
		color = style.Palette.Warning
		header = func() string { return d.Peer.DisplayName() + " 请求发送" }
		closeTip = "拒绝接收"
	case overlayDone:
		color = style.Palette.Success
		header = func() string { return "接收完成 · " + d.Peer.DisplayName() }
		closeTip = "关闭"
	case overlayFailed:
		color = style.Palette.Danger
		header = func() string { return "接收未完成 · " + d.Peer.DisplayName() }
		closeTip = "关闭"
	}
	ui.Row().Style(style.Width(style.Fill), style.Height(40), style.Padding(0, 10, 0, 11), style.Gap(8), style.Align(style.Center),
		style.Background(style.Palette.Background), style.BorderWidth(0, 0, 1, 0), style.BorderColor(style.Palette.Border)).Children(func() {
		indicator(c, 20, func() style.Color { return c.Theme().Resolve(color) }, func() bool { return true })
		ui.Text(header).Role(ui.RoleStatus).Tooltip(header).Style(style.Grow(1), style.MinWidth(0), style.MaxLines(1), style.FontSize(12), style.FontWeight(600))
		if clock == nil {
			ghostButton("取消").Style(style.TextColor(style.Palette.Danger)).OnClick(func() { o.resident.screen.controller.CancelTransfer(&d.Transfer) })
		} else {
			ui.Text(func() string {
				if paused() {
					return "已暂停"
				}
				return fmt.Sprintf("%ds", int(math.Ceil(clock().Seconds())))
			}).Style(overlayNumber, style.TextColor(style.Palette.TextMuted))
		}
		iconButton(iconClose, "关闭", closeTip).Style(style.Width(22), style.Height(22)).OnClick(func() {
			if o.stillShowing(d) {
				o.Dismiss()
			}
		})
	})

	ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Justify(style.Center),
		style.Padding(8, 12), style.Gap(7)).Children(func() {
		if d.stage == overlayProgress {
			o.progressBody()
			return
		}
		icon := iconIncoming
		if d.stage == overlayDone {
			icon = iconCheck
		}
		if d.stage == overlayFailed {
			icon = iconAlert
		}
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(9)).Children(func() {
			ui.Box().Style(style.Width(32), style.Height(32), style.Radius(6), style.Align(style.Center), style.Justify(style.Center),
				style.Background(color.Alpha(0.11)), style.TextColor(color)).AccessHidden(true).Children(func() {
				ui.Icon(icon).Style(style.Width(16), style.Height(16))
			})
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				overlayFilename(func() string { return receiveTitle(d.Name, d.FileCount) })
				if d.stage == overlayFailed {
					ui.Text(d.detail).Tooltip(d.detail).Style(style.MaxLines(1), style.TextColor(color), style.FontSize(11.5))
					return
				}
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
					size := formatBytes(d.Total)
					if d.stage == overlayAsk && d.Total == 0 {
						size = "大小未知"
					}
					ui.Text(size).Style(overlayNumber, style.TextColor(style.Palette.TextMuted))
					if d.stage == overlayAsk && d.FileCount > 0 {
						ui.Text(fmt.Sprintf("%d 个文件", d.FileCount)).Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted), style.FontFeatures("tnum"))
					}
				})
			})
			if d.stage == overlayDone {
				if d.FileCount == 1 {
					compactActionButton("打开", true, false).OnClick(func() { o.open(d, false) })
					iconButton(iconFolder, "打开文件夹", "打开文件夹并定位文件").Style(style.BorderWidth(1), style.BorderColor(controlPalette.BorderStrong)).OnClick(func() { o.open(d, true) })
				} else {
					compactActionButton("文件夹", true, false).OnClick(func() { o.open(d, true) })
				}
			}
		})
		if d.stage == overlayAsk {
			ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				button := style.Of(style.Width(0), style.Grow(1), style.Height(28))
				compactActionButton("拒绝", false, false).Style(button).OnClick(func() { o.resident.screen.controller.RejectReceive(d.Generation, d.ID) })
				compactActionButton("接受", true, false).Style(button).OnClick(func() { o.resident.screen.controller.AcceptReceive(d.Generation, d.ID) })
			})
		}
	})
	ui.ProgressBar(rail).Label(railLabel).Style(style.Width(style.Fill), style.Height(3), style.Radius(0), style.Background(controlPalette.SurfaceAlt),
		style.TextColor(func() style.Color {
			if paused() {
				return color.Alpha(0.45)
			}
			return color
		}))
}

var overlayNumber = style.Of(style.Font("Consolas, Microsoft YaHei UI"), style.FontSize(11.5), style.FontFeatures("tnum"), style.TextAlign(style.End))

func overlayFilename(name func() string) {
	ui.Text(name).Tooltip(name).TruncateMiddle().Style(style.Width(style.Fill), style.MaxLines(1), style.FontSize(13), style.FontWeight(600))
}

func (o *ReceiveOverlay) progressBody() {
	overlayFilename(func() string {
		d := o.content.Get()
		return receiveTitle(d.Name, d.FileCount)
	})
	ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center), style.TextColor(style.Palette.TextMuted)).Children(func() {
		ui.Text(func() string {
			d := o.content.Get()
			if d.Total == 0 {
				return formatBytes(d.Bytes) + " / 大小未知"
			}
			return formatBytes(d.Bytes) + " / " + formatBytes(d.Total)
		}).Style(overlayNumber, style.Grow(1))
		ui.Text(func() string {
			value := transferProgress(o.content.Get().Transfer)
			if value < 0 {
				return "—"
			}
			return fmt.Sprintf("%d%%", int(value*100+0.000001))
		}).Style(overlayNumber, style.Width(32), style.TextColor(style.Palette.Text))
		ui.Text(func() string { return formatBytes(uint64(max(0, o.content.Get().Rate))) + "/s" }).Style(overlayNumber, style.Width(92))
	})
}

// The window clock drives both the text and the rail. A stage change or
// pointer entry cancels the pending timer through the MyGo watch's lifetime.
func overlayClock(c *ui.Context, initial time.Duration, paused func() bool, expired func()) func() time.Duration {
	left := ui.NewSignal(initial)
	deadline := c.Now().Add(initial)
	ui.Watch(paused, func(pause, _ bool) {
		if pause {
			left.Set(max(0, deadline.Sub(c.Now())))
			return
		}
		deadline = c.Now().Add(left.Peek())
		var cancel func()
		var tick func()
		tick = func() {
			remaining := max(0, deadline.Sub(c.Now()))
			left.Set(remaining)
			if remaining == 0 {
				expired()
				return
			}
			cancel = c.After(min(100*time.Millisecond, remaining), tick)
		}
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
		tick()
	})
	return left.Get
}
