package desktop

import (
	"fmt"
	"net"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const peerRefreshErrorToastID = "peer-refresh-error"

type peerFeedback struct {
	seenHighlightSeq  uint64
	pendingFlash      map[[6]byte]bool
	seenRefreshErrSeq uint64
	refreshToastOpen  bool
	lastCount         int
	countDecreased    bool
	lastRefreshKind   session.PeerRefreshKind
	pulseRound        uint64
}

type peerPulseLoopKey struct{ round uint64 }

var peerRowTransition = ui.ElementTransition{
	Duration: 220 * time.Millisecond,
	Ease:     ui.EaseOut,
	Position: true,
	Enter:    &ui.Motion{Opacity: 0, Y: -4},
	Exit:     &ui.Motion{Opacity: 0, Y: -4, Collapse: true},
}

var peerEmptyTransition = ui.ElementTransition{
	Duration: 200 * time.Millisecond,
	Ease:     ui.EaseOut,
	Enter:    &ui.Motion{Opacity: 0},
	Exit:     &ui.Motion{Opacity: 0},
}

func (s *Screen) syncPeerFeedback(c *ui.Context, state session.Snapshot) {
	if state.PeerRefresh == session.PeerRefreshList && s.peerUI.lastRefreshKind != session.PeerRefreshList {
		s.peerUI.pulseRound++
	}
	s.peerUI.lastRefreshKind = state.PeerRefresh

	if state.PeerHighlightSeq > s.peerUI.seenHighlightSeq {
		s.peerUI.seenHighlightSeq = state.PeerHighlightSeq
		if state.Phase == session.Connected && state.Active == nil {
			if s.peerUI.pendingFlash == nil {
				s.peerUI.pendingFlash = make(map[[6]byte]bool)
			}
			for _, mac := range state.HighlightedMACs {
				s.peerUI.pendingFlash[mac] = true
			}
		}
	}
	if state.Phase != session.Connected || state.Active != nil {
		s.peerUI.pendingFlash = nil
	}
	if state.Phase != session.Connected || state.RefreshError == "" {
		if s.peerUI.refreshToastOpen {
			c.CloseToast(peerRefreshErrorToastID)
			s.peerUI.refreshToastOpen = false
		}
		return
	}
	if state.RefreshErrorSeq != s.peerUI.seenRefreshErrSeq {
		s.peerUI.seenRefreshErrSeq = state.RefreshErrorSeq
		s.peerUI.refreshToastOpen = true
		c.AddToast(ui.Toast{
			ID:      peerRefreshErrorToastID,
			Title:   state.RefreshError,
			Type:    "error",
			Timeout: 5 * time.Second,
		})
	}
}

func (s *Screen) peerListPulse(c *ui.Context, el ui.Element, active, interrupted bool) float32 {
	if interrupted {
		return el.Jump("peer-list-pulse", 0)
	}
	var target float32
	if active {
		target = el.Loop(peerPulseLoopKey{s.peerUI.pulseRound}, 1100*time.Millisecond, ui.Bounce(ui.EaseInOut))
	}
	pulse := el.AnimateTo("peer-list-pulse", target, ui.Animation{
		Duration:  180 * time.Millisecond,
		Ease:      ui.EaseOut,
		NonMotion: true,
	})
	if pulse > 0.005 && !c.Preferences().ReduceMotion {
		el.Opacity(1 - 0.24*pulse)
	}
	return pulse
}

func (s *Screen) nearby(c *ui.Context, state session.Snapshot) {
	t := c.Theme()
	p := uiPalette(t)
	pendingNames := make(map[[6]byte]bool, len(state.PendingNameMACs))
	for _, mac := range state.PendingNameMACs {
		pendingNames[mac] = true
	}

	refreshing := state.RefreshingPeers()
	busy := refreshing || state.Active != nil
	if len(state.Peers) != s.peerUI.lastCount {
		s.peerUI.countDecreased = len(state.Peers) < s.peerUI.lastCount
		s.peerUI.lastCount = len(state.Peers)
	}

	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "附近苹果设备").FontSize(12.5).FontWeight(600)
		ui.Box(c).Height(18).Padding(0, 6).Center().Background(t.Surface).Border(1, t.Border).Radius(9).Children(func() {
			ui.Textf(c, "%d 台", len(state.Peers)).FontSize(11).TextColor(t.TextMuted).FontFeatures("tnum").
				ContentTransition(ui.ContentTransition{Numeric: true, Down: s.peerUI.countDecreased})
		})
		ui.Spacer(c)
		ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
			refreshBtn := ui.ButtonBase(c.Key("refresh-peers")).
				Label("刷新列表").
				Tooltip("立即重新探测附近苹果设备").
				Disabled(busy).
				Busy(refreshing).
				Height(22).Padding(0, 7).Radius(4).
				Row().AlignItems(ui.Center).Gap(4)
			fg := t.TextMuted
			if !busy {
				switch {
				case refreshBtn.Pressed():
					refreshBtn.Background(p.Pressed)
					fg = t.Text
				case refreshBtn.Hovered():
					refreshBtn.Background(p.Hover)
					fg = t.Text
				}
			}
			refreshBtn.Children(func() {
				if refreshing {
					ui.Spinner(c).Size(11, 11).Label("正在刷新附近苹果设备")
				} else {
					ui.Icon(c, iconRefresh).Size(12, 12).TextColor(fg)
				}
				ui.Text(c, "刷新列表").FontSize(11.5).TextColor(fg)
			})
			if refreshBtn.Clicked() {
				s.controller.RefreshPeers(false)
			}

			moreBtn := ui.ButtonBase(c.Key("refresh-more")).
				Label("更多刷新选项").
				Tooltip("更多刷新选项").
				Disabled(busy).
				Size(22, 22).Center().Radius(4)
			moreFG := t.TextMuted
			if !busy {
				switch {
				case moreBtn.Pressed():
					moreBtn.Background(p.Pressed)
					moreFG = t.Text
				case moreBtn.Hovered():
					moreBtn.Background(p.Hover)
					moreFG = t.Text
				}
			}
			moreBtn.Children(func() {
				ui.Icon(c, iconChevronDown).Size(12, 12).TextColor(moreFG)
			})
			moreBtn.PopoverMenuButton(func(m *ui.Menu) {
				if m.Item("更新名称").Subtitle("忽略缓存，重新读取苹果设备名称").Chosen() {
					s.controller.RefreshPeers(true)
				}
			}, ui.PopoverMenuButtonOptions{
				At:   ui.AnchorBottomEnd,
				Self: ui.AnchorTopEnd,
			})
		})
	})

	// Keep one persistent container across 0 <-> N peers so ElementTransition
	// animates entering/exiting cleanly.
	content := ui.Column(c.Key("peers-content")).FillWidth().
		Busy(state.PeerRefresh == session.PeerRefreshList)
	listPulse := s.peerListPulse(c, content, state.PeerRefresh == session.PeerRefreshList, state.Active != nil)
	content.Children(func() {
		if len(state.Peers) == 0 {
			empty := ui.Column(c.Key("peers-empty")).FillWidth().Padding(10, 12).Gap(4).
				Background(t.Surface).Border(1, t.Border).Radius(6).
				Transition(peerEmptyTransition)
			if listPulse > 0.01 {
				empty.BorderColor(t.Border.Mix(t.Accent, 0.45*listPulse))
			}
			empty.Children(func() {
				ui.Text(c, "暂无附近苹果设备").FontSize(13).FontWeight(600)
				ui.Text(c, "请在苹果设备上开启 Wi-Fi 和蓝牙，并在隔空投送设置中允许被发现，然后点击“刷新列表”。").FontSize(12).TextColor(t.TextMuted)
			})
			return
		}
		width, _ := c.Size()
		cols := 2
		if width < 395 || len(state.Peers) == 1 {
			cols = 1
		}
		renderGrid := func() {
			ui.Grid(c).Columns(cols).Gap(6).FillWidth().Children(func() {
				for _, peer := range state.Peers {
					s.peerRow(c.Key(net.HardwareAddr(peer.MAC[:]).String()), peer, state.Active != nil, pendingNames[peer.MAC], listPulse)
				}
			})
		}
		if (cols == 2 && len(state.Peers) > 4) || (cols == 1 && len(state.Peers) > 3) {
			ui.Scroll(c.Key("peers-scroll")).FillWidth().Height(140).Children(renderGrid)
		} else {
			renderGrid()
		}
	})
	if len(state.Peers) == 0 {
		return
	}
	hint := "将单个文件拖到苹果设备上即可发送。"
	if state.Active != nil {
		hint = "传输进行中，完成后可再发送。"
	}
	ui.Text(c, hint).TextColor(t.TextMuted).FontSize(11)
}

