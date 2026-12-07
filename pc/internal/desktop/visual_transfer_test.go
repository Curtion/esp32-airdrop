package desktop_test

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

// Leave the transfer active for the caller's screenshot. All progress comes
// from USB frames, including the bytes actually consumed by the sending peer.
func visualTransfer(t *testing.T, c *session.Controller, tt *windowTester, b *simulator.Bridge, sending bool) {
	t.Helper()
	const total = 48 << 10
	const name = "桥接器 测量记录.csv"
	var id uint32
	emit := func(kind byte, payload []byte) {
		t.Helper()
		if err := b.Emit(wire.Frame{Type: kind, ID: id, Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}

	if sending {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, make([]byte, total), 0600); err != nil {
			t.Fatal(err)
		}
		row, ok := tt.Find("向 书房 Mac mini 发文件")
		if !ok || !tt.DropFiles(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2}, path) {
			t.Fatal("无法将文件拖至书房 Mac mini")
		}
		id = waitVisualSendFrame(t, b, wire.SendStart).ID
		emit(wire.CmdAck, []byte{wire.StatusOK, 0})
		emit(wire.SendState, []byte{wire.SendTransferring, wire.StatusOK})
		credit := binary.LittleEndian.AppendUint64(nil, total)
		emit(wire.SendCredit, binary.LittleEndian.AppendUint64(credit, 0))
		waitVisualSendFrame(t, b, wire.SendEnd)
		emit(wire.SendCredit, binary.LittleEndian.AppendUint64(credit, total/2))
	} else {
		id = 0x80000001
		begin := binary.LittleEndian.AppendUint16([]byte{2, 3, 4, 5, 6, 7}, 1)
		begin = binary.LittleEndian.AppendUint64(begin, 0) // Unknown archive length.
		beginReceive(t, b, c, id, binary.LittleEndian.AppendUint64(begin, total))
		// Send the prefix of a stored DVZip block with one regular CPIO file.
		header := fmt.Sprintf("07070700000100000110064400000000000000000100000000000000000%06o%011o%s\x00", len(name)+1, total, name)
		data := make([]byte, total/2)
		binary.BigEndian.PutUint32(data, 0x80000000|uint32(len(header)+total))
		copy(data[4:], header)
		for offset := 0; offset < len(data); offset += wire.MaxPayload {
			emit(wire.RecvData, data[offset:min(offset+wire.MaxPayload, len(data))])
		}
	}

	waitText(t, c, tt, "24.0 KiB", "48.0 KiB", "50%", "取消")
	until := time.After(3 * time.Second)
	for {
		a := c.Snapshot().Active
		if a != nil && a.Bytes == total/2 && a.Rate > 0 {
			tt.syncFrame()
			return
		}
		select {
		case <-c.Changes():
		case <-until:
			t.Fatalf("未获取活动传输速率，窗口内容 %v", tt.Texts())
		}
	}
}

func waitVisualSendFrame(t *testing.T, b *simulator.Bridge, kind byte) wire.Frame {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, frame := range b.Received() {
			if frame.Type == kind {
				return frame
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("未收到发送帧 %#x", kind)
	return wire.Frame{}
}

func TestTransferNumbersStayAlignedAtMinimumWidth(t *testing.T) {
	ports := simulator.New()
	bridge := ports.Add(serial.Port{Name: "COM7", Serial: "test"}, "桥接器")
	c, tt := startDisplay(t, ports)
	tt.Resize(360, 440)
	tt.SetDark(false)
	waitText(t, c, tt, "已同步")
	const id = 0x80000001
	emit := func(kind byte, data []byte) {
		t.Helper()
		if err := bridge.Emit(wire.Frame{Type: kind, ID: id, Payload: data}); err != nil {
			t.Fatal(err)
		}
	}
	c.ChangeSaveDir(t.TempDir())
	begin := binary.LittleEndian.AppendUint16([]byte{2, 3, 4, 5, 6, 7}, 1)
	const total = (1 << 20) - 1
	begin = binary.LittleEndian.AppendUint64(begin, total)
	beginReceive(t, bridge, c, id, binary.LittleEndian.AppendUint64(begin, total))

	// Valid stored DVZip + CPIO prefix so streaming decode stays active while measuring alignment.
	const fileName = "sample.bin"
	cpioLen := total - 4
	fileLen := cpioLen - (76 + len(fileName) + 1)
	prefix := binary.BigEndian.AppendUint32(nil, 0x80000000|uint32(cpioLen))
	prefix = append(prefix, fmt.Sprintf("07070700000100000110064400000000000000000100000000000000000%06o%011o%s\x00", len(fileName)+1, fileLen, fileName)...)
	payload := make([]byte, total)
	copy(payload, prefix)

	// Use the ink at the right of each reading, not its layout box: a
	// left-aligned string in a fixed-width box would otherwise pass.
	rightInk := func(box ui.Rect) int {
		t.Helper()
		img := tt.Image()
		for x := int(box.X+box.W) - 1; x >= int(box.X); x-- {
			for y := int(box.Y); y < int(box.Y+box.H); y++ {
				if img.RGBAAt(x, y).R < 100 {
					return x
				}
			}
		}
		t.Fatalf("传输读数区域 %v 没有可见数字", box)
		return 0
	}
	var baseline [3]int
	var sent int
	for i, sample := range []struct {
		bytes           int
		amount, percent string
	}{
		{1000, "1000 B", "0%"},
		{total - 100, "1023.9 KiB", "99%"},
	} {
		for sent < sample.bytes {
			n := min(wire.MaxPayload, sample.bytes-sent)
			emit(wire.RecvData, payload[sent:sent+n])
			sent += n
		}
		waitText(t, c, tt, sample.amount, sample.percent)
		var rate ui.Rect
		for _, label := range tt.Texts() {
			if strings.HasSuffix(label, "/s") {
				rate, _ = tt.Find(label)
				break
			}
		}
		if rate.W == 0 {
			t.Fatal("缺少传输速率")
		}
		amount, ok := tt.Find(sample.amount)
		if !ok {
			t.Fatal("缺少独立的已传字节读数", sample.amount)
		}
		if amount.Y != rate.Y || amount.H != rate.H {
			t.Fatalf("字节与速率没有保持单行：%v、%v", amount, rate)
		}
		preceding := rate
		preceding.X, preceding.W = 0, rate.X
		edges := [3]int{rightInk(amount), rightInk(preceding), rightInk(rate)}
		if i == 0 {
			baseline = edges
		} else if edges != baseline {
			t.Fatalf("已传字节、百分比与速率右边界随字数移动：%v → %v", baseline, edges)
		}
	}
}
