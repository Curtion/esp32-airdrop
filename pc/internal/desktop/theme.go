package desktop

import "github.com/egoist/mygo/ui"

// palette holds extended surface and semantic colors derived from Palette B
// ("Porcelain & Mineral Teal") for compact desktop controls.
type palette struct {
	SurfaceAlt   ui.Color
	BorderStrong ui.Color
	AccentSoft   ui.Color
	AccentBorder ui.Color
	SuccessSoft  ui.Color
	DangerSoft   ui.Color
	Hover        ui.Color
	Pressed      ui.Color
}

func hardwareTheme(dark bool) *ui.Theme {
	t := ui.LightTheme()
	if dark {
		t = ui.DarkTheme()
		t.Background = ui.Hex("#141618")
		t.Surface = ui.Hex("#1C1F22")
		t.Border = ui.Hex("#2B3036")
		t.Text = ui.Hex("#EEF2F4")
		t.TextMuted = ui.Hex("#8B95A0")
		t.Accent = ui.Hex("#38BDB2")
		t.Success = ui.Hex("#34D399")
		t.Warning = ui.Hex("#FBBF24")
		t.Danger = ui.Hex("#F87171")
	} else {
		t.Background = ui.Hex("#F4F5F6")
		t.Surface = ui.Hex("#FFFFFF")
		t.Border = ui.Hex("#E1E5E9")
		t.Text = ui.Hex("#171C21")
		t.TextMuted = ui.Hex("#646F7B")
		t.Accent = ui.Hex("#0F766E")
		t.Success = ui.Hex("#15803D")
		t.Warning = ui.Hex("#B45309")
		t.Danger = ui.Hex("#BE2626")
	}
	t = t.WithAccent(t.Accent)
	if dark {
		t.AccentText = ui.Hex("#0C1716")
	} else {
		t.AccentText = ui.Hex("#FFFFFF")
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
			SurfaceAlt:   ui.Hex("#25292E"),
			BorderStrong: ui.Hex("#373D45"),
			AccentSoft:   t.Accent.Mix(t.Surface, 0.85),
			AccentBorder: t.Accent.Mix(t.Border, 0.45),
			SuccessSoft:  t.Success.Mix(t.Surface, 0.86),
			DangerSoft:   t.Danger.Mix(t.Surface, 0.86),
			Hover:        t.Surface.Mix(t.Text, 0.06),
			Pressed:      t.Surface.Mix(t.Text, 0.12),
		}
	}
	return palette{
		SurfaceAlt:   ui.Hex("#E9ECEF"),
		BorderStrong: ui.Hex("#CDD4DC"),
		AccentSoft:   ui.Hex("#E6F4F2"),
		AccentBorder: t.Accent.Mix(t.Border, 0.50),
		SuccessSoft:  t.Success.Mix(t.Surface, 0.90),
		DangerSoft:   t.Danger.Mix(t.Surface, 0.91),
		Hover:        t.Surface.Mix(t.Text, 0.05),
		Pressed:      t.Surface.Mix(t.Text, 0.10),
	}
}

