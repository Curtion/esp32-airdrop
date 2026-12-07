package desktop

import (
	"fmt"
	"slices"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	st "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const peerRefreshErrorToastID = "peer-refresh-error"

type peerFeedback struct {
	seenRefreshErrSeq uint64
	refreshToastOpen  bool
	flashSeq          uint64
	flashed           map[[6]byte]bool
}

var peerRowTransition = ui.Animate(&ui.Transition{
	Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut},
	Position:  true,
})

var peerEmptyTransition = ui.Animate(&ui.Transition{
	Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut},
	Opacity:   true,
})

func (s *Screen) syncPeerFeedback(c *ui.Context, state session.Snapshot) {
	if state.Phase != session.Connected {
		s.peerUI.flashed = nil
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
		c.AddToast(ui.Toast{ID: peerRefreshErrorToastID, Title: state.RefreshError, Type: "error", Timeout: 5 * time.Second})
	}
}

func (s *Screen) nearby(c *ui.Context, state func() session.Snapshot) {
	t, p := st.Palette, controlPalette
	busy := func() bool {
		v := state()
		return v.RefreshingPeers() || v.TransferBusy()
	}
	refreshing := func() bool { return state().RefreshingPeers() }
	listRefresh := func() bool { return state().PeerRefresh == session.PeerRefreshList }
	count := func() int { return len(state().Peers) }
	buttonStyle := st.Of(st.Align(st.Center), st.Justify(st.Center), st.Radius(4), st.TextColor(t.TextMuted),
		st.Hover(st.Background(p.Hover), st.TextColor(t.Text)), st.Pressed(st.Background(p.Pressed), st.TextColor(t.Text)))
	ui.Row().Style(st.Width(st.Fill), st.Gap(6), st.Align(st.Center)).Children(func() {
		ui.Text("附近苹果设备").Style(st.FontSize(12.5), st.FontWeight(600))
		ui.Box().Style(st.Height(18), st.Padding(0, 6), st.Align(st.Center), st.Justify(st.Center),
			st.Background(t.Surface), st.BorderWidth(1), st.BorderColor(t.Border), st.Radius(9)).Children(func() {
			ui.Text(func() string { return fmt.Sprintf("%d 台", count()) }).Style(st.FontSize(11), st.TextColor(t.TextMuted), st.FontFeatures("tnum")).
				ContentTransition(ui.ContentTransition{Numeric: true, Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut}})
		})
		ui.Spacer()
		ui.Row().Style(st.Gap(2), st.Align(st.Center)).Children(func() {
			ui.ButtonBase().Key("refresh-peers").Label("刷新列表").Tooltip("立即重新探测附近苹果设备").Disabled(busy).Busy(refreshing).
				Style(buttonStyle, st.Height(22), st.Padding(0, 7), st.Direction(st.Horizontal), st.Gap(4)).
				OnClick(func() { s.controller.RefreshPeers(false) }).Children(func() {
				ui.Show(refreshing, func() { ui.Spinner().Style(st.Width(11), st.Height(11)).Label("正在刷新附近苹果设备") }, func() {
					ui.Icon(iconRefresh).Style(st.Width(12), st.Height(12))
				})
				ui.Text("刷新列表").Style(st.FontSize(11.5))
			})
			ui.ButtonBase().Key("refresh-more").Label("更多刷新选项").Tooltip("更多刷新选项").Disabled(busy).
				Style(buttonStyle, st.Width(22), st.Height(22)).Children(func() {
				ui.Icon(iconChevronDown).Style(st.Width(12), st.Height(12))
			}).PopoverMenuButton(func(m *ui.Menu) {
				m.Item("更新名称").Subtitle("重新读取苹果设备名称").OnClick(func() { s.controller.RefreshPeers(true) })
			}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideBottom, Align: st.End}})
		})
	})
	pulse := ui.NewAnimated(0, ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut, NonMotion: true})
	ui.Watch(func() session.PeerRefreshKind {
		v := state()
		if v.TransferBusy() {
			return session.PeerRefreshIdle
		}
		return v.PeerRefresh
	}, func(kind, _ session.PeerRefreshKind) {
		if kind == session.PeerRefreshList {
			pulse.Play([]ui.Keyframe{{Value: 0}, {At: 1100 * time.Millisecond, Value: 1, Ease: ui.Bounce(ui.EaseInOut)}}, ui.KeyframeOptions{Repeat: ui.RepeatForever})
		} else if ui.Untrack(state).TransferBusy() {
			pulse.Jump(0)
		} else {
			pulse.Set(0)
		}
	})
	content := ui.Column().Key("peers-content").Busy(listRefresh).Style(st.Width(st.Fill), st.Opacity(func() float32 {
		if c.Preferences().ReduceMotion || state().TransferBusy() {
			return 1
		}
		return 1 - 0.24*pulse.Get()
	}))
	content.Children(func() {
		ui.Show(func() bool { return count() == 0 }, func() {
			ui.Column().Key("peers-empty").Style(st.Width(st.Fill), st.Padding(10, 12), st.Gap(4), st.Background(t.Surface), st.BorderWidth(1),
				st.BorderColor(func() st.Color {
					theme := c.Theme()
					return theme.Border.Mix(theme.Accent, 0.45*pulse.Get())
				}), st.Radius(6),
				peerEmptyTransition, st.Enter(st.Opacity(0)), st.Exit(st.Opacity(0))).Children(func() {
				ui.Text("暂无附近苹果设备").Style(st.FontSize(13), st.FontWeight(600))
				ui.Text("请在苹果设备上开启 Wi-Fi 和蓝牙，并在隔空投送设置中允许被发现，然后点击“刷新列表”。").Style(st.FontSize(12), st.TextColor(t.TextMuted))
			})
		}, func() {
			cols := func() int {
				if c.Size().Get().Width < 395 || count() == 1 {
					return 1
				}
				return 2
			}
			grid := func() {
				ui.Box().Style(st.Columns(func() st.TrackList { return st.Repeat(cols(), st.Fr(1)) }), st.Gap(6), st.Width(st.Fill)).Children(func() {
					ui.ForStore(func() []wire.Peer { return state().Peers }, func(peer wire.Peer) [6]byte { return peer.MAC }, func(peer *ui.Store[wire.Peer]) {
						s.peerRow(c, peer, state, pulse)
					})
				})
			}
			ui.Show(func() bool { return (cols() == 2 && count() > 4) || (cols() == 1 && count() > 3) }, func() {
				ui.ScrollView().Key("peers-scroll").Style(st.Width(st.Fill), st.Height(140)).Children(grid)
			}, grid)
		})
	})
	ui.Show(func() bool { return count() > 0 }, func() {
		ui.Text(func() string {
			v := state()
			switch {
			case v.PendingReceive != nil:
				return "有待确认的接收请求，处理后可再发送。"
			case v.ReservedReceive != nil:
				return "正在等待接收，完成后可再发送。"
			case v.Active != nil:
				return "传输进行中，完成后可再发送。"
			}
			return "将单个文件拖到苹果设备上即可发送。"
		}).Style(st.TextColor(t.TextMuted), st.FontSize(11))
	})
}

