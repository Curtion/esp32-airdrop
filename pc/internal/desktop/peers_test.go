package desktop_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

func TestAppleDevicesFollowFullSnapshots(t *testing.T) {
	ports := simulator.New()
	port := serial.Port{Name: "COM7", Serial: "A"}
	b := ports.Add(port, "桌边桥接器")
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "已同步")
	// A named traditional AirDrop advertiser, then an unnamed PREPAIR advertiser.
	snapshot := append([]byte{2, 2, 3, 4, 5, 6, 7, 216, 3, 6}, "客厅"...)
	snapshot = append(snapshot, 2, 3, 4, 5, 0xab, 0xcd, 175, 2, 0)
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: snapshot}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "附近苹果设备", "2 台", "客厅", "未命名苹果设备 (AB:CD)", "仅新协议广播", "-40 dBm", "-81 dBm", "单个文件")

	renamed := append([]byte{1, 2, 3, 4, 5, 0xab, 0xcd, 200, 1, 6}, "书房"...)
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: renamed}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "1 台", "书房", "-56 dBm")
	if tt.HasText("客厅") || tt.HasText("未命名苹果设备") || tt.HasText("仅新协议广播") {
		t.Fatalf("replaced entries remain visible: %q", tt.Texts())
	}
	ports.Remove(port)
	waitText(t, c, tt, "未检测到桥接器")
	if tt.HasText("书房") {
		t.Fatal("lost session retained a visible Apple device")
	}
}

func waitRefresh(t *testing.T, b *simulator.Bridge, flags byte) wire.Frame {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		for _, frame := range b.Received() {
			if frame.Type == wire.RefreshPeers && bytes.Equal(frame.Payload, []byte{flags}) && frame.ID != 0 {
				return frame
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("missing REFRESH_PEERS flags=%d", flags)
	return wire.Frame{}
}

func TestRefreshEmptyListAndRequestNewNames(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桌边桥接器")
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "0 台", "Wi-Fi", "蓝牙", "允许被发现", "刷新")
	if err := tt.Click("刷新"); err != nil {
		t.Fatal(err)
	}
	refresh := waitRefresh(t, b, 0)
	if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: refresh.ID, Payload: []byte{0, 0}}); err != nil {
		t.Fatal(err)
	}
	// Receiving the full list after the ACK makes the name action available.
	snapshot := append([]byte{1, 2, 3, 4, 5, 6, 7, 216, 1, 3}, "Mac"...)
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: snapshot}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "Mac", "重新查名")
	if err := tt.Click("重新查名"); err != nil {
		t.Fatal(err)
	}
	names := waitRefresh(t, b, 1)
	if names.ID == refresh.ID {
		t.Fatal("refresh requests reused a request ID")
	}
}

func TestRefreshErrorsPreserveNearbyDevicesAndAllowRetry(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桌边桥接器")
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "已同步")
	p := append([]byte{1, 2, 3, 4, 5, 6, 7, 216, 1, 3}, "Mac"...)
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: p}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "Mac")
	if err := tt.Click("刷新"); err != nil {
		t.Fatal(err)
	}
	refresh := waitRefresh(t, b, 0)
	if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: refresh.ID + 1, Payload: []byte{3, 0}}); err != nil {
		t.Fatal(err)
	}
	if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: refresh.ID, Payload: []byte{5, 0}}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "传输结束后", "Mac", "1 台")
	if err := tt.Click("重新查名"); err != nil {
		t.Fatal(err)
	}
	names := waitRefresh(t, b, 1)
	if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: names.ID, Payload: append([]byte{3, 10}, "bad option"...)}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "参数", "bad option", "Mac")
	if tt.HasText("传输结束后") {
		t.Fatalf("a previous error remained: %q", tt.Texts())
	}
}
