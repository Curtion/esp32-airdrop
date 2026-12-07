package main

import (
	_ "embed"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

//go:embed tray.png
var trayIcon []byte

type nativeShell struct {
	desktop.NativeFiles
	tray     *mygo.Tray
	resident *desktop.Resident
	screen   *desktop.Screen
	overlay  *mygo.Window
	exiting  bool
}

func (s *nativeShell) ShowMain() {
	s.screen.Sync()
	if s.Window.IsMinimized() {
		s.Window.Restore()
	}
	s.Window.Show()
	s.Window.Focus()
}

func (s *nativeShell) HideMain() { s.Window.Hide() }

func (s *nativeShell) ShowReceiveOverlay(panel *desktop.ReceiveOverlay) {
	if s.overlay == nil {
		w := mygo.NewWindow(mygo.WindowOptions{
			Title: "接收浮窗", Width: desktop.ReceiveOverlayWidth, Height: desktop.ReceiveOverlayHeight,
			Hidden: true, Panel: true, Frameless: true, AlwaysOnTop: true, SkipTaskbar: true,
			// A frameless, fixed-size panel without a shadow owns its bottom
			// pixels on Windows, so the system border cannot cover the rail.
			DisableFocus: true, DisableResize: true, DisableShadow: true,
			Content: ui.View(panel.View),
		})
		s.overlay = w
		w.OnClose(func(e *mygo.CloseEvent) {
			if !s.exiting {
				e.PreventDefault()
				panel.Dismiss()
			}
		})
		off := mygo.Screen.OnDisplaysChanged(func() {
			if w.IsVisible() {
				s.positionReceiveOverlay()
			}
		})
		w.OnClosed(func() { off(); s.overlay = nil })
	}
	s.positionReceiveOverlay()
	s.overlay.ShowInactive()
}

func (s *nativeShell) positionReceiveOverlay() {
	work := mygo.Screen.PrimaryDisplay().WorkArea
	const margin = 16
	s.overlay.SetBounds(mygo.Rectangle{
		X:     work.X + max(0, work.Width-desktop.ReceiveOverlayWidth-margin),
		Y:     work.Y + max(0, work.Height-desktop.ReceiveOverlayHeight-margin),
		Width: desktop.ReceiveOverlayWidth, Height: desktop.ReceiveOverlayHeight,
	})
}

func (s *nativeShell) HideReceiveOverlay() {
	if s.overlay != nil {
		s.overlay.Hide()
	}
}

func (*nativeShell) WasOpenedAtLogin() bool      { return mygo.App.WasOpenedAtLogin() }
func (*nativeShell) OpenAtLogin() bool           { return mygo.App.OpenAtLogin() }
func (*nativeShell) SetOpenAtLogin(v bool) error { return mygo.App.SetOpenAtLogin(v) }

func (s *nativeShell) Quit() { s.exiting = true; mygo.App.Quit() }
func (s *nativeShell) SyncTray(state desktop.TrayState) {
	item := func(label string, action func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) { action() }}
	}
	login := item("开机自启动", s.resident.ToggleLogin)
	login.Type, login.Checked = mygo.MenuItemCheckbox, state.Login
	menu := mygo.NewMenu([]*mygo.MenuItem{
		item("显示主窗口", s.resident.Show), item(state.Connection, s.resident.ToggleConnection), login,
		item("打开保存目录", s.screen.OpenSaveDirectory), {Type: mygo.MenuItemSeparator}, item("退出", s.resident.RequestQuit),
	})
	s.tray.SetMenu(menu)
}
