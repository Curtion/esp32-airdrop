package session

import (
	"fmt"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

func (r *runtime) refreshPeers(forceNames bool) {
	if r.l == nil || r.peerRequest != 0 || r.s.Active != nil {
		return
	}
	flags := byte(0)
	if forceNames {
		flags = 1
	}
	r.peerRequest = r.l.requestID()
	if err := r.l.write(wire.Frame{Type: wire.RefreshPeers, ID: r.peerRequest, Payload: []byte{flags}}); err != nil {
		r.lost()
		return
	}
	r.s.RefreshingPeers, r.s.RefreshError = true, ""
	r.refreshDeadline = time.After(commandTimeout)
	r.publish(r.s)
}

func (r *runtime) finishRefresh(message string) {
	r.peerRequest = 0
	r.refreshDeadline = nil
	if message != "" {
		r.refreshDeadline = time.After(10 * time.Second)
	}
	r.s.RefreshingPeers, r.s.RefreshError = false, message
	r.publish(r.s)
}

func refreshError(status byte, detail string) string {
	var msg string
	switch status {
	case wire.StatusOK:
		return ""
	case wire.StatusBusy:
		msg = "桥接器正在传输文件，请在传输结束后刷新。"
	case wire.StatusTimeout:
		msg = "刷新附近苹果设备超时，请重试。"
	case wire.StatusUnknownType, wire.StatusUnsupportedVersion:
		msg = "桥接器不支持刷新命令，请核对固件版本。"
	case wire.StatusInvalidArg:
		msg = "桥接器拒绝刷新参数，请核对固件版本。"
	default:
		msg = fmt.Sprintf("刷新附近苹果设备失败（状态 %d），请重试。", status)
	}
	if detail != "" {
		msg += " " + detail
	}
	return msg
}
