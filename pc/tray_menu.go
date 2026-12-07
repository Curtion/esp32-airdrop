package main

import (
	"fmt"
	"sync"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type trayMenuActions struct {
	show             func()
	toggleConnection func()
	toggleLogin      func()
	openSaveDir      func()
	quit             func()
}

type trayIconSet struct {
	window     *mygo.MenuIcon
	connect    *mygo.MenuIcon
	disconnect *mygo.MenuIcon
	checkOff   *mygo.MenuIcon
	checkOn    *mygo.MenuIcon
	folder     *mygo.MenuIcon
	quit       *mygo.MenuIcon
}

const (
	traySVGWindow     = `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><rect x="2" y="2.75" width="12" height="10.5" rx="1.8"/><path d="M2 6h12"/></svg>`
	traySVGConnect    = `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><path d="M6.8 8.6a2.85 2.85 0 0 0 4.3.3l1.7-1.7a2.85 2.85 0 0 0-4.03-4.03L7.8 4.14M9.2 7.4a2.85 2.85 0 0 0-4.3-.3L3.2 8.8a2.85 2.85 0 0 0 4.03 4.03l.97-.97"/></svg>`
	traySVGDisconnect = `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><path d="M11.6 8.4l1.2-1.2a2.85 2.85 0 0 0-4.03-4.03L7.6 4.4M4.4 7.6 3.2 8.8a2.85 2.85 0 0 0 4.03 4.03l1.17-1.23M2.8 2.8l10.4 10.4"/></svg>`
	traySVGCheckOff   = `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><rect x="2.5" y="2.5" width="11" height="11" rx="2.2"/></svg>`
	traySVGCheckOn    = `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><rect x="2.5" y="2.5" width="11" height="11" rx="2.2"/><path d="M5.2 8.2 7.2 10.2 11 6"/></svg>`
	traySVGFolder     = `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><path d="M2 4.5A1.5 1.5 0 0 1 3.5 3h2.6l1.3 1.5h5.1A1.5 1.5 0 0 1 14 6v5.5a1.5 1.5 0 0 1-1.5 1.5h-9A1.5 1.5 0 0 1 2 11.5v-7Z"/></svg>`
	traySVGQuit       = `<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.45" stroke-linecap="round" stroke-linejoin="round"><path d="M6.5 2.5H4A1.5 1.5 0 0 0 2.5 4v8A1.5 1.5 0 0 0 4 13.5h2.5M10.5 5.2 13.3 8l-2.8 2.8M6.2 8h7.1"/></svg>`
)

var loadTrayIcons = sync.OnceValue(func() trayIconSet {
	mustIcon := func(src string) *mygo.MenuIcon {
		ic, err := mygo.NewMenuIconSVG(ui.MustParseSVG([]byte(src)), true)
		if err != nil {
			panic(fmt.Sprintf("invalid tray menu icon: %v", err))
		}
		return ic
	}
	return trayIconSet{
		window:     mustIcon(traySVGWindow),
		connect:    mustIcon(traySVGConnect),
		disconnect: mustIcon(traySVGDisconnect),
		checkOff:   mustIcon(traySVGCheckOff),
		checkOn:    mustIcon(traySVGCheckOn),
		folder:     mustIcon(traySVGFolder),
		quit:       mustIcon(traySVGQuit),
	}
})

func buildTrayMenu(state desktop.TrayState, actions trayMenuActions) *mygo.Menu {
	icons := loadTrayIcons()
	item := func(label string, icon *mygo.MenuIcon, action func()) *mygo.MenuItem {
		return &mygo.MenuItem{
			Label: label,
			Icon:  icon,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if action != nil {
					action()
				}
			},
		}
	}
	connIcon := icons.connect
	if state.Connected {
		connIcon = icons.disconnect
	}
	loginIcon := icons.checkOff
	if state.Login {
		loginIcon = icons.checkOn
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		item("打开窗口", icons.window, actions.show),
		item(state.Connection, connIcon, actions.toggleConnection),
		item("开机自启", loginIcon, actions.toggleLogin),
		item("打开目录", icons.folder, actions.openSaveDir),
		{Type: mygo.MenuItemSeparator},
		item("退出", icons.quit, actions.quit),
	})
}
