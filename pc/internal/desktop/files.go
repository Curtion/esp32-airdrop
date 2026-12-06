package desktop

import (
	"os"

	"github.com/egoist/mygo"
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
		s.notice = "无法创建保存目录：" + err.Error()
		return
	}
	if err := s.Files.OpenPath(path); err != nil {
		s.notice = "无法打开保存目录：" + err.Error()
	}
}

func (s *Screen) changeDirectory(path string) {
	if s.Files == nil {
		return
	}
	selected, err := s.Files.PickDirectory(path)
	if err != nil {
		s.notice = "无法选择保存目录：" + err.Error()
		return
	}
	if selected != "" {
		s.controller.ChangeSaveDir(selected)
	}
}

func (s *Screen) directoryBar(c *ui.Context, path string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(32).AlignItems(ui.Center).Padding(0, 12).Gap(6).
		Background(t.Surface).BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconFolder).Size(13, 13).TextColor(t.TextMuted)
		ui.Text(c, "保存目录").FontSize(11.5).TextColor(t.TextMuted)
		ui.Text(c, path).FontSize(11.5).TextColor(t.Text).Grow(1).MinWidth(0).MaxLines(1).TruncateStart().Tooltip(path)
		if ghostButton(c.Key("open-dir"), "打开", path == "").Clicked() {
			s.OpenSaveDirectory()
		}
		if ghostButton(c.Key("change-dir"), "更改", false).Clicked() {
			s.changeDirectory(path)
		}
	})
}
