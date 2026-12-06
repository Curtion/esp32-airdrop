package main

import (
	"sync/atomic"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// Creation and destruction run on the UI thread. The session reader only
// needs the current window to request a coalesced redraw.
type diagnosticsWindow struct {
	current    atomic.Pointer[mygo.Window]
	controller *session.Controller
}

func (d *diagnosticsWindow) show() {
	if w := d.current.Load(); w != nil {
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
	d.current.Store(w)
	d.controller.SetDiagnosticsOpen(true)
	w.OnClosed(func() {
		d.current.Store(nil)
		d.controller.SetDiagnosticsOpen(false)
	})
}

func (d *diagnosticsWindow) invalidate() {
	if w := d.current.Load(); w != nil {
		w.Invalidate()
	}
}
