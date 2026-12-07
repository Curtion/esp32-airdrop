// Package session manages bridge discovery and the lifetime of one USB session.
package session

import (
	"fmt"
	"slices"
	"sync"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

type Phase int

const (
	Missing Phase = iota
	Busy
	Choosing
	Connecting
	Connected
	Disconnected
	Incompatible
	Failed
)

type PeerRefreshKind uint8

const (
	PeerRefreshIdle PeerRefreshKind = iota
	PeerRefreshList
	PeerRefreshNames
)

type Bridge struct {
	Port serial.Port
	Name string
}

type Snapshot struct {
	QuitRejections     uint64
	QuitReady          bool
	Theme              string
	ReceiveMode        string
	ShowReceiveOverlay bool
	AutoOpenFolder     bool
	PendingReceive     *ReceiveRequest
	ReservedReceive    *ReceiveRequest
	ReceiveGeneration  uint64 // Latest ASK, including requests that ended before BEGIN.
	PreferenceError    string
	SaveDir            string
	Active             *Transfer
	LastOutcome        *Outcome
	Phase              Phase
	Bridges            []Bridge
	Port               serial.Port
	Info               wire.Capabilities
	Stats              wire.Statistics
	HasStats           bool
	CRCErrors          uint64
	Message            string

	LogLevel          wire.LogLevel
	LevelPending      bool
	DiagnosticMessage string
	StatsMessage      string

	Peers            []wire.Peer
	PeerRefresh      PeerRefreshKind
	PendingNameMACs  [][6]byte
	PeerHighlightSeq uint64
	HighlightedMACs  [][6]byte
	RefreshError     string
	RefreshErrorSeq  uint64
}

func (s Snapshot) TransferBusy() bool {
	return s.Active != nil || s.PendingReceive != nil || s.ReservedReceive != nil
}

func (s Snapshot) RefreshingPeers() bool { return s.PeerRefresh != PeerRefreshIdle }

type Controller struct {
	receiveSlot   chan struct{}
	history       historyStore
	receiveEvents *receiveEvents
	traffic       traffic
	ports         serial.Transport
	dir           string
	mu            sync.Mutex
	state         Snapshot
	changes       chan struct{}
	commands      chan command
	refresh       chan bool
	diagnostics   chan diagnosticAction
	logs          logBuffer
	logChanges    chan struct{}
}

func New(ports serial.Transport, configDir string) *Controller {
	c := &Controller{
		receiveSlot: make(chan struct{}, 1),
		history:     historyStore{dirty: make(chan struct{}, 1)},
		ports:       ports, dir: configDir, changes: make(chan struct{}, 1),
		commands: make(chan command, 16), refresh: make(chan bool, 1),
		diagnostics: make(chan diagnosticAction, 16), logChanges: make(chan struct{}, 1),
	}
	c.traffic.warn = func(port string, err error) {
		c.appendLog(wire.LogEntry{Level: wire.LevelWarn, Module: wire.ModuleUSB, Text: fmt.Sprintf("上位机 %s 收到无效 USB 帧：%v", port, err)})
	}
	return c
}

func (c *Controller) RefreshPeers(forceNames bool) {
	select {
	case c.refresh <- forceNames:
	default:
	}
}

func (c *Controller) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

func (c *Controller) snapshotLocked() Snapshot {
	s := c.state
	s.Active = cloneTransfer(s.Active)
	if s.PendingReceive != nil {
		request := *s.PendingReceive
		s.PendingReceive = &request
	}
	if s.ReservedReceive != nil {
		request := *s.ReservedReceive
		s.ReservedReceive = &request
	}
	if s.LastOutcome != nil {
		out := *s.LastOutcome
		out.Paths = slices.Clone(out.Paths)
		s.LastOutcome = &out
	}
	s.CRCErrors = c.traffic.bad.Load()
	s.Bridges = slices.Clone(s.Bridges)
	s.Peers = slices.Clone(s.Peers)
	s.PendingNameMACs = slices.Clone(s.PendingNameMACs)
	s.HighlightedMACs = slices.Clone(s.HighlightedMACs)
	return s
}

func (c *Controller) Changes() <-chan struct{} { return c.changes }

func (c *Controller) publish(s Snapshot) {
	c.mu.Lock()
	// Commit the receive event with its terminal snapshot. A UI update can
	// never drain this result while still seeing the transfer in progress.
	if out := s.LastOutcome; out != nil && out != c.state.LastOutcome && out.Direction == Receiving && c.receiveEvents != nil {
		c.receiveEvents.pending = append(c.receiveEvents.pending, *out)
	}
	s.Active = cloneTransfer(s.Active)
	c.state = s
	c.mu.Unlock()
	c.changed()
}

func (c *Controller) changed() {
	select {
	case c.changes <- struct{}{}:
	default:
	}
}

type command struct {
	clearHistory          bool
	generation            uint64
	quit                  bool
	onlyIdle              bool
	dismissMessage        bool
	send                  *sendRequest
	action                Phase
	cancelID, confirmedID uint32
	theme                 string
	receiveMode           string
	overlay, autoOpen     *bool
	askID                 uint32
	accept                bool
	saveDir               string
	port                  serial.Port
}

func (c *Controller) Connect()        { c.commands <- command{action: Connecting} }
func (c *Controller) DismissMessage() { c.commands <- command{dismissMessage: true} }
func (c *Controller) Disconnect()     { c.DisconnectIf(0) }
func (c *Controller) DisconnectIf(id uint32) {
	c.commands <- command{action: Disconnected, confirmedID: id}
}
func (c *Controller) SetTheme(theme string) {
	if theme == "system" || theme == "light" || theme == "dark" {
		c.commands <- command{theme: theme}
	}
}
func (c *Controller) SetReceiveMode(mode string) {
	if mode == "manual" || mode == "auto" {
		c.commands <- command{receiveMode: mode}
	}
}
func (c *Controller) SetShowReceiveOverlay(enabled bool) { c.commands <- command{overlay: &enabled} }
func (c *Controller) SetAutoOpenFolder(enabled bool)     { c.commands <- command{autoOpen: &enabled} }

func (c *Controller) AcceptReceive(generation uint64, id uint32) {
	c.commands <- command{askID: id, generation: generation, accept: true}
}

func (c *Controller) RejectReceive(generation uint64, id uint32) {
	c.commands <- command{askID: id, generation: generation}
}

// CloseSession releases the port only if the current transfer is the one the
// user confirmed. For a quit, the event loop stops accepting new transfers.
func (c *Controller) CloseSession(confirmed *Transfer, quit bool) {
	cmd := command{action: Disconnected, quit: quit}
	if confirmed != nil {
		cmd.confirmedID, cmd.generation = confirmed.ID, confirmed.Generation
	}
	c.commands <- cmd
}

// CloseSessionIfIdle releases the port and marks QuitReady only when no
// transfer or receive authorization is in progress.
func (c *Controller) CloseSessionIfIdle() {
	c.commands <- command{action: Disconnected, quit: true, onlyIdle: true}
}
func (c *Controller) ChangeSaveDir(path string) {
	if path != "" {
		c.commands <- command{saveDir: path}
	}
}
func (c *Controller) CancelTransfer(displayed *Transfer) {
	if displayed != nil {
		c.commands <- command{cancelID: displayed.ID, generation: displayed.Generation}
	}
}
func (c *Controller) Select(p serial.Port) { c.commands <- command{action: Choosing, port: p} }
