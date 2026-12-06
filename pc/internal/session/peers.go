package session

import (
	"fmt"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

const (
	refreshObserveList  = 2500 * time.Millisecond
	refreshObserveNames = 5 * time.Second
)

func (r *runtime) setRefreshTimer(d time.Duration) {
	r.stopRefreshTimer()
	r.refreshTimer = time.NewTimer(d)
	r.refreshDeadline = r.refreshTimer.C
}

func (r *runtime) stopRefreshTimer() {
	if r.refreshTimer != nil {
		r.refreshTimer.Stop()
		r.refreshTimer = nil
	}
	r.refreshDeadline = nil
}

func (r *runtime) refreshPeers(forceNames bool) {
	if r.l == nil || r.s.RefreshingPeers || r.s.Active != nil {
		return
	}
	flags := byte(0)
	kind := PeerRefreshList
	if forceNames {
		flags = 1
		kind = PeerRefreshNames
	}
	r.peerRequest = r.l.requestID()
	if err := r.l.write(wire.Frame{Type: wire.RefreshPeers, ID: r.peerRequest, Payload: []byte{flags}}); err != nil {
		r.lost()
		return
	}
	r.s.RefreshingPeers, r.s.PeerRefresh, r.s.RefreshError = true, kind, ""
	if forceNames {
		r.s.PendingNameMACs = legacyPeerMACs(r.s.Peers)
	} else {
		r.s.PendingNameMACs = nil
	}
	r.setRefreshTimer(commandTimeout)
	r.publish(r.s)
}

func legacyPeerMACs(peers []wire.Peer) [][6]byte {
	var macs [][6]byte
	for _, p := range peers {
		if p.Flags&wire.LegacyAirDrop != 0 {
			macs = append(macs, p.MAC)
		}
	}
	return macs
}

func (r *runtime) peerRefreshAck(status byte, detail string) {
	r.peerRequest = 0
	if status != wire.StatusOK {
		r.failRefresh(refreshError(status, detail))
		return
	}
	r.baselinePeers = make(map[[6]byte]string, len(r.s.Peers))
	for _, p := range r.s.Peers {
		r.baselinePeers[p.MAC] = p.Name
	}
	window := refreshObserveList
	if r.s.PeerRefresh == PeerRefreshNames {
		window = refreshObserveNames
		r.pendingNames = make(map[[6]byte]string)
		for _, p := range r.s.Peers {
			if p.Flags&wire.LegacyAirDrop != 0 {
				r.pendingNames[p.MAC] = p.Name
			}
		}
		r.hadTrackedNames = len(r.pendingNames) > 0
		r.s.PendingNameMACs = legacyPeerMACs(r.s.Peers)
		r.publish(r.s)
	}
	r.setRefreshTimer(window)
}

func (r *runtime) observePeerList(peers []wire.Peer) {
	if r.s.PeerRefresh == PeerRefreshIdle || r.peerRequest != 0 {
		return
	}
	switch r.s.PeerRefresh {
	case PeerRefreshList:
		incoming := make(map[[6]byte]struct{}, len(peers))
		var highlighted [][6]byte
		membershipChanged := false
		for _, p := range peers {
			incoming[p.MAC] = struct{}{}
			oldName, existed := r.baselinePeers[p.MAC]
			if !existed {
				membershipChanged = true
				highlighted = append(highlighted, p.MAC)
			} else if p.Name != oldName {
				highlighted = append(highlighted, p.MAC)
			}
		}
		for mac := range r.baselinePeers {
			if _, ok := incoming[mac]; !ok {
				membershipChanged = true
				break
			}
		}
		if len(highlighted) > 0 {
			r.peerHighlightSeq++
			r.s.PeerHighlightSeq = r.peerHighlightSeq
			r.s.HighlightedMACs = highlighted
		}
		if membershipChanged {
			r.clearPeerRefresh()
		}
	case PeerRefreshNames:
		incoming := make(map[[6]byte]wire.Peer, len(peers))
		var highlighted [][6]byte
		discoveredNamedLegacy := false
		for _, p := range peers {
			incoming[p.MAC] = p
			if oldName, ok := r.pendingNames[p.MAC]; ok {
				if p.Name != oldName {
					delete(r.pendingNames, p.MAC)
					highlighted = append(highlighted, p.MAC)
				} else if p.Flags&wire.LegacyAirDrop == 0 {
					delete(r.pendingNames, p.MAC)
				}
			} else if _, existed := r.baselinePeers[p.MAC]; !existed {
				r.baselinePeers[p.MAC] = p.Name
				highlighted = append(highlighted, p.MAC)
				if p.Flags&wire.LegacyAirDrop != 0 {
					if p.Name == "" {
						r.pendingNames[p.MAC] = ""
						r.hadTrackedNames = true
					} else {
						discoveredNamedLegacy = true
					}
				}
			}
		}
		for mac := range r.pendingNames {
			if _, ok := incoming[mac]; !ok {
				delete(r.pendingNames, mac)
			}
		}
		var remaining [][6]byte
		for _, p := range peers {
			if _, ok := r.pendingNames[p.MAC]; ok {
				remaining = append(remaining, p.MAC)
			}
		}
		r.s.PendingNameMACs = remaining
		if len(highlighted) > 0 {
			r.peerHighlightSeq++
			r.s.PeerHighlightSeq = r.peerHighlightSeq
			r.s.HighlightedMACs = highlighted
		}
		if (r.hadTrackedNames || discoveredNamedLegacy) && len(r.pendingNames) == 0 {
			r.clearPeerRefresh()
		}
	}
}

func (r *runtime) refreshTimeout() {
	r.stopRefreshTimer()
	if r.peerRequest != 0 {
		r.peerRequest = 0
		r.failRefresh(refreshError(wire.StatusTimeout, ""))
		return
	}
	if r.s.PeerRefresh != PeerRefreshIdle {
		r.clearPeerRefresh()
		r.publish(r.s)
		return
	}
	if r.s.RefreshError != "" {
		r.s.RefreshError = ""
		r.publish(r.s)
	}
}

func (r *runtime) clearPeerRefresh() {
	r.peerRequest = 0
	r.stopRefreshTimer()
	r.baselinePeers = nil
	r.pendingNames = nil
	r.hadTrackedNames = false
	r.s.RefreshingPeers, r.s.PeerRefresh, r.s.PendingNameMACs = false, PeerRefreshIdle, nil
}

func (r *runtime) failRefresh(message string) {
	r.clearPeerRefresh()
	r.s.RefreshError = message
	if message != "" {
		r.refreshErrorSeq++
		r.s.RefreshErrorSeq = r.refreshErrorSeq
		r.setRefreshTimer(10 * time.Second)
	}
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
		msg = fmt.Sprintf("刷新附近苹果设备失败[状态 %d],请重试。", status)
	}
	if detail != "" {
		msg += " " + detail
	}
	return msg
}
