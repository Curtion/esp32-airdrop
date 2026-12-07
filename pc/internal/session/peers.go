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

type peerRefreshRuntime struct {
	requestID       uint32
	timer           *time.Timer
	deadline        <-chan time.Time
	baselinePeers   map[[6]byte]string
	baselineFlags   map[[6]byte]byte
	pendingNames    map[[6]byte]string
	hadTrackedNames bool
	highlightSeq    uint64
	errorSeq        uint64
}

func (p *peerRefreshRuntime) setTimer(d time.Duration) {
	p.stopTimer()
	p.timer = time.NewTimer(d)
	p.deadline = p.timer.C
}

func (p *peerRefreshRuntime) stopTimer() {
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	p.deadline = nil
}

func (r *runtime) refreshPeers(forceNames bool) {
	if r.l == nil || r.s.RefreshingPeers() || r.s.TransferBusy() {
		return
	}
	flags := byte(0)
	kind := PeerRefreshList
	if forceNames {
		flags = 1
		kind = PeerRefreshNames
	}
	r.peers.requestID = r.l.requestID()
	if err := r.l.write(wire.Frame{Type: wire.RefreshPeers, ID: r.peers.requestID, Payload: []byte{flags}}); err != nil {
		r.lost()
		return
	}
	r.s.PeerRefresh, r.s.RefreshError = kind, ""
	if forceNames {
		r.s.PendingNameMACs = legacyPeerMACs(r.s.Peers)
	} else {
		r.s.PendingNameMACs = nil
	}
	r.peers.setTimer(commandTimeout)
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
	r.peers.requestID = 0
	if status != wire.StatusOK {
		r.failRefresh(refreshError(status, detail))
		return
	}
	r.peers.baselinePeers = make(map[[6]byte]string, len(r.s.Peers))
	r.peers.baselineFlags = make(map[[6]byte]byte, len(r.s.Peers))
	for _, p := range r.s.Peers {
		r.peers.baselinePeers[p.MAC] = p.Name
		r.peers.baselineFlags[p.MAC] = p.Flags
	}
	window := refreshObserveList
	if r.s.PeerRefresh == PeerRefreshNames {
		window = refreshObserveNames
		r.peers.pendingNames = make(map[[6]byte]string)
		for _, p := range r.s.Peers {
			if p.Flags&wire.LegacyAirDrop != 0 {
				r.peers.pendingNames[p.MAC] = p.Name
			}
		}
		r.peers.hadTrackedNames = len(r.peers.pendingNames) > 0
		r.s.PendingNameMACs = legacyPeerMACs(r.s.Peers)
		r.publish(r.s)
	}
	r.peers.setTimer(window)
}

func (r *runtime) observePeerList(peers []wire.Peer) {
	if r.s.PeerRefresh == PeerRefreshIdle || r.peers.requestID != 0 {
		return
	}
	var highlighted [][6]byte
	done := false
	switch r.s.PeerRefresh {
	case PeerRefreshList:
		incoming := make(map[[6]byte]struct{}, len(peers))
		for _, p := range peers {
			incoming[p.MAC] = struct{}{}
			oldName, existed := r.peers.baselinePeers[p.MAC]
			if !existed {
				done = true
				highlighted = append(highlighted, p.MAC)
			} else if p.Name != oldName {
				r.peers.baselinePeers[p.MAC] = p.Name
				highlighted = append(highlighted, p.MAC)
			}
		}
		for mac := range r.peers.baselinePeers {
			if _, ok := incoming[mac]; !ok {
				done = true
				break
			}
		}
	case PeerRefreshNames:
		incoming := make(map[[6]byte]wire.Peer, len(peers))
		discoveredNamedLegacy := false
		for _, p := range peers {
			incoming[p.MAC] = p
			isLegacy := p.Flags&wire.LegacyAirDrop != 0
			if oldName, ok := r.peers.pendingNames[p.MAC]; ok {
				if p.Name != oldName {
					delete(r.peers.pendingNames, p.MAC)
					r.peers.baselinePeers[p.MAC] = p.Name
					r.peers.baselineFlags[p.MAC] = p.Flags
					highlighted = append(highlighted, p.MAC)
				} else if !isLegacy {
					delete(r.peers.pendingNames, p.MAC)
					r.peers.baselineFlags[p.MAC] = p.Flags
				}
				continue
			}
			oldName, existed := r.peers.baselinePeers[p.MAC]
			oldFlags := r.peers.baselineFlags[p.MAC]
			r.peers.baselinePeers[p.MAC] = p.Name
			r.peers.baselineFlags[p.MAC] = p.Flags
			if !existed {
				highlighted = append(highlighted, p.MAC)
				if isLegacy {
					if p.Name == "" {
						r.peers.pendingNames[p.MAC] = ""
						r.peers.hadTrackedNames = true
					} else {
						discoveredNamedLegacy = true
					}
				}
			} else if p.Name != oldName {
				highlighted = append(highlighted, p.MAC)
				if isLegacy {
					discoveredNamedLegacy = true
				}
			} else if isLegacy && oldFlags&wire.LegacyAirDrop == 0 && p.Name == "" {
				r.peers.pendingNames[p.MAC] = ""
				r.peers.hadTrackedNames = true
			}
		}
		for mac := range r.peers.pendingNames {
			if _, ok := incoming[mac]; !ok {
				delete(r.peers.pendingNames, mac)
			}
		}
		var remaining [][6]byte
		for _, p := range peers {
			if _, ok := r.peers.pendingNames[p.MAC]; ok {
				remaining = append(remaining, p.MAC)
			}
		}
		r.s.PendingNameMACs = remaining
		done = (r.peers.hadTrackedNames || discoveredNamedLegacy) && len(r.peers.pendingNames) == 0
	}
	if len(highlighted) > 0 {
		r.peers.highlightSeq++
		r.s.PeerHighlightSeq = r.peers.highlightSeq
		r.s.HighlightedMACs = highlighted
	}
	if done {
		r.clearPeerRefresh()
	}
}

func (r *runtime) refreshTimeout() {
	r.peers.stopTimer()
	if r.peers.requestID != 0 {
		r.peers.requestID = 0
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
	r.peers.requestID = 0
	r.peers.stopTimer()
	r.peers.baselinePeers = nil
	r.peers.baselineFlags = nil
	r.peers.pendingNames = nil
	r.peers.hadTrackedNames = false
	r.s.PeerRefresh, r.s.PendingNameMACs = PeerRefreshIdle, nil
}

func (r *runtime) failRefresh(message string) {
	r.clearPeerRefresh()
	r.s.RefreshError = message
	if message != "" {
		r.peers.errorSeq++
		r.s.RefreshErrorSeq = r.peers.errorSeq
		r.peers.setTimer(10 * time.Second)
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
		msg = fmt.Sprintf("刷新附近苹果设备失败（状态 %d），请重试。", status)
	}
	if detail != "" {
		msg += " " + detail
	}
	return msg
}
