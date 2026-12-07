package desktop

import (
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/egoist/mygo/ui"
)

const (
	ReceiveOverlayWidth  = 332
	ReceiveOverlayHeight = 134
)

type overlayStage uint8

const (
	overlayHidden overlayStage = iota
	overlayAsk
	overlayProgress
	overlayDone
	overlayFailed
)

type overlayContent struct {
	session.Transfer
	stage    overlayStage
	deadline time.Time
	detail   string
	path     string
}

// ReceiveOverlay belongs to the resident and is shared with one native panel.
type ReceiveOverlay struct {
	resident  *Resident
	content   *ui.Signal[overlayContent]
	dismissed uint64
}

func newReceiveOverlay(r *Resident) *ReceiveOverlay {
	return &ReceiveOverlay{resident: r, content: ui.NewSignal(overlayContent{})}
}

func (o *ReceiveOverlay) sync(s session.Snapshot, results []session.Outcome) {
	o.set(o.next(s, results))
}

func (o *ReceiveOverlay) next(s session.Snapshot, results []session.Outcome) overlayContent {
	if s.ReceiveGeneration == 0 || s.ReceiveGeneration == o.dismissed {
		return overlayContent{}
	}
	if req := s.PendingReceive; req != nil {
		return overlayContent{stage: overlayAsk, deadline: req.Deadline, Transfer: requestTransfer(req)}
	}
	if !s.ShowReceiveOverlay {
		return overlayContent{}
	}
	if req := s.ReservedReceive; req != nil {
		return overlayContent{stage: overlayProgress, Transfer: requestTransfer(req)}
	}
	if a := s.Active; a != nil && a.Direction == session.Receiving {
		return overlayContent{stage: overlayProgress, Transfer: *a}
	}
	// A later ASK (even one already withdrawn) retires every older result.
	if len(results) > 0 {
		out := results[len(results)-1]
		if out.Generation == s.ReceiveGeneration && out.ShowReceiveOverlay {
			if out.Status != session.TransferSucceeded {
				return overlayContent{stage: overlayFailed, Transfer: out.Transfer, detail: out.Detail}
			}
			if !out.AutoOpenFolder && len(out.Paths) > 0 {
				return overlayContent{stage: overlayDone, Transfer: out.Transfer, path: out.Paths[0]}
			}
		}
	}
	d := o.content.Peek()
	if d.Generation == s.ReceiveGeneration && (d.stage == overlayDone || d.stage == overlayFailed) {
		return d
	}
	return overlayContent{}
}

func (o *ReceiveOverlay) set(next overlayContent) {
	shown := o.content.Peek().stage != overlayHidden
	o.content.Set(next)
	if !shown && next.stage != overlayHidden {
		o.resident.shell.ShowReceiveOverlay(o)
	} else if shown && next.stage == overlayHidden {
		o.resident.shell.HideReceiveOverlay()
	}
}

// Dismiss handles the native close request and the panel's close button.
func (o *ReceiveOverlay) Dismiss() {
	d := o.content.Peek()
	if d.stage == overlayHidden {
		return
	}
	if d.stage == overlayAsk {
		o.resident.screen.controller.RejectReceive(d.Generation, d.ID)
	}
	o.dismissed = d.Generation
	o.set(overlayContent{})
}

func (o *ReceiveOverlay) stillShowing(d overlayContent) bool {
	current := o.content.Peek()
	return current.Generation == d.Generation && current.stage == d.stage
}

func (o *ReceiveOverlay) open(d overlayContent, reveal bool) {
	if o.stillShowing(d) {
		o.Dismiss()
		o.resident.screen.openHistoryFile(d.path, reveal)
	}
}
