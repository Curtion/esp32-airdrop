package desktop_test

import (
	"bytes"
	"image/color"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

func waitBusy(t *testing.T, c *session.Controller, tt *windowTester, name string, want bool) {
	t.Helper()
	expiry := time.NewTimer(3 * time.Second)
	defer expiry.Stop()
	for {
		tt.syncFrame()
		if info, ok := tt.AccessNamed(name); ok && info.Busy == want {
			return
		}
		select {
		case <-c.Changes():
		case <-expiry.C:
			info, ok := tt.AccessNamed(name)
			t.Fatalf("waiting for %q busy=%v, got ok=%v info=%+v", name, want, ok, info)
		}
	}
}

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
	waitText(t, c, tt, "附近苹果设备", "2", "客厅", "未命名苹果设备 (AB:CD)", "仅新协议")
	if tt.HasText("隔空投送") || tt.HasText("-40 dBm") || tt.HasText("单个文件") || tt.HasExactText("发文件") {
		t.Fatalf("redundant peer copy remains visible when idle: %q", tt.Texts())
	}
	row, ok := tt.Find("向 客厅 发文件")
	if !ok {
		t.Fatal("missing named peer row")
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	waitText(t, c, tt, "发文件")
	tt.MoveTo(ui.Point{})

	renamed := append([]byte{1, 2, 3, 4, 5, 0xab, 0xcd, 200, 1, 6}, "书房"...)
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: renamed}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "1", "书房")
	if tt.HasText("客厅") || tt.HasText("未命名苹果设备") || tt.HasText("仅新协议") {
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
	waitText(t, c, tt, "0", "开启隔空投送后点“刷新”", "刷新")
	if tt.HasText("重新查名") {
		t.Fatalf("legacy button label still displayed: %q", tt.Texts())
	}
	if err := tt.Click("刷新"); err != nil {
		t.Fatal(err)
	}
	refresh := waitRefresh(t, b, 0)
	if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: refresh.ID, Payload: []byte{0, 0}}); err != nil {
		t.Fatal(err)
	}
	// After ACK, the list refresh keeps spinning until the list changes or the window expires.
	waitBusy(t, c, tt, "刷新", true)
	if !tt.FrameRequested() {
		t.Fatal("expected active animation frames during list refresh")
	}
	if info, ok := tt.AccessNamed("刷新"); !ok || !info.Disabled {
		t.Fatalf("expected 刷新 disabled during observation, got ok=%v info=%+v", ok, info)
	}
	if info, ok := tt.AccessNamed("更多刷新选项"); !ok || !info.Disabled {
		t.Fatalf("expected 更多刷新选项 disabled during observation, got ok=%v info=%+v", ok, info)
	}

	// Receiving a newly discovered Apple device ends list refresh early.
	snapshot := append([]byte{2, 2, 3, 4, 5, 6, 7, 216, 1, 3}, "Mac"...)
	snapshot = append(snapshot, 2, 3, 4, 5, 0xab, 0xcd, 175, 2, 0)
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: snapshot}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "Mac", "仅新协议")
	waitBusy(t, c, tt, "刷新", false)

	// Open the compact menu and trigger "更新名称".
	refreshRect, okA := tt.Find("刷新")
	moreRect, okB := tt.Find("更多刷新选项")
	if !okA || !okB || refreshRect.H != moreRect.H {
		t.Fatalf("refresh split buttons height mismatch: refresh=%v more=%v", refreshRect, moreRect)
	}
	if err := tt.Click("更多刷新选项"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("更新名称"); err != nil {
		t.Fatal(err)
	}
	names := waitRefresh(t, b, 1)
	if names.ID == refresh.ID {
		t.Fatal("refresh requests reused a request ID")
	}
	if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: names.ID, Payload: []byte{0, 0}}); err != nil {
		t.Fatal(err)
	}
	// Only the legacy AirDrop peer gets a per-row name spinner, not the PREPAIR-only peer.
	waitBusy(t, c, tt, "向 Mac 发文件", true)
	if info, ok := tt.AccessNamed("向 未命名苹果设备 (AB:CD) 发文件"); !ok || info.Busy {
		t.Fatalf("PREPAIR-only peer should not show a name lookup spinner: ok=%v info=%+v", ok, info)
	}

	// Once Mac's name updates, both the row spinner and main spinner clear early.
	newName := "书房 Mac"
	renamed := append([]byte{2, 2, 3, 4, 5, 6, 7, 216, 1, byte(len(newName))}, newName...)
	renamed = append(renamed, 2, 3, 4, 5, 0xab, 0xcd, 175, 2, 0)
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: renamed}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, newName)
	waitBusy(t, c, tt, "刷新", false)
	if info, ok := tt.AccessNamed("向 书房 Mac 发文件"); !ok || info.Busy {
		t.Fatalf("name spinner stayed visible after name updated: ok=%v info=%+v", ok, info)
	}
	// Highlight flash should still be animating right after update and settle after 600ms.
	if !tt.FrameRequested() {
		t.Fatal("expected highlight transition animation after name update")
	}
	tt.Advance(700 * time.Millisecond)
	tt.syncFrame()
	if tt.FrameRequested() {
		t.Fatal("highlight animation did not settle after 700ms")
	}
}