var fileOffer = transfer.DropOptions{Formats: []transfer.Format{transfer.FileList}, Operations: transfer.Copy}

func (s *Screen) peerRow(c *ui.Context, peer wire.Peer, busy, pendingName bool, listPulse float32) {
	t := c.Theme()
	p := uiPalette(t)
	row := ui.ButtonBase(c).Label("向 "+peer.DisplayName()+" 发文件").Disabled(busy).DimDisabled(false).Busy(pendingName).
		Column().FillWidth().Gap(4).Padding(7, 9).Background(t.Surface).Border(1, t.Border).Radius(6).
		Transition(peerRowTransition)

	var flash float32
	if busy {
		row.Jump("peer-highlight", 0)
	} else {
		if s.peerUI.pendingFlash[peer.MAC] {
			delete(s.peerUI.pendingFlash, peer.MAC)
			row.Jump("peer-highlight", 1)
		}
		flash = row.AnimateTo("peer-highlight", 0, ui.Animation{
			Duration:  600 * time.Millisecond,
			Ease:      ui.EaseOut,
			NonMotion: true,
		})
	}

	_, dataOver := ui.DataDragOver(row, fileOffer)
	dragging := dataOver || row.FileDragOver()
	switch {
	case dragging:
		row.BorderColor(t.Accent).Background(p.AccentSoft)
	case flash > 0.01:
		row.BorderColor(t.Border.Mix(t.Accent, flash)).Background(t.Surface.Mix(t.Accent, 0.12*flash))
	case listPulse > 0.01:
		row.BorderColor(t.Border.Mix(t.Accent, 0.35*listPulse))
	case !busy && row.Pressed():
		row.BorderColor(p.AccentBorder).Background(p.Hover)
	case !busy && row.Hovered():
		row.BorderColor(p.AccentBorder)
	}

	row.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			signalMeter(c, peer.RSSI)
			ui.Text(c, peer.DisplayName()).
				FontSize(12.5).FontWeight(500).MaxLines(1).Grow(1).MinWidth(0).
				Tooltip(peer.DisplayName()).
				ContentTransition(ui.ContentTransition{Morph: true})
			if pendingName {
				ui.Spinner(c).Size(11, 11).Label("正在更新 " + peer.DisplayName() + " 的名称")
			}
		})
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			service := "尚未发现投送服务"
			if peer.Flags&wire.LegacyAirDrop != 0 {
				service = "隔空投送"
			} else if peer.Flags&wire.Prepair != 0 {
				service = "仅新协议广播"
			}
			ui.Text(c, service).FontSize(11).TextColor(t.TextMuted).Grow(1).MinWidth(0).MaxLines(1)
			ui.Textf(c, "%d dBm", peer.RSSI).Font("Consolas").FontSize(11).TextColor(t.TextMuted)
			sendColor := t.Accent
			if busy {
				sendColor = t.TextMuted
			}
			sendLabel := "发文件"
			if dragging {
				sendLabel = "松手发送"
			}
			ui.Text(c, sendLabel).FontSize(11).FontWeight(500).TextColor(sendColor)
		})
	})

	// Windows OLE and the host's plain file-drop events both carry all paths.
	paths := row.DroppedFiles()
	if dropped, ok := ui.DropData(row, fileOffer); ok {
		files, err := dropped.Data.Files()
		if err != nil {
			s.notice = "无法读取拖入的文件，请重新选择"
			return
		}
		paths = files
	}
	if len(paths) > 0 {
		s.notice = ""
		s.controller.SendFiles(peer, paths)
	} else if row.Clicked() && s.Files != nil {
		file, err := s.Files.PickFile()
		if err != nil {
			s.notice = "无法选择文件：" + err.Error()
			return
		}
		if file != "" {
			s.notice = ""
			s.controller.SendFiles(peer, []string{file})
		}
	}
}

func signalMeter(c *ui.Context, rssi int8) {
	t := c.Theme()
	p := uiPalette(t)
	box := ui.Box(c).Size(16, 14).AccessHidden(true)
	canvas := *ui.Local(box, "signal", func() *ui.Canvas { return ui.NewCanvas(32, 28) })
	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		canvas.Draw(painter, func(cp *ui.Painter) {
			for i, threshold := range [...]int8{-100, -80, -67, -55} {
				color := p.BorderStrong
				if rssi >= threshold {
					color = t.Accent
				}
				height := float32(7 + 6*i)
				cp.Fill(ui.Rect{X: float32(i * 8), Y: 26 - height, W: 5.5, H: height}, color, 1.5)
			}
		})
		painter.Image(canvas.Bitmap(), r, ui.Contain)
	})
}

var _ = fmt.Sprintf
