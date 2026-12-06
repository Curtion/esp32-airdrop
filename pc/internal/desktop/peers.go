package desktop

import (
	"net"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const peerRefreshErrorToastID = "peer-refresh-error"

var peerRowTransition = ui.ElementTransition{
	Duration: 220 * time.Millisecond,
	Ease:     ui.EaseOut,
	Position: true,
	Enter:    &ui.Motion{Opacity: 0, Y: -4, Collapse: true},
	Exit:     &ui.Motion{Opacity: 0, Y: -4, Collapse: true},
}

func (s *Screen) syncRefreshToast(c *ui.Context, state session.Snapshot) {
	if state.Phase != session.Connected || state.RefreshError == "" {
		if s.refreshToastOpen {
			c.CloseToast(peerRefreshErrorToastID)
			s.refreshToastOpen = false
		}
		return
	}
	if state.RefreshErrorSeq != s.seenRefreshErrSeq {
		s.seenRefreshErrSeq = state.RefreshErrorSeq
		s.refreshToastOpen = true
		c.AddToast(ui.Toast{
			ID:      peerRefreshErrorToastID,
			Title:   state.RefreshError,
			Type:    "error",
			Timeout: 5 * time.Second,
		})
	}
}

func (s *Screen) nearby(c *ui.Context, state session.Snapshot) {
	t := c.Theme()
	if state.PeerHighlightSeq > s.seenHighlightSeq {
		s.seenHighlightSeq = state.PeerHighlightSeq
		if s.pendingFlash == nil {
			s.pendingFlash = make(map[[6]byte]bool)
		}
		for _, mac := range state.HighlightedMACs {
			s.pendingFlash[mac] = true
		}
	}
	pendingNames := make(map[[6]byte]bool, len(state.PendingNameMACs))
	for _, mac := range state.PendingNameMACs {
		pendingNames[mac] = true
	}

	busy := state.RefreshingPeers || state.Active != nil
	countDown := len(state.Peers) < s.lastPeerCount
	s.lastPeerCount = len(state.Peers)

	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "附近苹果设备").FontSize(16).FontWeight(600)
		ui.Textf(c, "%d 台", len(state.Peers)).TextColor(t.TextMuted).Grow(1).
			ContentTransition(ui.ContentTransition{Numeric: true, Down: countDown})
		ui.Row(c).Gap(4).AlignItems(ui.Stretch).Children(func() {
			refreshBtn := ui.Button(c.Key("refresh-peers"), "").
				Label("刷新列表").
				Tooltip("立即重新探测附近苹果设备").
				Disabled(busy).
				Busy(state.RefreshingPeers).
				Row().AlignItems(ui.Center).Gap(6)
			refreshBtn.Children(func() {
				if state.RefreshingPeers {
					ui.Spinner(c).Label("正在刷新附近苹果设备")
				}
				ui.Text(c, "刷新列表")
			})
			if refreshBtn.Clicked() {
				s.controller.RefreshPeers(false)
			}
			ui.PopoverMenuButton(c.Key("refresh-more"), "", func(m *ui.Menu) {
				if m.Item("更新名称").Subtitle("忽略缓存，重新读取苹果设备名称").Chosen() {
					s.controller.RefreshPeers(true)
				}
			}, ui.PopoverMenuButtonOptions{
				At:   ui.AnchorBottomEnd,
				Self: ui.AnchorTopEnd,
			}).Label("更多刷新选项").Tooltip("更多刷新选项").Padding(0, 8).Disabled(busy)
		})
	})

	if len(state.Peers) == 0 {
		empty := ui.Column(c.Key("peers-empty")).FillWidth().Padding(16).Gap(6).Background(t.Surface).Border(1, t.Border).
			Busy(state.PeerRefresh == session.PeerRefreshList)
		if state.PeerRefresh == session.PeerRefreshList {
			pulse := empty.Loop("peer-list-pulse", 1100*time.Millisecond, ui.Bounce(ui.EaseInOut))
			if !c.Preferences().ReduceMotion {
				empty.Opacity(0.76 + 0.24*(1-pulse))
			}
			empty.BorderColor(t.Border.Mix(t.Accent, 0.45*pulse))
		}
		empty.Children(func() {
			ui.Text(c, "暂无附近苹果设备").FontSize(14).FontWeight(500)
			ui.Text(c, "请在苹果设备上开启 Wi-Fi 和蓝牙，并在隔空投送设置中允许被发现，然后点击“刷新列表”。").FontSize(13).TextColor(t.TextMuted)
		})
		return
	}

	list := ui.Column(c.Key("peers-list")).FillWidth().Gap(12).
		Busy(state.PeerRefresh == session.PeerRefreshList)
	var listPulse float32
	if state.PeerRefresh == session.PeerRefreshList {
		listPulse = list.Loop("peer-list-pulse", 1100*time.Millisecond, ui.Bounce(ui.EaseInOut))
		if !c.Preferences().ReduceMotion {
			list.Opacity(0.76 + 0.24*(1-listPulse))
		}
	}
	list.Children(func() {
		for _, peer := range state.Peers {
			s.peerRow(c.Key(net.HardwareAddr(peer.MAC[:]).String()), peer, state.Active != nil, pendingNames[peer.MAC], listPulse)
		}
	})
	hint := "将单个文件拖到苹果设备上即可发送。"
	if state.Active != nil {
		hint = "传输进行中，完成后可再发送。"
	}
	ui.Text(c, hint).TextColor(t.TextMuted).FontSize(12)
}

