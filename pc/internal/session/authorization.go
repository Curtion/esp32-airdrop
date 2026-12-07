package session

import (
	"net"
	"strings"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

// ReceiveRequest describes one ASK. Its generation is kept through the
// reservation and transfer so late clicks cannot act on a reused wire ID.
type ReceiveRequest struct {
	Generation  uint64
	ID          uint32
	Peer        wire.Peer
	Name        string
	FileCount   int
	Total       uint64
	Deadline    time.Time
	resolvePeer bool
}

func (r *runtime) ownsAuthorization(id uint32) bool {
	return r.s.PendingReceive != nil && r.s.PendingReceive.ID == id || r.s.ReservedReceive != nil && r.s.ReservedReceive.ID == id
}

func (r *runtime) clearAuthorization() {
	r.s.PendingReceive, r.s.ReservedReceive, r.askDeadline = nil, nil, nil
}

func (r *runtime) askReceive(f wire.Frame) {
	if f.ID <= 0x80000000 || r.ownsAuthorization(f.ID) {
		return
	}
	if r.s.TransferBusy() {
		r.replyReceive(f.ID, false)
		return
	}
	ask, err := wire.ParseReceiveAsk(f.Payload)
	if err != nil {
		r.abortID(f.ID, wire.StatusInvalidArg)
		return
	}
	peer := wire.Peer{MAC: ask.MAC}
	for _, candidate := range r.s.Peers {
		if candidate.MAC == ask.MAC {
			peer = candidate
			break
		}
	}
	if ask.Sender != "" {
		peer.Name = ask.Sender
	}
	missingName := peer.Name == ""
	if missingName {
		if peer.MAC == [6]byte{} {
			peer.Name = "未知苹果设备"
		} else {
			peer.Name = strings.ToUpper(net.HardwareAddr(peer.MAC[:]).String())
		}
	}
	if ask.Name == "" {
		ask.Name = "未知文件"
	}
	r.clearPeerRefresh()
	r.generation++
	r.s.ReceiveGeneration = r.generation
	req := &ReceiveRequest{Generation: r.generation, ID: f.ID, Peer: peer, Name: ask.Name, FileCount: int(ask.FileCount), Total: ask.Total, Deadline: time.Now().Add(time.Minute), resolvePeer: missingName}
	if r.preferences.ReceiveMode == "auto" {
		r.decideReceive(req, true)
		return
	}
	r.s.PendingReceive = req
	r.askDeadline = time.After(time.Until(req.Deadline))
	r.publish(r.s)
}

func (r *runtime) decideReceive(request *ReceiveRequest, accept bool) {
	r.clearAuthorization()
	if r.replyReceive(request.ID, accept) && accept {
		r.s.ReservedReceive = request
	}
	r.publish(r.s)
}

func (r *runtime) replyReceive(id uint32, accept bool) bool {
	deadline := time.AfterFunc(commandTimeout, r.l.close)
	defer deadline.Stop()
	if err := r.l.write(wire.Frame{Type: wire.RecvAskReply, ID: id, Payload: wire.ReceiveDecisionPayload(accept)}); err != nil {
		r.l.close()
		return false
	}
	return true
}