var fileOffer = transfer.DropOptions{Formats: []transfer.Format{transfer.FileList}, Operations: transfer.Copy}

func (s *Screen) peerRow(c *ui.Context, peer *ui.Store[wire.Peer], state func() session.Snapshot, pulse *ui.Animated) {
	t, p := st.Palette, controlPalette
	mac := peer.Peek().MAC
	name := func() string { return peer.Get().DisplayName() }
	busy := func() bool { return state().TransferBusy() }
	pending := func() bool { return slices.Contains(state().PendingNameMACs, mac) }
	dragging := ui.NewSignal(false)
	flash := ui.NewAnimated(0, ui.Animation{Duration: 600 * time.Millisecond, Ease: ui.EaseOut, NonMotion: true})
	ui.Watch(func() uint64 {
		v := state()
		if v.TransferBusy() || !slices.Contains(v.HighlightedMACs, mac) {
			return 0
		}
		return v.PeerHighlightSeq
	}, func(seq, _ uint64) {
		if seq == 0 {
			if ui.Untrack(busy) {
				flash.Jump(0)
			}
			return
		}
		if s.peerUI.flashSeq != seq || s.peerUI.flashed == nil {
			s.peerUI.flashSeq = seq
			s.peerUI.flashed = make(map[[6]byte]bool)
		}
		if s.peerUI.flashed[mac] {
			return
		}
		s.peerUI.flashed[mac] = true
		flash.Jump(1)
		flash.Set(0)
	})
	hover, press := ui.NewSignal(false), ui.NewSignal(false)
	type rowColors struct{ border, background st.Color }
	colors := ui.NewMemo(func() rowColors {
		switch {
		case busy():
			return rowColors{t.Border, t.Surface}
		case dragging.Get():
			return rowColors{t.Accent, p.AccentSoft}
		case flash.Get() > 0.01:
			theme := c.Theme()
			return rowColors{theme.Border.Mix(theme.Accent, flash.Get()), theme.Surface.Mix(theme.Accent, 0.12*flash.Get())}
		case pulse.Get() > 0.01:
			theme := c.Theme()
			return rowColors{theme.Border.Mix(theme.Accent, 0.35*pulse.Get()), t.Surface}
		case press.Get():
			return rowColors{p.AccentBorder, p.Hover}
		case hover.Get():
			return rowColors{p.AccentBorder, t.Surface}
		default:
			return rowColors{t.Border, t.Surface}
		}
	})
	row := ui.ButtonBase().Label(func() string { return "向 " + name() + " 发文件" }).Disabled(busy).DimDisabled(false).Busy(pending).
		OnHover(hover.Set).OnPress(press.Set).
		Style(st.Direction(st.Vertical), st.Width(st.Fill), st.Gap(4), st.Padding(7, 9), st.Radius(6),
			st.Background(func() st.Color { return colors.Get().background }), st.BorderWidth(1),
			st.BorderColor(func() st.Color { return colors.Get().border }), peerRowTransition,
			st.Enter(st.Opacity(0), st.Y(-4)), st.Exit(st.Opacity(0), st.Y(-4), st.Collapse(true)))
	row.Children(func() {
		ui.Row().Style(st.Width(st.Fill), st.Align(st.Center), st.Gap(6)).Children(func() {
			signalMeter(c, peer)
			ui.Text(name).Style(st.FontSize(12.5), st.FontWeight(500), st.MaxLines(1), st.Grow(1), st.MinWidth(0)).Tooltip(name).
				ContentTransition(ui.ContentTransition{Morph: true, Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut}})
			ui.Show(pending, func() {
				ui.Spinner().Style(st.Width(11), st.Height(11)).Label(func() string { return "正在更新 " + name() + " 的名称" })
			})
		})
		ui.Row().Style(st.Width(st.Fill), st.Align(st.Center), st.Gap(6)).Children(func() {
			ui.Text(func() string {
				flags := peer.Get().Flags
				switch {
				case flags&wire.LegacyAirDrop != 0:
					return "隔空投送"
				case flags&wire.Prepair != 0:
					return "仅新协议广播"
				default:
					return "尚未发现投送服务"
				}
			}).Style(st.FontSize(11), st.TextColor(t.TextMuted), st.Grow(1), st.MinWidth(0), st.MaxLines(1))
			ui.Text(func() string { return fmt.Sprintf("%d dBm", peer.Get().RSSI) }).Style(st.Font("Consolas"), st.FontSize(11), st.TextColor(t.TextMuted))
			ui.Text(func() string {
				if !busy() && dragging.Get() {
					return "松手发送"
				}
				return "发文件"
			}).Style(st.FontSize(11), st.FontWeight(500), st.TextColor(t.Accent), st.When(busy, st.TextColor(t.TextMuted)))
		})
	})
	send := func(paths []string) {
		if len(paths) > 0 {
			s.setNotice("")
			s.controller.SendFiles(peer.Peek(), paths)
		}
	}
	row.OnFileDrop(send).OnFileDragOver(dragging.Set).OnDataDrop(fileOffer, func(drop transfer.Drop) {
		files, err := drop.Data.Files()
		if err != nil {
			s.setNotice("无法读取拖入的文件，请重新选择")
			return
		}
		send(files)
	}).OnDataDragOver(func(_ transfer.Offer, over bool) { dragging.Set(over) }).OnClick(func() {
		if s.Files == nil {
			return
		}
		path, err := s.Files.PickFile()
		if err != nil {
			s.setNotice("无法选择文件：" + err.Error())
			return
		}
		if path != "" {
			send([]string{path})
		}
	})
}

func signalMeter(c *ui.Context, peer *ui.Store[wire.Peer]) {
	t, p := st.Palette, controlPalette
	box := ui.Box().Style(st.Width(16), st.Height(14)).AccessHidden(true)
	canvas := ui.NewCanvas(32, 28)
	ui.Effect(func() {
		_ = peer.Get().RSSI
		_ = c.Theme()
		box.Repaint()
	})
	box.Draw(func(painter *ui.Painter, r ui.Rect) {
		rssi := peer.Peek().RSSI
		canvas.Draw(painter, func(cp *ui.Painter) {
			for i, threshold := range [...]int8{-100, -80, -67, -55} {
				color := p.BorderStrong
				if rssi >= threshold {
					color = t.Accent
				}
				h := float32(7 + 6*i)
				cp.Fill(ui.Rect{X: float32(i * 8), Y: 26 - h, W: 5.5, H: h}, color, 1.5)
			}
		})
		painter.Image(canvas.Bitmap(), r, ui.Contain)
	})
}
