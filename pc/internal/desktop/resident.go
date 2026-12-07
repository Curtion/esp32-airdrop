package desktop

import "github.com/Curtion/esp32-airdrop/pc/internal/session"

// ResidentShell is the desktop boundary shared by the window and the tray.
type ResidentShell interface {
	FileShell
	WasOpenedAtLogin() bool
	OpenAtLogin() bool
	SetOpenAtLogin(bool) error
	ShowMain()
	HideMain()
	ShowReceiveOverlay(*ReceiveOverlay)
	HideReceiveOverlay()
	SyncTray(TrayState)
	Quit()
	Relaunch()
}

type TrayState struct {
	Connection string
	Login      bool
}

// Resident handles native menu and window callbacks on the UI thread.
type Resident struct {
	quitRejections uint64
	receives       func() (session.Snapshot, []session.Outcome)
	screen         *Screen
	shell          ResidentShell
	overlay        *ReceiveOverlay
	login          bool
	loginError     string
	quitting       bool
	relaunch       bool
	tray           TrayState
}

func NewResident(screen *Screen, shell ResidentShell) *Resident {
	r := &Resident{screen: screen, shell: shell, receives: screen.controller.WatchReceives()}
	r.overlay = newReceiveOverlay(r)
	screen.Files, screen.resident = shell, r
	return r
}

// Start is called with a hidden window, after the tray has been created.
func (r *Resident) Start() {
	r.RefreshLogin()
	if !r.shell.WasOpenedAtLogin() {
		r.Show()
	}
}

func (r *Resident) Show() { r.shell.ShowMain() }
func (r *Resident) CloseRequested() bool {
	if r.quitting {
		return false
	}
	r.shell.HideMain()
	return true
}

func (r *Resident) Sync() {
	state, outcomes := r.receives()
	r.screen.sync(state)
	for _, out := range outcomes {
		if out.AutoOpenFolder && out.Status == session.TransferSucceeded && len(out.Paths) > 0 {
			r.shell.RevealPath(out.Paths[0])
		}
	}
	r.overlay.sync(state, outcomes)
	if r.screen.updater != nil && r.screen.updater.TakeAutoRelaunch() && !state.TransferBusy() {
		r.RequestRelaunch()
	}
	if state.QuitReady && !r.quitting {
		r.quitting = true
		if r.relaunch {
			r.shell.Relaunch()
		} else {
			r.shell.Quit()
		}
		return
	}
	if state.QuitRejections != r.quitRejections {
		r.quitRejections = state.QuitRejections
		if r.relaunch {
			r.relaunch = false
		} else {
			r.RequestQuit()
		}
	}
	tray := TrayState{Connection: "连接桥接器", Login: r.login}
	if state.Phase == session.Connected {
		tray.Connection = "断开桥接器"
	}
	if r.tray != tray {
		r.tray = tray
		r.shell.SyncTray(tray)
	}
}

func (r *Resident) RefreshLogin() { r.login = r.shell.OpenAtLogin(); r.Sync() }
func (r *Resident) ToggleLogin()  { r.setLogin(!r.shell.OpenAtLogin()) }
func (r *Resident) setLogin(value bool) {
	err := r.shell.SetOpenAtLogin(value)
	r.login = r.shell.OpenAtLogin()
	r.loginError = ""
	if err != nil || r.login != value {
		r.loginError = "未能更改开机自启动，请检查系统启动应用设置"
		if err != nil {
			r.loginError += "：" + err.Error()
		}
		r.screen.setNotice(r.loginError)
		r.Show()
	}
	// A native checkbox changes before its callback, including when the
	// registry write fails. Reapply the value read back from the system.
	r.tray = TrayState{}
	r.Sync()
}

func (r *Resident) ToggleConnection() {
	state := r.screen.controller.Snapshot()
	switch state.Phase {
	case session.Connected:
		r.screen.RequestDisconnect()
		if r.screen.confirmDisconnect.Peek() {
			r.Show()
		}
	case session.Choosing:
		r.Show()
	default:
		r.screen.controller.Connect()
	}
}

func (r *Resident) RequestQuit() {
	if r.quitting {
		return
	}
	r.relaunch = false
	s := r.screen
	if a := s.controller.Snapshot().Active; a != nil {
		s.settingsOpen.Set(false)
		s.confirmDisconnect.Set(false)
		s.confirmedTransfer = a
		s.confirmQuit.Set(true)
		r.Show()
		return
	}
	s.controller.CloseSession(nil, true)
}

// RequestRelaunch gracefully closes the USB session and restarts into the
// installed update, refusing to interrupt an active transfer or authorization.
func (r *Resident) RequestRelaunch() {
	if r.quitting {
		return
	}
	if r.screen.controller.Snapshot().TransferBusy() {
		return
	}
	r.relaunch = true
	r.screen.controller.CloseSessionIfIdle()
}