var fileOffer = transfer.DropOptions{Formats: []transfer.Format{transfer.FileList}, Operations: transfer.Copy}

func (s *Screen) peerRow(c *ui.Context, peer wire.Peer, busy, pendingName bool, listPulse float32) {
	t := c.Theme()
	row := ui.ButtonBase(c).Label("向 "+peer.DisplayName()+" 发文件").Disabled(busy).DimDisabled(false).Busy(pendingName).
		FillWidth().AlignItems(ui.Center).Gap(10).Padding(12).Background(t.Surface).Border(1, t.Border).
		Transition(peerRowTransition)

	if s.pendingFlash[peer.MAC] {
		delete(s.pendingFlash, peer.MAC)
		row.Jump("peer-highlight", 1)
	}
	flash := row.AnimateTo("peer-highlight", 0, ui.Animation{
		Duration:  600 * time.Millisecond,
		Ease:      ui.EaseOut,
		NonMotion: true,
	})

	_, dataOver := ui.DataDragOver(row, fileOffer)
	dragging := dataOver || row.FileDragOver()
	switch {
	case dragging:
		row.BorderColor(t.Accent).Background(t.Surface.Mix(t.Accent, 0.09))
	case flash > 0.01:
		row.BorderColor(t.Border.Mix(t.Accent, flash)).Background(t.Surface.Mix(t.Accent, 0.12*flash))
	case listPulse > 0.01:
		row.BorderColor(t.Border.Mix(t.Accent, 0.35*listPulse))
	}

	row.Children(func() {
		signalMeter(c, peer.RSSI)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, peer.DisplayName()).
					FontSize(14).FontWeight(500).MaxLines(1).MinWidth(0).Shrink(1).
					Tooltip(peer.DisplayName()).
					ContentTransition(ui.ContentTransition{Morph: true})
				if pendingName {
					ui.Spinner(c).Label("正在更新 " + peer.DisplayName() + " 的名称")
				}
			})
			service := "尚未发现投送服务"
			if peer.Flags&wire.LegacyAirDrop != 0 {
				service = "隔空投送"
			} else if peer.Flags&wire.Prepair != 0 {
				service = "仅新协议广播"
			}
			ui.Text(c, service).FontSize(12).TextColor(t.TextMuted)
		})
		ui.Textf(c, "%d dBm", peer.RSSI).Font("Consolas").FontSize(12).TextAlign(ui.End).TextColor(t.TextMuted)
		sendColor := t.Accent
		if busy {
			sendColor = t.TextMuted
		}
		ui.Text(c, "发文件").FontSize(13).TextColor(sendColor)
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
	box := ui.Box(c).Size(20, 18).AccessHidden(true)
	canvas := *ui.Local(box, "signal", func() *ui.Canvas { return ui.NewCanvas(40, 36) })
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		canvas.Draw(p, func(cp *ui.Painter) {
			for i, threshold := range [...]int8{-100, -80, -67, -55} {
				color := t.Border
				if rssi >= threshold {
					color = t.Accent
				}
				height := float32(8 + 8*i)
				cp.Fill(ui.Rect{X: float32(i * 10), Y: 34 - height, W: 7, H: height}, color, 1)
			}
		})
		p.Image(canvas.Bitmap(), r, ui.Contain)
	})
}
