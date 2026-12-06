package session

import (
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

type diagnosticAction struct {
	kind  diagnosticKind
	level wire.LogLevel
}
type diagnosticKind byte

const (
	openDiagnostics diagnosticKind = iota
	closeDiagnostics
	refreshStats
	changeLevel
)

type diagnosticsRuntime struct {
	poll          *time.Ticker
	tick          <-chan time.Time
	statsDeadline <-chan time.Time
	statsID       uint32
	levelDeadline <-chan time.Time
	levelID       uint32
	requested     wire.LogLevel
	mayBeVerbose  bool // an INFO/DEBUG write timed out before its acknowledgement
}

func (d *diagnosticsRuntime) stopPolling() {
	if d.poll != nil {
		d.poll.Stop()
		d.poll, d.tick = nil, nil
	}
}

func (c *Controller) SetDiagnosticsOpen(open bool) {
	if open {
		c.diagnostics <- diagnosticAction{kind: openDiagnostics}
	} else {
		c.diagnostics <- diagnosticAction{kind: closeDiagnostics}
	}
}

func (c *Controller) RefreshStats() { c.diagnostics <- diagnosticAction{kind: refreshStats} }

func (r *runtime) diagnosticAction(action diagnosticAction) {
	switch action.kind {
	case openDiagnostics:
		if r.diag.poll != nil {
			return
		}
		r.diag.poll = time.NewTicker(5 * time.Second)
		r.diag.tick = r.diag.poll.C
		r.requestStats()
	case closeDiagnostics:
		r.diag.stopPolling()
		if !r.s.LevelPending {
			r.restoreLogLevel()
		}
	case changeLevel:
		if !r.s.LevelPending && r.diag.poll != nil {
			r.sendLevel(action.level)
		}
	case refreshStats:
		r.requestStats()
	}
}

func (r *runtime) requestStats() {
	if r.l == nil {
		return
	}
	id := r.l.requestID()
	if err := r.l.write(wire.Frame{Type: wire.GetStats, ID: id}); err != nil {
		r.lost()
		return
	}
	r.diag.statsID, r.diag.statsDeadline = id, time.After(commandTimeout)
}

func (r *runtime) finishStats(message string) {
	r.diag.statsID, r.diag.statsDeadline = 0, nil
	r.s.StatsMessage = message
	r.publish(r.s)
}

func (c *Controller) SetLogLevel(level wire.LogLevel) {
	if level <= wire.LevelDebug {
		c.diagnostics <- diagnosticAction{kind: changeLevel, level: level}
	}
}

func (r *runtime) sendLevel(level wire.LogLevel) {
	if r.l == nil {
		return
	}
	id := r.l.requestID()
	if err := r.l.write(wire.Frame{Type: wire.SetLogLevel, ID: id, Payload: []byte{byte(level)}}); err != nil {
		r.lost()
		return
	}
	r.diag.levelID, r.diag.requested = id, level
	r.diag.levelDeadline = time.After(commandTimeout)
	r.s.LevelPending, r.s.DiagnosticMessage = true, ""
	r.publish(r.s)
}

func (r *runtime) levelAck(id uint32, status byte, detail string) {
	if id != r.diag.levelID {
		return
	}
	r.diag.levelDeadline, r.diag.levelID = nil, 0
	r.s.LevelPending = false
	if status == wire.StatusOK {
		r.s.LogLevel = r.diag.requested
		r.diag.mayBeVerbose = false
	} else {
		r.s.DiagnosticMessage = "桥接器拒绝调整日志级别，请重试"
		if detail != "" {
			r.s.DiagnosticMessage += "（" + detail + "）"
		}
	}
	r.publish(r.s)
	if r.diag.poll == nil && r.diag.requested != wire.LevelWarn {
		r.restoreLogLevel()
	}
}

func (r *runtime) restoreLogLevel() {
	if r.s.LogLevel > wire.LevelWarn || r.diag.mayBeVerbose {
		r.sendLevel(wire.LevelWarn)
	}
}

func (r *runtime) levelTimeout() {
	r.diag.levelDeadline, r.diag.levelID = nil, 0
	r.s.LevelPending = false
	r.s.DiagnosticMessage = "调整日志级别超时，请重试"
	r.diag.mayBeVerbose = r.diag.mayBeVerbose || r.diag.requested > wire.LevelWarn
	r.publish(r.s)
	if r.diag.poll == nil && r.diag.requested != wire.LevelWarn {
		r.restoreLogLevel()
	}
}

type logBuffer struct {
	entries     [2000]wire.LogEntry
	first, used int
	sequence    uint64
}

func (c *Controller) appendLog(entry wire.LogEntry) {
	c.mu.Lock()
	b := &c.logs
	b.sequence++
	entry.Sequence = b.sequence
	b.entries[(b.first+b.used)%len(b.entries)] = entry
	if b.used == len(b.entries) {
		b.first = (b.first + 1) % len(b.entries)
	} else {
		b.used++
	}
	c.mu.Unlock()
	select {
	case c.logChanges <- struct{}{}:
	default:
	}
}

// Logs returns a stable, oldest-first view of the current bridge session's logs.
func (c *Controller) Logs() []wire.LogEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := &c.logs
	result := make([]wire.LogEntry, b.used)
	n := copy(result, b.entries[b.first:])
	copy(result[n:], b.entries[:b.first])
	return result
}

func (c *Controller) LogChanges() <-chan struct{} { return c.logChanges }
