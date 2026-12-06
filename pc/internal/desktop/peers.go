package desktop

import (
	"net"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func (s *Screen) nearby(c *ui.Context, state session.Snapshot) {
	t := c.Theme()
	if state.RefreshError != "" {
		ui.Text(c, state.RefreshError).Role(ui.RoleStatus).TextColor(t.Text).FillWidth()
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "附近苹果设备").FontSize(16).FontWeight(600)
		ui.Textf(c, "%d 台", len(state.Peers)).TextColor(t.TextMuted).Grow(1)
		if ui.Button(c, "重新查名").Disabled(state.RefreshingPeers || state.Active != nil).Clicked() {
			s.controller.RefreshPeers(true)
		}
		if ui.Button(c, "刷新").Disabled(state.RefreshingPeers || state.Active != nil).Clicked() {
			s.controller.RefreshPeers(false)
		}
	})
	if len(state.Peers) == 0 {
		ui.Column(c).FillWidth().Padding(16).Gap(6).Background(t.Surface).Border(1, t.Border).Children(func() {
			ui.Text(c, "暂无附近苹果设备").FontSize(14).FontWeight(500)
			ui.Text(c, "请在苹果设备上开启 Wi-Fi 和蓝牙，并在隔空投送设置中允许被发现，然后点击“刷新”。").FontSize(13).TextColor(t.TextMuted)
		})
		return
	}
	for _, peer := range state.Peers {
		s.peerRow(c.Key(net.HardwareAddr(peer.MAC[:]).String()), peer, state.Active != nil)
	}
	hint := "将单个文件拖到苹果设备上即可发送。"
	if state.Active != nil {
		hint = "传输进行中，完成后可再发送。"
	}
	ui.Text(c, hint).TextColor(t.TextMuted).FontSize(12)
}

var fileOffer = transfer.DropOptions{Formats: []transfer.Format{transfer.FileList}, Operations: transfer.Copy}

func (s *Screen) peerRow(c *ui.Context, peer wire.Peer, busy bool) {
	t := c.Theme()
	row := ui.ButtonBase(c).Label("向 "+peer.DisplayName()+" 发文件").Disabled(busy).DimDisabled(false).
		FillWidth().AlignItems(ui.Center).Gap(10).Padding(12).Background(t.Surface).Border(1, t.Border)
	if _, over := ui.DataDragOver(row, fileOffer); over || row.FileDragOver() {
		row.BorderColor(t.Accent).Background(t.Surface.Mix(t.Accent, 0.09))
	}
	row.Children(func() {
		signalMeter(c, peer.RSSI)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, peer.DisplayName()).FontSize(14).FontWeight(500).MaxLines(1).Tooltip(peer.DisplayName())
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
