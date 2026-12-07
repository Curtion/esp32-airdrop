package desktop

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func applyTheme(c *ui.Context, mode string, light, dark *ui.Theme) {
	switch mode {
	case "light":
		c.SetTheme(light)
	case "dark":
		c.SetTheme(dark)
	default:
		c.SetThemes(light, dark)
	}
}

func (s *Screen) settingsDialog() {
	ui.Dialog(s.settingsOpen, func(panel ui.Element) {
		panel.Style(style.Shadow(style.BoxShadow{}), style.Radius(8), style.BorderWidth(1), style.BorderColor(controlPalette.BorderStrong),
			style.Padding(14), style.Gap(6), style.Background(style.Palette.Surface))
		ui.Text("设置").Style(style.FontSize(14), style.FontWeight(600))
		ui.Checkbox(s.login, "开机自启动").Disabled(s.resident == nil).OnChange(func() { s.resident.setLogin(s.login.Peek()) })
		alert := func(message func() string) {
			ui.Show(func() bool { return message() != "" }, func() {
				ui.Text(message).Role(ui.RoleAlert).Style(style.FontSize(12), style.TextColor(style.Palette.Danger))
			})
		}
		alert(s.loginError.Get)
		path := func() string { return s.state.Get().SaveDir }
		ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
			ui.Text("默认保存目录").Style(style.FontSize(12), style.FontWeight(500), style.TextColor(style.Palette.TextMuted))
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.Padding(5, 8),
				style.Background(controlPalette.SurfaceAlt), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(5)).Children(func() {
				ui.Text(path).Style(style.FontSize(12), style.Grow(1), style.MinWidth(0), style.MaxLines(2)).TruncateMiddle().Tooltip(path)
				compactActionButton("选择目录", false, false).OnClick(func() { s.changeDirectory(path()) })
			})
		})
		ui.Divider()
		ui.Text("接收方式").Style(style.FontSize(12), style.FontWeight(500), style.TextColor(style.Palette.TextMuted))
		ui.RadioGroup(func() {
			update := func() { s.controller.SetReceiveMode(s.receiveMode.Peek()) }
			ui.Radio(s.receiveMode, "manual", "手动接受").OnChange(update)
			ui.Radio(s.receiveMode, "auto", "自动接受").OnChange(update)
		}).Label("接收方式").Style(style.Direction(style.Horizontal), style.Gap(10))
		ui.Checkbox(s.showReceiveOverlay, "显示接收浮窗").OnChange(func() {
			s.controller.SetShowReceiveOverlay(s.showReceiveOverlay.Peek())
		})
		ui.Checkbox(s.autoOpenFolder, "接收完成后自动打开文件夹").OnChange(func() {
			s.controller.SetAutoOpenFolder(s.autoOpenFolder.Peek())
		})
		ui.Divider()
		ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
			ui.Text("外观主题").Style(style.FontSize(12), style.FontWeight(500), style.TextColor(style.Palette.TextMuted))
			mode := s.themeChoice
			update := func() { s.controller.SetTheme(mode.Peek()) }
			ui.RadioGroup(func() {
				ui.Radio(mode, "system", "跟随系统").OnChange(update)
				ui.Radio(mode, "light", "浅色").OnChange(update)
				ui.Radio(mode, "dark", "深色").OnChange(update)
			}).Label("外观主题").Style(style.Direction(style.Horizontal), style.Gap(10))
		})
		ui.Divider()
		s.updateSettingsSection()
		alert(func() string { return s.state.Get().PreferenceError })
		compactActionButton("完成", true, false).Style(style.AlignSelf(style.End)).OnClick(func() { s.settingsOpen.Set(false) })
	})
}