func TestRefreshErrorsShowToastPreserveNearbyDevicesAndAllowRetry(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桌边桥接器")
	c, tt := startDisplay(t, ports)
	waitText(t, c, tt, "已同步")
	p := append([]byte{1, 2, 3, 4, 5, 6, 7, 216, 1, 3}, "Mac"...)
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: p}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "Mac")
	headerBefore, ok := tt.Find("附近苹果设备")
	if !ok {
		t.Fatal("missing nearby heading")
	}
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
	waitText(t, c, tt, "传输结束后", "Mac", "1")
	// Error Toast must not shift the main section heading vertically.
	if headerAfter, _ := tt.Find("附近苹果设备"); headerAfter != headerBefore {
		t.Fatalf("error toast shifted heading from %v to %v", headerBefore, headerAfter)
	}
	if err := tt.Click("更多刷新选项"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("更新名称"); err != nil {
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

	// Disconnecting clears the open error toast immediately.
	if err := tt.Click("断开"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "串口已释放")
	if tt.HasText("bad option") {
		t.Fatalf("error toast stayed visible after disconnect: %q", tt.Texts())
	}
}

func TestManualRefreshHighlightsUpdatedRowBorderAndAllowsEmptyNameRefresh(t *testing.T) {
	ports := simulator.New()
	b := ports.Add(serial.Port{Name: "COM7", Serial: "A"}, "桌边桥接器")
	c, tt := startDisplay(t, ports)
	c.SetTheme("light")
	waitText(t, c, tt, "0", "刷新")

	// Empty list still allows "更新名称" via the dropdown menu.
	if err := tt.Click("更多刷新选项"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("更新名称"); err != nil {
		t.Fatal(err)
	}
	req := waitRefresh(t, b, 1)
	if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{0, 0}}); err != nil {
		t.Fatal(err)
	}
	waitBusy(t, c, tt, "刷新", true)

	// Newly discovered named legacy peer finishes the round early and flashes SignalBlue.
	name := "书房 Mac"
	snapshot := append([]byte{1, 2, 3, 4, 5, 6, 7, 216, 1, byte(len(name))}, name...)
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: snapshot}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, name)
	waitBusy(t, c, tt, "刷新", false)

	// Keep the pointer off the row so the hover border does not mask the flash.
	tt.MoveTo(ui.Point{})
	// Advance past the 220ms row enter transition while still inside the 600ms highlight flash.
	tt.Advance(250 * time.Millisecond)
	tt.syncFrame()
	row, ok := tt.Find("向 书房 Mac 发文件")
	if !ok || row.W == 0 || row.H == 0 {
		t.Fatalf("missing peer row bounds: ok=%v rect=%v", ok, row)
	}
	flashing := tt.Image().RGBAAt(int(row.X), int(row.Y+row.H/2))
	normalBorder := color.RGBA{0xe1, 0xe5, 0xe9, 0xff}
	if flashing == normalBorder || flashing.G <= flashing.R {
		t.Fatalf("expected MineralTeal-tinted border while flashing, got %v (normal %v)", flashing, normalBorder)
	}

	// After the 600ms flash finishes, border settles back to normal hairline.
	tt.Advance(500 * time.Millisecond)
	tt.syncFrame()
	settled := tt.Image().RGBAAt(int(row.X), int(row.Y+row.H/2))
	if settled != normalBorder {
		t.Fatalf("border did not settle back to normal hairline: got %v want %v", settled, normalBorder)
	}

	// Starting a transfer mid-flash clears the highlight immediately.
	if err := tt.Click("更多刷新选项"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("更新名称"); err != nil {
		t.Fatal(err)
	}
	req = waitRefresh(t, b, 1)
	if err := b.Emit(wire.Frame{Type: wire.CmdAck, ID: req.ID, Payload: []byte{0, 0}}); err != nil {
		t.Fatal(err)
	}
	waitBusy(t, c, tt, "向 书房 Mac 发文件", true)
	renamed := "书房 MacBook"
	if err := b.Emit(wire.Frame{Type: wire.PeerList, Payload: append([]byte{1, 2, 3, 4, 5, 6, 7, 216, 1, byte(len(renamed))}, renamed...)}); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, renamed)
	var begin [24]byte
	copy(begin[:6], []byte{2, 3, 4, 5, 6, 7})
	beginReceive(t, b, c, 0x80000001, begin[:])
	waitText(t, c, tt, "接收中")
	row, ok = tt.Find("向 书房 MacBook 发文件")
	if !ok {
		t.Fatal("missing peer row during receive")
	}
	if border := tt.Image().RGBAAt(int(row.X), int(row.Y+row.H/2)); border != normalBorder {
		t.Fatalf("transfer start did not clear highlight flash: got %v want %v", border, normalBorder)
	}
}
