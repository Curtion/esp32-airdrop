package main

import (
	_ "embed"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/egoist/mygo"
)

//go:embed tray.png
var trayIcon []byte

type nativeShell struct {
	desktop.NativeFiles
	tray     *mygo.Tray
	resident *desktop.Resident
	screen   *desktop.Screen
	exiting  bool
}

func (s *nativeShell) ShowMain() {
	if s.Window.IsMinimized() {
		s.Window.Restore()
	}
	s.Window.Show()
	s.Window.Focus()
	s.Window.Invalidate()
}

func (s *nativeShell) HideMain() { s.Window.Hide() }
func (s *nativeShell) Foreground() bool {
	return s.Window.IsVisible() && s.Window.IsFocused() && !s.Window.IsMinimized()
}

func (*nativeShell) WasOpenedAtLogin() bool      { return mygo.App.WasOpenedAtLogin() }
func (*nativeShell) OpenAtLogin() bool           { return mygo.App.OpenAtLogin() }
func (*nativeShell) SetOpenAtLogin(v bool) error { return mygo.App.SetOpenAtLogin(v) }
func (*nativeShell) Notify(title, body string, click func()) error {
	n := mygo.NewNotification(mygo.NotificationOptions{Title: title, Body: body})
	if click != nil {
		n.OnClick(click)
	}
	return n.Show()
}

func (s *nativeShell) Quit() { s.exiting = true; mygo.App.Quit() }
func (s *nativeShell) SyncTray(state desktop.TrayState) {
	item := func(label string, action func()) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) { action(); s.Window.Invalidate() }}
	}
	login := item("开机自启动", s.resident.ToggleLogin)
	login.Type, login.Checked = mygo.MenuItemCheckbox, state.Login
	menu := mygo.NewMenu([]*mygo.MenuItem{
		item("显示主窗口", s.resident.Show), item(state.Connection, s.resident.ToggleConnection), login,
		item("打开保存目录", s.screen.OpenSaveDirectory), {Type: mygo.MenuItemSeparator}, item("退出", s.resident.RequestQuit),
	})
	s.tray.SetMenu(menu)
}
