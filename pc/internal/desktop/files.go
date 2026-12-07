package desktop

import (
	"os"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FileShell groups the native operations used by file selection, opening and location.
type FileShell interface {
	PickFile() (string, error)
	PickDirectory(current string) (string, error)
	OpenPath(path string) error
	RevealPath(path string)
}

type NativeFiles struct{ Window *mygo.Window }

func (f NativeFiles) PickFile() (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: f.Window, Title: "选择要发送的文件"})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

func (f NativeFiles) PickDirectory(current string) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: f.Window, Title: "选择保存目录", DefaultPath: current, Directory: true})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

func (NativeFiles) OpenPath(path string) error { return mygo.Shell.OpenPath(path) }

func (NativeFiles) RevealPath(path string) { mygo.Shell.ShowItemInFolder(path) }

func (s *Screen) OpenSaveDirectory() {
	path := s.controller.Snapshot().SaveDir
	if s.Files == nil || path == "" {
		return
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		s.setNotice("无法创建保存目录：" + err.Error())
		return
	}
	if err := s.Files.OpenPath(path); err != nil {
		s.setNotice("无法打开保存目录：" + err.Error())
	}
}

func (s *Screen) changeDirectory(path string) {
	if s.Files == nil {
		return
	}
	selected, err := s.Files.PickDirectory(path)
	if err != nil {
		s.setNotice("无法选择保存目录：" + err.Error())
		return
	}
	if selected != "" {
		s.controller.ChangeSaveDir(selected)
	}
}

func (s *Screen) directoryBar() {
	path := func() string { return s.state.Get().SaveDir }
	ui.Row().Style(style.Width(style.Fill), style.Height(32), style.Align(style.Center), style.Padding(0, 12), style.Gap(6),
		style.Background(style.Palette.Surface), style.BorderColor(style.Palette.Border), style.BorderWidth(1, 0, 0, 0)).Children(func() {
		ui.Icon(iconFolder).Style(style.Width(13), style.Height(13), style.TextColor(style.Palette.TextMuted))
		ui.Text("保存目录").Style(style.FontSize(11.5), style.TextColor(style.Palette.TextMuted))
		ui.Text(path).Style(style.FontSize(11.5), style.Grow(1), style.MinWidth(0), style.MaxLines(1)).TruncateStart().Tooltip(path)
		ghostButton("打开").Key("open-dir").Disabled(func() bool { return path() == "" }).OnClick(s.OpenSaveDirectory)
		ghostButton("更改").Key("change-dir").OnClick(func() { s.changeDirectory(path()) })
	})
}
