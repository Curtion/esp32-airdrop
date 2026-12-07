package desktop

import (
	"fmt"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
)

// ResidentShell is the desktop boundary shared by the window and the tray.
type ResidentShell interface {
	FileShell
	WasOpenedAtLogin() bool
	OpenAtLogin() bool
	SetOpenAtLogin(bool) error
	ShowMain()
	HideMain()
	Foreground() bool
	Notify(title, body string, click func()) error
	SyncTray(TrayState)
	Quit()
}

type TrayState struct {
	Connection string
	Login      bool
}

// Resident handles native menu and window callbacks on the UI thread.
type Resident struct {
	quitRejections uint64
	receives       func() []session.Outcome
	screen         *Screen
	shell          ResidentShell
	login          bool
	loginError     string
	quitting       bool
	tray           TrayState
}

func NewResident(screen *Screen, shell ResidentShell) *Resident {
	r := &Resident{screen: screen, shell: shell, receives: screen.controller.WatchReceives()}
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
	state := r.screen.controller.Snapshot()
	r.screen.sync(state)
	if state.QuitReady && !r.quitting {
		r.quitting = true
		r.shell.Quit()
		return
	}
	if state.QuitRejections != r.quitRejections {
		r.quitRejections = state.QuitRejections
		r.RequestQuit()
	}
	outcomes := r.receives()
	if len(outcomes) > 0 && state.ReceiveNotifications && !r.shell.Foreground() {
		for _, out := range outcomes {
			r.notify(out)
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

func (r *Resident) notify(out session.Outcome) {
	title := "接收失败"
	body := out.Detail
	var click func()
	if out.Status == session.TransferSucceeded && len(out.Paths) > 0 {
		title, body = "接收完成", out.Name
		if len(out.Paths) > 1 {
			body = fmt.Sprintf("%s 等 %d 个文件", body, len(out.Paths))
		}
		path := out.Paths[0]
		click = func() {
			if err := r.shell.OpenPath(path); err != nil {
				r.screen.setNotice("无法打开接收的文件：" + err.Error())
				r.Show()
			}
		}
	} else if out.Status == session.TransferCancelled {
		title = "接收已中止"
	}
	if err := r.shell.Notify(title, out.Peer.DisplayName()+" · "+body, click); err != nil {
		r.screen.setNotice("无法显示接收通知：" + err.Error())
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
