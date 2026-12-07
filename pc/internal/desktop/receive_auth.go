package desktop

import (
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func receiveTitle(name string, count int) string {
	if name == "" {
		name = "未知文件"
	}
	if count > 1 {
		return fmt.Sprintf("%s 等 %d 个文件", name, count)
	}
	return name
}

func (s *Screen) receiveAuthorizationBar(c *ui.Context) {
	ui.DynamicOn(func() uint64 {
		if pending := s.state.Get().PendingReceive; pending != nil {
			return pending.Generation
		}
		return 0
	}, func(generation uint64) {
		if generation == 0 {
			return
		}
		request := *s.state.Peek().PendingReceive
		// Convert the session deadline once to this window's animation/test clock.
		deadline := c.Now().Add(time.Until(request.Deadline))
		left := func() int { return max(0, int(math.Ceil(deadline.Sub(c.Now()).Seconds()))) }
		seconds := ui.NewSignal(left())
		var cancel func()
		var tick func()
		tick = func() {
			seconds.Set(left())
			if seconds.Peek() > 0 {
				cancel = c.After(time.Second, tick)
			}
		}
		cancel = c.After(time.Second, tick)
		ui.OnCleanup(func() { cancel() })
		title := receiveTitle(request.Name, request.FileCount)
		sender := "接收授权 ← " + request.Peer.DisplayName()
		size := "大小未知"
		if request.Total > 0 {
			size = formatBytes(request.Total)
		}
		ui.Column().Key(generation).Style(style.Width(style.Fill), style.Padding(7, 12), style.Gap(4),
			style.Background(style.Palette.Surface), style.BorderWidth(0, 0, 1, 0), style.BorderColor(style.Palette.Border)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Text(sender).Tooltip(sender).Style(style.Grow(1), style.MinWidth(0), style.MaxLines(1), style.FontSize(12), style.FontWeight(600), style.TextColor(style.Palette.Warning))
				ui.Text(func() string { return fmt.Sprintf("%ds", seconds.Get()) }).Style(style.FontSize(11), style.Font("Consolas"), style.TextColor(style.Palette.TextMuted))
				compactActionButton("拒绝", false, false).OnClick(func() { s.controller.RejectReceive(generation, request.ID) })
				compactActionButton("接受", true, false).OnClick(func() { s.controller.AcceptReceive(generation, request.ID) })
			})
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Text(title).TruncateMiddle().Tooltip(title).Style(style.MinWidth(0), style.Shrink(1), style.MaxLines(1), style.FontSize(12))
				ui.Text(size).Style(style.Shrink(0), style.FontSize(11), style.Font("Consolas"), style.TextColor(style.Palette.TextMuted))
			})
		})
	})
}
