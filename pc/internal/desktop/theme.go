package desktop

import "github.com/egoist/mygo/ui"

func hardwareTheme(dark bool) *ui.Theme {
	t := ui.LightTheme()
	if dark {
		t = ui.DarkTheme()
		t.Background, t.Surface, t.Border = ui.Hex("#12151B"), ui.Hex("#1A1F28"), ui.Hex("#2A3241")
		t.Text, t.TextMuted, t.Accent = ui.Hex("#EDF1F7"), ui.Hex("#8C97AB"), ui.Hex("#4C8DFF")
	} else {
		t.Background, t.Surface, t.Border = ui.Hex("#F3F4F6"), ui.Hex("#FCFDFF"), ui.Hex("#DDE2EA")
		t.Text, t.TextMuted, t.Accent = ui.Hex("#141923"), ui.Hex("#5B6578"), ui.Hex("#1A6BFF")
	}
	t = t.WithAccent(t.Accent)
	t.Focus = t.Accent
	t.SurfaceHover = t.Surface.Mix(t.Text, 0.06)
	t.SurfacePressed = t.Surface.Mix(t.Text, 0.12)
	t.Success, t.Warning, t.Danger = ui.Hex("#16A34A"), ui.Hex("#D97706"), ui.Hex("#DC2626")
	t.Font, t.FontSize, t.Radius = "Segoe UI, Microsoft YaHei UI, Microsoft YaHei", 13, 4
	return t
}
