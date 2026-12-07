package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	mygo.App.SetName("隔空投送")
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	config, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	controller := session.New(serial.System{}, filepath.Join(config, "esp32-airdrop"))
	updater := desktop.NewUpdater(nativeUpdater{})
	screen := desktop.New(controller)
	screen.SetUpdater(updater)
	screen.OpenURL = mygo.Shell.OpenExternal
	diagnostics := &diagnosticsWindow{controller: controller}
	screen.OpenDiagnostics = diagnostics.show
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	var offResume func()
	stop := func() {
		if offResume != nil {
			offResume()
			offResume = nil
		}
		cancel()
		workers.Wait()
	}
	var resident *desktop.Resident
	activate := false
	mygo.App.OnSecondInstance(func([]string, string) {
		if resident == nil {
			activate = true
			return
		}
		resident.Show()
	})
	mygo.App.WhenReady(func() {
		w := mygo.NewWindow(mygo.WindowOptions{Title: "隔空投送", Width: 460, Height: 680, MinWidth: 360, MinHeight: 440, Hidden: true, Content: ui.View(screen.View)})
		tray, err := mygo.NewTray(mygo.TrayOptions{ID: "esp32-airdrop", ToolTip: "隔空投送", Icon: trayIcon})
		if err != nil {
			log.Fatal("无法创建系统托盘：", err)
		}
		shell := &nativeShell{NativeFiles: desktop.NativeFiles{Window: w}, screen: screen, tray: tray}
		resident = desktop.NewResident(screen, shell)
		shell.resident = resident
		tray.OnClick(resident.Show)
		tray.OnRightClick(resident.RefreshLogin)
		w.OnFocus(resident.RefreshLogin)
		w.OnClose(func(e *mygo.CloseEvent) {
			if !shell.exiting && resident.CloseRequested() {
				e.PreventDefault()
			}
		})
		mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
			if e.SessionEnding {
				shell.exiting = true
				return
			}
			if !shell.exiting {
				e.PreventDefault()
				resident.RequestQuit()
			}
		})
		mygo.App.OnQuit(tray.Destroy)
		resident.Start()
		if activate {
			resident.Show()
		}
		workers.Go(func() { controller.Run(ctx) })
		workers.Go(func() { updater.Run(ctx) })
		offResume = mygo.Power.OnResume(updater.NotifyResume)
		workers.Go(func() {
			var pending atomic.Bool
			schedule := func() {
				if pending.CompareAndSwap(false, true) {
					w.Update(func() {
						pending.Store(false)
						resident.Sync()
						diagnostics.invalidate()
					})
				}
			}
			for {
				select {
				case <-ctx.Done():
					return
				case <-controller.LogChanges():
					diagnostics.invalidate()
				case <-controller.Changes():
					schedule()
				case <-updater.Changes():
					schedule()
				}
			}
		})
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) { stop() })
	err = mygo.App.Run()
	stop()
	if err != nil {
		log.Fatal(err)
	}
}
