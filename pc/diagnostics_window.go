package main

import (
	"sync/atomic"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

type diagnosticsWindow struct {
	current    atomic.Pointer[openDiagnostics]
	controller *session.Controller
}

type openDiagnostics struct {
	window  *mygo.Window
	view    *desktop.Diagnostics
	pending atomic.Bool
}

func (d *diagnosticsWindow) show() {
	if current := d.current.Load(); current != nil {
		w := current.window
		if w.IsMinimized() {
			w.Restore()
		}
		w.Show()
		w.Focus()
		return
	}
	var w *mygo.Window
	view := desktop.NewDiagnostics(d.controller, func(text string) error {
		return mygo.Clipboard.Write(transfer.TextData(text))
	}, func() (string, error) {
		return mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent: w, Title: "导出桥接器日志", DefaultPath: "桥接器日志.txt",
			Filters: []mygo.FileFilter{{Name: "文本文件", Extensions: []string{"txt"}}},
		})
	})
	w = mygo.NewWindow(mygo.WindowOptions{
		Title: "桥接器诊断", Width: 760, Height: 540, MinWidth: 680, MinHeight: 460,
		Content: ui.View(view.View),
	})
	current := &openDiagnostics{window: w, view: view}
	d.current.Store(current)
	d.controller.SetDiagnosticsOpen(true)
	w.OnClosed(func() {
		if d.current.CompareAndSwap(current, nil) {
			d.controller.SetDiagnosticsOpen(false)
		}
	})
}

func (d *diagnosticsWindow) invalidate() {
	current := d.current.Load()
	if current == nil || !current.pending.CompareAndSwap(false, true) {
		return
	}
	current.window.Update(func() {
		current.pending.Store(false)
		if d.current.Load() == current {
			current.view.Sync()
		}
	})
}
