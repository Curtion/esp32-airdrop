package desktop

import (
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo/ui"
)

func selectTheme(c *ui.Context, mode string, light, dark *ui.Theme) *ui.Theme {
	if mode == "dark" || mode != "light" && c.Theme().Dark {
		return dark
	}
	return light
}

func (s *Screen) settingsDialog(c *ui.Context, state session.Snapshot) {
	t := c.Theme()
	ui.Modal(c, &s.settingsOpen, func() {
		ui.Text(c, "设置").FontSize(16).FontWeight(600)
		login := s.resident != nil && s.resident.login
		checked := login
		ui.Checkbox(c, &checked, "开机自启动").Disabled(s.resident == nil)
		if checked != login {
			s.resident.setLogin(checked)
		}
		if s.resident != nil && s.resident.loginError != "" {
			ui.Text(c, s.resident.loginError).TextColor(t.Danger).Role(ui.RoleAlert)
		}
		ui.Text(c, "默认保存目录").FontWeight(500)
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, state.SaveDir).Grow(1).MinWidth(0).MaxLines(2).TruncateMiddle().Tooltip(state.SaveDir)
			if ui.Button(c, "选择目录").Clicked() {
				s.changeDirectory(state.SaveDir)
			}
		})
		notify := state.ReceiveNotifications
		ui.Checkbox(c, &notify, "后台接收系统通知")
		if notify != state.ReceiveNotifications {
			s.controller.SetReceiveNotifications(notify)
		}
		ui.Text(c, "外观主题").FontWeight(500)
		mode := state.Theme
		ui.RadioGroup(c, func() {
			ui.Radio(c, &mode, "system", "跟随系统")
			ui.Radio(c, &mode, "light", "浅色")
			ui.Radio(c, &mode, "dark", "深色")
		})
		if mode != state.Theme {
			s.controller.SetTheme(mode)
		}
		if state.PreferenceError != "" {
			ui.Text(c, state.PreferenceError).TextColor(t.Danger).Role(ui.RoleAlert)
		}
		if ui.Button(c, "完成").AlignSelf(ui.End).Clicked() {
			s.settingsOpen = false
		}
	}).NoShadow().Radius(t.Radius).Border(1, t.Border).Padding(16).Gap(10).Background(t.Surface)
}
