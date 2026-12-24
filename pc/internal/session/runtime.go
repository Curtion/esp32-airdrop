package session

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/config"
	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

// The event loop owns session state. Enumeration and opening may wait on a
// peripheral, so run them independently of user actions and the active reader.
type runtime struct {
	*Controller
	generation     uint64
	quitRejections uint64
	previousLogs   uint64
	diag           diagnosticsRuntime
	ctx            context.Context
	s              Snapshot
	preferences    config.Preferences
	l              *link
	input          <-chan wire.Event
	scanSlot       chan struct{}
	scan           <-chan discovery
	opening        <-chan openResult
	cancelWork     context.CancelFunc
	idle           *time.Timer
	silence        <-chan time.Time

	askDeadline   <-chan time.Time
	rx            *receiveJob
	tx            *sendJob
	txUpdates     <-chan sendUpdate
	txAckDeadline <-chan time.Time
	rxEvents      chan receiveReply
	rxWorkers     sync.WaitGroup
	rateTime      time.Time
	rateBytes     uint64
	peers         peerRefreshRuntime
}

type openResult struct {
	l    *link
	info wire.Capabilities
	err  error
}

func (c *Controller) Run(ctx context.Context) {
	var writer sync.WaitGroup
	writer.Go(c.runHistory)
	defer func() { close(c.history.dirty); writer.Wait() }()
	prefs, _ := config.Load(c.dir)
	r := runtime{Controller: c, ctx: ctx, preferences: prefs, s: Snapshot{SaveDir: prefs.SaveDir}, rxEvents: make(chan receiveReply), scanSlot: make(chan struct{}, 1)}
	r.publish(r.s)
	rate := time.NewTicker(500 * time.Millisecond)
	defer rate.Stop()
	poll := time.NewTicker(2500 * time.Millisecond)
	defer poll.Stop()
	defer r.diag.stopPolling()
	defer func() { r.stopWork(); r.release(true); r.rxWorkers.Wait() }()
	r.scanPorts()
	for {
		input, silence := r.input, r.silence
		var deliver chan<- wire.Frame
		var next wire.Frame
		if r.rx != nil && len(r.rx.queued) > 0 {
			deliver, next = r.rx.frames, r.rx.queued[0]
			if len(r.rx.queued) == receiveQueueDepth {
				// USB IN carries both data and replies. When our bounded backlog
				// fills, apply backpressure and defer measuring peer silence
				// until we can read from the port again.
				input, silence = nil, nil
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-rate.C:
			r.transferRate()
		case <-r.askDeadline:
			r.decideReceive(r.s.PendingReceive, false)
		case <-r.txAckDeadline:
			r.stopSend(wire.StatusTimeout, TransferFailed, "桥接器确认发送超时，请重试", true)
		case update := <-r.rxEvents:
			r.receiveResult(update)
		case update := <-r.txUpdates:
			r.sendResult(update)
		case deliver <- next:
			r.rx.queued[0] = wire.Frame{}
			r.rx.queued = r.rx.queued[1:]
			if input == nil {
				r.idle.Reset(15 * time.Second)
			}
		case <-poll.C:
			r.scanPorts()
		case <-r.diag.statsDeadline:
			r.finishStats("刷新快照超时，请重试")
		case <-r.diag.levelDeadline:
			r.levelTimeout()
		case action := <-c.diagnostics:
			r.diagnosticAction(action)
		case <-r.diag.tick:
			r.requestStats()
		case cmd := <-c.commands:
			r.act(cmd)
			if r.s.QuitReady {
				return
			}
		case forceNames := <-c.refresh:
			r.refreshPeers(forceNames)
		case <-r.peers.deadline:
			r.refreshTimeout()
		case d := <-r.scan:
			r.stopWork()
			r.discovered(d)
		case result := <-r.opening:
			r.stopWork()
			r.opened(result)
		case <-silence:
			r.lost()
		case e, ok := <-input:
			if !ok {
				r.lost()
				continue
			}
			r.receive(e)
		}
	}
}

func (r *runtime) publish(s Snapshot) {
	if s.Active != nil && s.Active.Generation == 0 {
		r.generation++
		s.Active.Generation = r.generation
	}
	s.QuitRejections = r.quitRejections
	s.Theme, s.ReceiveMode = r.preferences.Theme, r.preferences.ReceiveMode
	s.ShowReceiveOverlay, s.AutoOpenFolder = r.preferences.ShowReceiveOverlay, r.preferences.AutoOpenFolder
	r.Controller.publish(s)
}

func (r *runtime) stopWork() {
	if r.cancelWork != nil {
		r.cancelWork()
	}
	r.cancelWork, r.scan, r.opening = nil, nil, nil
}

func (r *runtime) release(graceful bool) {
	if graceful && r.s.PendingReceive != nil {
		r.replyReceive(r.s.PendingReceive.ID, false)
	}
	r.clearAuthorization()
	if r.tx != nil {
		if graceful {
			r.stopSend(wire.StatusAborted, TransferCancelled, "已断开会话，发送已取消", true)
		} else {
			r.stopSend(wire.StatusNoSession, TransferFailed, "桥接器会话已断开，请重新连接后发送", false)
		}
	}
	if r.rx != nil {
		if graceful {
			r.stopReceive(wire.StatusAborted, TransferCancelled, "已断开会话", true)
		} else {
			r.stopReceive(wire.StatusNoSession, TransferFailed, "桥接器会话已断开", false)
		}
	}
	r.clearPeerRefresh()
	if r.l != nil {
		r.mu.Lock()
		r.previousLogs = r.logs.sequence
		r.mu.Unlock()
		if graceful {
			r.l.goodbye()
		} else {
			r.l.close()
		}
	}
	if r.idle != nil {
		r.idle.Stop()
		r.idle = nil
		r.silence = nil
	}
	r.l, r.input = nil, nil
	r.diag.levelDeadline, r.diag.levelID = nil, 0
	r.diag.mayBeVerbose = false
	r.diag.statsDeadline, r.diag.statsID = nil, 0
	r.s = Snapshot{ReceiveGeneration: r.s.ReceiveGeneration, Bridges: r.s.Bridges, SaveDir: r.preferences.SaveDir, LastOutcome: r.s.LastOutcome, Message: r.sendOutcomeMessage()}
}

func (r *runtime) lost() {
	r.stopWork()
	r.release(false)
	r.publish(r.s)
	r.scanPorts()
}

func (r *runtime) act(cmd command) {
	if cmd.clearHistory {
		h := &r.history
		h.mu.Lock()
		h.cleared = true
		h.Records = []TransferRecord{}
		h.markDirty()
		h.mu.Unlock()
		r.changed()
		return
	}
	if cmd.dismissMessage {
		r.sendMessage("")
		return
	}
	if cmd.send != nil {
		r.beginSend(*cmd.send)
		return
	}
	if cmd.askID != 0 {
		if request := r.s.PendingReceive; request != nil && request.ID == cmd.askID && request.Generation == cmd.generation {
			r.decideReceive(request, cmd.accept && time.Now().Before(request.Deadline))
		}
		return
	}
	if cmd.saveDir != "" || cmd.theme != "" || cmd.receiveMode != "" || cmd.overlay != nil || cmd.autoOpen != nil {
		if cmd.saveDir != "" && !filepath.IsAbs(cmd.saveDir) {
			r.s.PreferenceError = "请选择完整的保存目录路径"
			r.publish(r.s)
			return
		}
		prefs := r.preferences
		if cmd.saveDir != "" {
			prefs.SaveDir = filepath.Clean(cmd.saveDir)
		}
		if cmd.theme != "" {
			prefs.Theme = cmd.theme
		}
		if cmd.receiveMode != "" {
			prefs.ReceiveMode = cmd.receiveMode
		}
		if cmd.overlay != nil {
			prefs.ShowReceiveOverlay = *cmd.overlay
		}
		if cmd.autoOpen != nil {
			prefs.AutoOpenFolder = *cmd.autoOpen
		}
		if err := prefs.Save(r.dir); err != nil {
			r.s.PreferenceError = "无法保存偏好设置，请检查配置目录权限"
		} else {
			r.preferences = prefs
			r.s.SaveDir = prefs.SaveDir
			r.s.PreferenceError = ""
		}
		r.publish(r.s)
		return
	}
	if cmd.cancelID != 0 {
		if request := r.s.ReservedReceive; request != nil && request.ID == cmd.cancelID && request.Generation == cmd.generation {
			r.abortID(request.ID, wire.StatusAborted)
			r.clearAuthorization()
			r.publish(r.s)
			return
		}
		if r.s.Active != nil && r.s.Active.ID == cmd.cancelID && r.s.Active.Generation == cmd.generation {
			r.stopSend(wire.StatusAborted, TransferCancelled, "已取消发送", true)
			r.stopReceive(wire.StatusAborted, TransferCancelled, "已取消接收", true)
		}
		return
	}
	switch cmd.action {
	case Disconnected:
		if cmd.onlyIdle && r.s.TransferBusy() {
			r.quitRejections++
			r.publish(r.s)
			return
		}
		if a := r.s.Active; a != nil && (a.ID != cmd.confirmedID || cmd.generation != 0 && a.Generation != cmd.generation) {
			if cmd.quit {
				r.quitRejections++
			}
			r.s.Message = "传输正在进行，请重新确认断开。"
			r.publish(r.s)
			return
		}
		r.stopWork()
		r.release(true)
		r.s.Phase = Disconnected
		r.s.QuitReady = cmd.quit
		r.publish(r.s)
	case Connecting:
		if r.l == nil {
			r.stopWork()
			r.s.Phase, r.s.Message = Missing, ""
			r.scanPorts()
		}
	case Choosing:
		if r.s.TransferBusy() || r.s.Port == cmd.port || !slices.ContainsFunc(r.s.Bridges, func(b Bridge) bool { return b.Port == cmd.port }) {
			return
		}
		r.stopWork()
		r.release(true)
		r.open(cmd.port)
	}
}

func (r *runtime) scanPorts() {
	if r.cancelWork != nil || r.s.Phase == Disconnected || r.s.Phase == Incompatible {
		return
	}
	ctx, cancel := context.WithCancel(r.ctx)
	result := make(chan discovery)
	select {
	case r.scanSlot <- struct{}{}:
	default:
		cancel()
		return
	}
	r.scan, r.cancelWork = result, cancel
	var known []Bridge
	if r.l != nil {
		known = r.s.Bridges
	}
	go func() {
		deadline, stop := context.WithTimeout(ctx, commandTimeout)
		defer stop()
		observed := make(chan discovery, 1)
		go func() {
			defer func() { <-r.scanSlot }()
			observed <- find(deadline, &r.traffic, r.ports, known)
		}()
		var d discovery
		select {
		case d = <-observed:
		case <-deadline.Done():
			d.err = deadline.Err()
		}
		select {
		case result <- d:
		case <-ctx.Done():
		}
	}()
}

func (r *runtime) discovered(d discovery) {
	if d.err != nil {
		if r.l == nil {
			r.s.Phase, r.s.Message = Failed, "无法枚举串口，请重新连接桥接器"
			r.publish(r.s)
		}
		return
	}
	var bridges []Bridge
	for _, p := range d.list {
		if p.err == nil {
			bridges = append(bridges, p.Bridge)
		}
	}
	r.s.Bridges = bridges
	if r.l != nil {
		if !slices.ContainsFunc(bridges, func(b Bridge) bool { return b.Port == r.s.Port }) {
			r.lost()
			return
		}
		r.publish(r.s)
		return
	}
	r.s.Phase, r.s.Port, r.s.Message = Missing, serial.Port{}, r.sendOutcomeMessage()
	if len(bridges) == 0 {
		for _, p := range d.list {
			if errors.Is(p.err, fs.ErrPermission) || errors.Is(p.err, wire.ErrUnsupportedVersion) {
				r.failure(p.Port, p.err)
				return
			}
		}
	} else {
		for _, b := range bridges {
			if len(bridges) == 1 || (b.Port.Serial != "" && b.Port.Serial == r.preferences.LastSerial) {
				r.open(b.Port)
				return
			}
		}
		r.s.Phase = Choosing
	}
	r.publish(r.s)
}

func (r *runtime) open(port serial.Port) {
	r.s.Phase, r.s.Port = Connecting, port
	r.publish(r.s)
	ctx, cancel := context.WithCancel(r.ctx)
	out := make(chan openResult)
	r.opening, r.cancelWork = out, cancel
	go func() {
		deadline, stop := context.WithTimeout(ctx, commandTimeout)
		defer stop()
		l, info, err := handshake(deadline, &r.traffic, r.ports, port, true)
		select {
		case out <- openResult{l, info, err}:
		case <-ctx.Done():
			if l != nil {
				l.goodbye()
			}
		}
	}()
}

func (r *runtime) opened(result openResult) {
	if result.err != nil {
		r.failure(r.s.Port, result.err)
		return
	}
	r.l, r.input = result.l, result.l.events
	r.idle = time.NewTimer(15 * time.Second)
	r.silence = r.idle.C
	go r.l.heartbeat()
	r.s.Phase, r.s.Info = Connected, result.info
	r.s.LogLevel = wire.LevelWarn
	r.mu.Lock()
	// Keep host warnings recorded during discovery and HELLO.
	keep := min(uint64(r.logs.used), r.logs.sequence-r.previousLogs)
	r.logs.first = (r.logs.first + r.logs.used - int(keep)) % len(r.logs.entries)
	r.logs.used = int(keep)
	r.mu.Unlock()
	if serial := r.s.Port.Serial; serial != "" && serial != r.preferences.LastSerial {
		r.preferences.LastSerial = serial
		if err := r.preferences.Save(r.dir); err != nil {
			r.s.Message = "未能保存桥接器选择"
		}
	}
	r.publish(r.s)
	r.requestStats()
}

func (r *runtime) failure(p serial.Port, err error) {
	r.s.Port = p
	switch {
	case errors.Is(err, wire.ErrUnsupportedVersion):
		r.s.Phase, r.s.Message = Incompatible, "协议版本不兼容，请同时更新上位机和桥接器固件"
	case errors.Is(err, fs.ErrPermission):
		r.s.Phase, r.s.Message = Busy, "端口 "+p.Name+" 正被其他程序占用，释放后点击重试"
	default:
		r.s.Phase, r.s.Message = Failed, "未能打开桥接器会话，请重试"
	}
	r.publish(r.s)
}

func (r *runtime) incompatible() {
	p := r.s.Port
	r.stopWork()
	r.release(false)
	r.failure(p, wire.ErrUnsupportedVersion)
}

func (r *runtime) receive(e wire.Event) {
	if e.Err != nil {
		if r.s.PendingReceive != nil {
			r.replyReceive(r.s.PendingReceive.ID, false)
		}
		if r.s.ReservedReceive != nil {
			r.abortID(r.s.ReservedReceive.ID, wire.StatusCRCError)
		}
		r.clearAuthorization()
		r.stopSend(wire.StatusCRCError, TransferFailed, "USB 帧校验失败，请重新发送", true)
		r.stopReceive(wire.StatusCRCError, TransferFailed, "USB 帧校验失败，请重试", true)
		r.publish(r.s)
		return
	}
	f := e.Frame
	switch f.Type {
	case wire.RecvAsk:
		r.askReceive(f)
	case wire.RecvBegin:
		r.beginReceive(f)
	case wire.RecvData, wire.RecvEnd:
		r.queueReceive(f)
	case wire.SendState, wire.SendCredit:
		r.sendFrame(f)
	case wire.TransferAbort:
		if len(f.Payload) == 1 && r.ownsAuthorization(f.ID) {
			r.clearAuthorization()
			r.publish(r.s)
		}
		if r.tx != nil && f.ID == r.tx.id && len(f.Payload) == 1 {
			r.remoteSendFailure(f.Payload[0])
		}
		if r.rx != nil && f.ID == r.rx.id && len(f.Payload) == 1 {
			status := TransferFailed
			if f.Payload[0] == wire.StatusAborted {
				status = TransferCancelled
			}
			r.stopReceive(f.Payload[0], status, abortDetail(f.Payload[0]), false)
		}
	case wire.PeerList:
		peers, err := wire.ParsePeerList(f.Payload)
		if err != nil || f.ID != 0 {
			return
		}
		r.s.Peers = peers
		r.observePeerList(peers)
		if a := r.s.Active; a != nil && (r.rx == nil || r.rx.resolvePeer) {
			for _, p := range peers {
				if p.MAC == a.Peer.MAC && p.Name != "" {
					a.Peer = p
					break
				}
			}
		}
		r.publish(r.s)
	case wire.Pong:
		token, err := wire.ParsePong(f.Payload)
		if err != nil || f.ID == 0 || !r.l.ping.CompareAndSwap(uint64(f.ID)<<32|uint64(token), 0) {
			return
		}
	case wire.Ready:
		if f.ID != 0 {
			return
		}
		_, err := wire.ParseReady(f.Payload)
		if errors.Is(err, wire.ErrUnsupportedVersion) {
			r.incompatible()
		} else if err == nil {
			r.lost()
		}
		return
	case wire.CmdAck:
		status, detail, err := wire.ParseAck(f.Payload)
		if err != nil || f.ID == 0 {
			return
		}
		switch status {
		case wire.StatusUnsupportedVersion:
			r.incompatible()
			return
		case wire.StatusNoSession:
			r.lost()
			return
		}
		if f.ID == r.peers.requestID {
			r.peerRefreshAck(status, detail)
		}
		r.sendAck(f.ID, status, detail)
		r.levelAck(f.ID, status, detail)
		if f.ID == r.diag.statsID && status != wire.StatusOK {
			r.finishStats("桥接器拒绝刷新快照，请重试")
		}
	case wire.Log:
		entry, err := wire.ParseLog(f.Payload)
		if f.ID != 0 || err != nil {
			return
		}
		r.appendLog(entry)
	case wire.Stats:
		stats, err := wire.ParseStats(f.Payload)
		if err != nil || f.ID == 0 || f.ID != r.diag.statsID {
			return
		}
		r.s.Stats, r.s.HasStats = stats, true
		r.finishStats("")
	}
	// A follow-up command (such as restoring WARN) may have lost the link.
	if r.idle != nil {
		r.idle.Reset(15 * time.Second)
	}
}
