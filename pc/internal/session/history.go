package session

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/config"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

// TransferRecord describes one terminal transfer, independently of the wire ID
// that a bridge can reuse in another session.
type TransferRecord struct {
	ID        string         `json:"id"`
	Direction string         `json:"direction"`
	Peer      wire.Peer      `json:"peer"`
	Name      string         `json:"name"`
	FileCount int            `json:"file_count"`
	Paths     []string       `json:"paths,omitempty"`
	Total     uint64         `json:"total_bytes"`
	Completed time.Time      `json:"completed"`
	Status    TransferStatus `json:"status"`
	Detail    string         `json:"detail,omitempty"`
}

type History struct {
	Records []TransferRecord
	Message string
}

type historyStore struct {
	mu sync.Mutex
	History
	cleared bool
	dirty   chan struct{}
}

func (c *Controller) ClearHistory() { c.commands <- command{clearHistory: true} }

func (c *Controller) History() History {
	h := &c.history
	h.mu.Lock()
	defer h.mu.Unlock()
	view := h.History
	view.Records = slices.Clone(view.Records)
	for i := range view.Records {
		view.Records[i].Paths = slices.Clone(view.Records[i].Paths)
	}
	return view
}

func (c *Controller) recordOutcome(out *Outcome) {
	h := &c.history
	item := TransferRecord{
		ID: rand.Text(), Direction: out.Direction, Peer: out.Peer, Name: out.Name,
		FileCount: out.FileCount, Total: out.Total, Completed: out.Completed,
		Status: out.Status, Detail: out.Detail, Paths: slices.Clone(out.Paths),
	}
	h.mu.Lock()
	h.Records = newestRecords(append([]TransferRecord{item}, h.Records...))
	h.markDirty()
	h.mu.Unlock()
}

func newestRecords(rows []TransferRecord) []TransferRecord {
	slices.SortStableFunc(rows, func(a, b TransferRecord) int {
		return b.Completed.Compare(a.Completed)
	})
	const limit = 100
	if len(rows) > limit {
		return slices.Clone(rows[:limit])
	}
	return rows
}

func (h *historyStore) markDirty() {
	select {
	case h.dirty <- struct{}{}:
	default:
	}
}

// Only this worker touches the history file. Coalesced writes always use the
// newest immutable list; the session loop never waits for an fsync.
func (c *Controller) runHistory() {
	h := &c.history
	prior := loadHistory(c.dir)
	h.mu.Lock()
	if !h.cleared {
		h.Records = newestRecords(append(slices.Clone(h.Records), prior...))
	}
	h.mu.Unlock()
	c.changed()

	for range h.dirty {
		h.mu.Lock()
		records := h.Records
		h.mu.Unlock()
		err := config.WriteJSON(c.dir, "history.json", records)
		msg := ""
		if err != nil {
			msg = "无法保存传输记录，请检查配置目录的空间和权限"
		}
		h.mu.Lock()
		changed := h.Message != msg
		h.Message = msg
		h.mu.Unlock()
		if changed {
			c.changed()
		}
	}
}

func loadHistory(dir string) []TransferRecord {
	data, err := os.ReadFile(filepath.Join(dir, "history.json"))
	var rows []TransferRecord
	if err != nil || json.Unmarshal(data, &rows) != nil {
		return nil
	}
	ids := make(map[string]bool, len(rows))
	for _, row := range rows {
		if row.ID == "" || ids[row.ID] || row.Completed.IsZero() || row.Direction != Sending && row.Direction != Receiving {
			return nil
		}
		switch row.Status {
		case TransferSucceeded:
			if len(row.Paths) == 0 {
				return nil
			}
		case TransferFailed, TransferCancelled:
		default:
			return nil
		}
		ids[row.ID] = true
	}
	return rows
}
