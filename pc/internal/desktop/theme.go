package desktop

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// palette holds extended surface and semantic colors derived from Palette B
// ("Porcelain & Mineral Teal") for compact desktop controls.
type palette struct {
	SurfaceAlt   s.Color
	BorderStrong s.Color
	AccentSoft   s.Color
	AccentBorder s.Color
	SuccessSoft  s.Color
	DangerSoft   s.Color
	Hover        s.Color
	Pressed      s.Color
}

func hardwareTheme(dark bool) *ui.Theme {
	t := ui.LightTheme()
	if dark {
		t = ui.DarkTheme()
		t.Background = s.Hex("#141618")
		t.Surface = s.Hex("#1C1F22")
		t.Border = s.Hex("#2B3036")
		t.Text = s.Hex("#EEF2F4")
		t.TextMuted = s.Hex("#8B95A0")
		t.Accent = s.Hex("#38BDB2")
		t.Success = s.Hex("#34D399")
		t.Warning = s.Hex("#FBBF24")
		t.Danger = s.Hex("#F87171")
	} else {
		t.Background = s.Hex("#F4F5F6")
		t.Surface = s.Hex("#FFFFFF")
		t.Border = s.Hex("#E1E5E9")
		t.Text = s.Hex("#171C21")
		t.TextMuted = s.Hex("#646F7B")
		t.Accent = s.Hex("#0F766E")
		t.Success = s.Hex("#15803D")
		t.Warning = s.Hex("#B45309")
		t.Danger = s.Hex("#BE2626")
	}
	t = t.WithAccent(t.Accent)
	if dark {
		t.AccentText = s.Hex("#0C1716")
	} else {
		t.AccentText = s.Hex("#FFFFFF")
	}
	t.Focus = t.Accent
	t.SurfaceHover = t.Surface.Mix(t.Text, 0.05)
	t.SurfacePressed = t.Surface.Mix(t.Text, 0.10)
	t.Font = "Segoe UI, Microsoft YaHei UI, Microsoft YaHei"
	t.FontSize = 13
	t.Radius = 6
	t.Spacing = 3
	return t
}

func uiPalette(t *ui.Theme) palette {
	if t.Dark {
		return palette{
			SurfaceAlt:   s.Hex("#25292E"),
			BorderStrong: s.Hex("#373D45"),
			AccentSoft:   t.Accent.Mix(t.Surface, 0.85),
			AccentBorder: t.Accent.Mix(t.Border, 0.45),
			SuccessSoft:  t.Success.Mix(t.Surface, 0.86),
			DangerSoft:   t.Danger.Mix(t.Surface, 0.86),
			Hover:        t.Surface.Mix(t.Text, 0.06),
			Pressed:      t.Surface.Mix(t.Text, 0.12),
		}
	}
	return palette{
		SurfaceAlt:   s.Hex("#E9ECEF"),
		BorderStrong: s.Hex("#CDD4DC"),
		AccentSoft:   s.Hex("#E6F4F2"),
		AccentBorder: t.Accent.Mix(t.Border, 0.50),
		SuccessSoft:  t.Success.Mix(t.Surface, 0.90),
		DangerSoft:   t.Danger.Mix(t.Surface, 0.91),
		Hover:        t.Surface.Mix(t.Text, 0.05),
		Pressed:      t.Surface.Mix(t.Text, 0.10),
	}
}

var (
	iconClose       = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><path d="M4 4l8 8M12 4l-8 8"/></svg>`))
	iconIncoming    = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M8 3v9M4.6 8.8 8 12.2l3.4-3.4"/></svg>`))
	iconCheck       = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3.2 8.4 6.4 11.6 12.8 4.8"/></svg>`))
	iconAlert       = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"><circle cx="8" cy="8" r="5.8"/><path d="M8 5.2v3.4M8 11h.01"/></svg>`))
	iconDiagnostics = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M1.5 8.5h3l1.7-4.2 2.4 7.4 1.9-3.2h4"/></svg>`))
	iconSettings    = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="8" r="2.2"/><path d="M12.9 9.7a1.1 1.1 0 0 0 .22 1.2l.04.04a1.3 1.3 0 1 1-1.84 1.84l-.04-.04a1.1 1.1 0 0 0-1.2-.22 1.1 1.1 0 0 0-.67 1.01v.12a1.3 1.3 0 1 1-2.6 0v-.06a1.1 1.1 0 0 0-.72-1.01 1.1 1.1 0 0 0-1.2.22l-.04.04a1.3 1.3 0 1 1-1.84-1.84l.04-.04a1.1 1.1 0 0 0 .22-1.2 1.1 1.1 0 0 0-1.01-.67h-.12a1.3 1.3 0 1 1 0-2.6h.06a1.1 1.1 0 0 0 1.01-.72 1.1 1.1 0 0 0-.22-1.2l-.04-.04a1.3 1.3 0 1 1 1.84-1.84l.04.04a1.1 1.1 0 0 0 1.2.22h.05a1.1 1.1 0 0 0 .67-1.01v-.12a1.3 1.3 0 1 1 2.6 0v.06a1.1 1.1 0 0 0 .67 1.01 1.1 1.1 0 0 0 1.2-.22l.04-.04a1.3 1.3 0 1 1 1.84 1.84l-.04.04a1.1 1.1 0 0 0-.22 1.2v.05a1.1 1.1 0 0 0 1.01.67h.12a1.3 1.3 0 1 1 0 2.6h-.06a1.1 1.1 0 0 0-1.01.67Z"/></svg>`))
	iconRefresh     = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M13.2 8a5.2 5.2 0 1 1-1.4-3.55"/><path d="M13.3 2.7v2.4h-2.4"/></svg>`))
	iconChevronDown = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M4.5 6.3 8 9.8l3.5-3.5"/></svg>`))
	iconFolder      = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h2.6l1.3 1.5h5.1A1.5 1.5 0 0 1 14 6v5.5a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.5v-7Z"/></svg>`))
)

