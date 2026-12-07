package session

import (
	"slices"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

const (
	Receiving = "receive"
	Sending   = "send"
)

type Transfer struct {
	Generation   uint64 // Distinguishes wire IDs reused after a bridge restart.
	ID           uint32
	Direction    string
	Peer         wire.Peer
	Name         string
	FileCount    int
	Bytes, Total uint64
	Rate         float64
	Stage        string
}

// TransferStatus uses the persisted history.json values.
type TransferStatus string

const (
	TransferSucceeded TransferStatus = "success"
	TransferFailed    TransferStatus = "failed"
	TransferCancelled TransferStatus = "cancelled"
)

func (s TransferStatus) Label() string {
	switch s {
	case TransferSucceeded:
		return "成功"
	case TransferFailed:
		return "失败"
	case TransferCancelled:
		return "已取消"
	default:
		return "未知状态"
	}
}

type Outcome struct {
	Transfer
	Status             TransferStatus
	Detail             string
	Paths              []string
	Completed          time.Time
	AutoOpenFolder     bool
	ShowReceiveOverlay bool
}

func cloneTransfer(a *Transfer) *Transfer {
	if a == nil {
		return nil
	}
	v := *a
	return &v
}

// Receive outcomes are discrete events. Changes can coalesce many state
// updates before the window thread runs, including several completed receives.
type receiveEvents struct{ pending []Outcome }

func (c *Controller) WatchReceives() func() (Snapshot, []Outcome) {
	events := &receiveEvents{}
	c.mu.Lock()
	c.receiveEvents = events
	c.mu.Unlock()
	return func() (Snapshot, []Outcome) {
		c.mu.Lock()
		defer c.mu.Unlock()
		results := events.pending
		events.pending = nil
		return c.snapshotLocked(), results
	}
}

func (r *runtime) finishTransfer(status TransferStatus, detail string, paths []string) {
	if r.s.Active == nil {
		return
	}
	out := &Outcome{Transfer: *r.s.Active, Status: status, Detail: detail, Paths: slices.Clone(paths), Completed: time.Now(),
		AutoOpenFolder: r.preferences.AutoOpenFolder, ShowReceiveOverlay: r.preferences.ShowReceiveOverlay}
	r.recordOutcome(out)
	r.s.LastOutcome = out
	r.s.Active = nil
	r.publish(r.s)
}