var (
	iconDiagnostics = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M1.5 8.5h3l1.7-4.2 2.4 7.4 1.9-3.2h4"/></svg>`))
	iconSettings    = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="8" r="2.2"/><path d="M12.9 9.7a1.1 1.1 0 0 0 .22 1.2l.04.04a1.3 1.3 0 1 1-1.84 1.84l-.04-.04a1.1 1.1 0 0 0-1.2-.22 1.1 1.1 0 0 0-.67 1.01v.12a1.3 1.3 0 1 1-2.6 0v-.06a1.1 1.1 0 0 0-.72-1.01 1.1 1.1 0 0 0-1.2.22l-.04.04a1.3 1.3 0 1 1-1.84-1.84l.04-.04a1.1 1.1 0 0 0 .22-1.2 1.1 1.1 0 0 0-1.01-.67h-.12a1.3 1.3 0 1 1 0-2.6h.06a1.1 1.1 0 0 0 1.01-.72 1.1 1.1 0 0 0-.22-1.2l-.04-.04a1.3 1.3 0 1 1 1.84-1.84l.04.04a1.1 1.1 0 0 0 1.2.22h.05a1.1 1.1 0 0 0 .67-1.01v-.12a1.3 1.3 0 1 1 2.6 0v.06a1.1 1.1 0 0 0 .67 1.01 1.1 1.1 0 0 0 1.2-.22l.04-.04a1.3 1.3 0 1 1 1.84 1.84l-.04.04a1.1 1.1 0 0 0-.22 1.2v.05a1.1 1.1 0 0 0 1.01.67h.12a1.3 1.3 0 1 1 0 2.6h-.06a1.1 1.1 0 0 0-1.01.67Z"/></svg>`))
	iconRefresh     = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"><path d="M13.2 8a5.2 5.2 0 1 1-1.4-3.55"/><path d="M13.3 2.7v2.4h-2.4"/></svg>`))
	iconChevronDown = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"><path d="M4.5 6.3 8 9.8l3.5-3.5"/></svg>`))
	iconFolder      = ui.MustParseSVG([]byte(`<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h2.6l1.3 1.5h5.1A1.5 1.5 0 0 1 14 6v5.5a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.5v-7Z"/></svg>`))
)

func iconButton(c *ui.Context, icon *ui.SVG, label, tip string) ui.Element {
	t := c.Theme()
	p := uiPalette(t)
	b := ui.ButtonBase(c).Label(label).Tooltip(tip).Size(26, 26).Center().Radius(5)
	fg := t.TextMuted
	switch {
	case b.Pressed():
		b.Background(p.Pressed)
		fg = t.Text
	case b.Hovered():
		b.Background(p.Hover)
		fg = t.Text
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(14, 14).TextColor(fg)
	})
	return b
}

func ghostButton(c *ui.Context, text string, disabled bool) ui.Element {
	t := c.Theme()
	p := uiPalette(t)
	b := ui.ButtonBase(c).Label(text).Disabled(disabled).Height(22).Padding(0, 7).Center().Radius(4)
	fg := t.TextMuted
	if !disabled {
		switch {
		case b.Pressed():
			b.Background(p.Pressed)
			fg = t.Text
		case b.Hovered():
			b.Background(p.Hover)
			fg = t.Text
		}
	}
	b.Children(func() {
		ui.Text(c, text).FontSize(11.5).TextColor(fg)
	})
	return b
}

func compactActionButton(c *ui.Context, text string, primary, disabled bool) ui.Element {
	t := c.Theme()
	p := uiPalette(t)
	b := ui.ButtonBase(c).Label(text).Disabled(disabled).Height(24).Padding(0, 10).Center().Radius(5)
	fg := t.Text
	if primary {
		bg := t.Accent
		if !disabled {
			switch {
			case b.Pressed():
				bg = t.AccentPressed
			case b.Hovered():
				bg = t.AccentHover
			}
		}
		b.Background(bg).Border(1, bg)
		fg = t.AccentText
	} else {
		bg := p.SurfaceAlt
		if !disabled {
			switch {
			case b.Pressed():
				bg = p.Pressed
			case b.Hovered():
				bg = p.Hover
			}
		}
		b.Background(bg).Border(1, p.BorderStrong)
	}
	b.Children(func() {
		w := 500
		if primary && t.Dark {
			w = 600
		}
		ui.Text(c, text).FontSize(11.5).FontWeight(w).TextColor(fg)
	})
	return b
}

func countBadge(c *ui.Context, text string) ui.Element {
	t := c.Theme()
	return ui.Box(c).Height(18).Padding(0, 6).Center().Background(t.Surface).Border(1, t.Border).Radius(9).Children(func() {
		ui.Text(c, text).FontSize(11).TextColor(t.TextMuted).FontFeatures("tnum")
	})
}