// These colors follow the window theme, including changes made with an open dialog.
var controlPalette = func() palette {
	light, dark := uiPalette(hardwareTheme(false)), uiPalette(hardwareTheme(true))
	return palette{
		SurfaceAlt:   s.LightDark(light.SurfaceAlt, dark.SurfaceAlt),
		BorderStrong: s.LightDark(light.BorderStrong, dark.BorderStrong),
		AccentSoft:   s.LightDark(light.AccentSoft, dark.AccentSoft),
		AccentBorder: s.LightDark(light.AccentBorder, dark.AccentBorder),
		SuccessSoft:  s.LightDark(light.SuccessSoft, dark.SuccessSoft),
		DangerSoft:   s.LightDark(light.DangerSoft, dark.DangerSoft),
		Hover:        s.LightDark(light.Hover, dark.Hover),
		Pressed:      s.LightDark(light.Pressed, dark.Pressed),
	}
}()

func iconButton(icon *ui.SVG, label, tip string) ui.Element {
	return ui.ButtonBase().Label(label).Tooltip(tip).Style(
		s.Width(26), s.Height(26), s.Align(s.Center), s.Justify(s.Center), s.Radius(5), s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(controlPalette.Hover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(controlPalette.Pressed), s.TextColor(s.Palette.Text)),
	).Children(func() { ui.Icon(icon).Style(s.Width(14), s.Height(14)) })
}

func ghostButton(text string) ui.Element {
	return ui.ButtonBase().Label(text).Style(
		s.Height(22), s.Padding(0, 7), s.Align(s.Center), s.Justify(s.Center), s.Radius(4), s.TextColor(s.Palette.TextMuted),
		s.Hover(s.Background(controlPalette.Hover), s.TextColor(s.Palette.Text)),
		s.Pressed(s.Background(controlPalette.Pressed), s.TextColor(s.Palette.Text)),
	).Children(func() { ui.Text(text).Style(s.FontSize(11.5)) })
}

func compactActionButton(text string, primary, disabled bool) ui.Element {
	c := ui.Current()
	button := ui.ButtonBase().Label(text).Disabled(disabled).Style(
		s.Height(24), s.Padding(0, 10), s.Align(s.Center), s.Justify(s.Center), s.Radius(5), s.BorderWidth(1),
	)
	if primary {
		button.Style(s.Background(s.Palette.Accent), s.BorderColor(s.Palette.Accent), s.TextColor(s.Palette.AccentText),
			s.Hover(s.Background(s.Palette.AccentHover), s.BorderColor(s.Palette.AccentHover)),
			s.Pressed(s.Background(s.Palette.AccentPressed), s.BorderColor(s.Palette.AccentPressed)))
	} else {
		button.Style(s.Background(controlPalette.SurfaceAlt), s.BorderColor(controlPalette.BorderStrong),
			s.Hover(s.Background(controlPalette.Hover)), s.Pressed(s.Background(controlPalette.Pressed)))
	}
	return button.Children(func() {
		ui.Text(text).Style(s.FontSize(11.5), s.FontWeight(func() s.Weight {
			if primary && c.Theme().Dark {
				return 600
			}
			return 500
		}))
	})
}

func countBadge[V ui.StringValue](text V) ui.Element {
	return ui.Box().Style(s.Height(18), s.Padding(0, 6), s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(9)).Children(func() {
		ui.Text(text).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.FontFeatures("tnum"))
	})
}
