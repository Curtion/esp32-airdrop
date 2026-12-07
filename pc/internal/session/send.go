package session

import (
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

type sendRequest struct {
	peer  wire.Peer
	paths []string
}

func (c *Controller) SendFiles(peer wire.Peer, paths []string) {
	c.commands <- command{send: &sendRequest{peer, slices.Clone(paths)}}
}

type sendJob struct {
	ctx       context.Context
	cancel    context.CancelFunc
	path      string
	updates   chan<- sendUpdate
	id        uint32
	l         *link
	wake      chan struct{}
	allow     atomic.Uint64
	issued    atomic.Uint64
	endIssued atomic.Bool

	// Only the session event loop touches the following fields.
	stage                           byte
	acked, endWritten, doneReceived bool
}

type sendUpdate struct {
	size         uint64
	err          error
	storageError bool
	endWritten   bool
}

func (r *runtime) sendMessage(msg string) {
	r.s.Message = msg
	r.publish(r.s)
}

// Discovery may replace connection messages when the bridge reappears.
// Retain the send result until dismissed, including through automatic reopen.
func (r *runtime) sendOutcomeMessage() string {
	out := r.s.LastOutcome
	if out != nil && out.Direction == Sending && out.Detail == r.s.Message {
		return r.s.Message
	}
	return ""
}

func (r *runtime) beginSend(req sendRequest) {
	switch {
	case r.s.TransferBusy():
		r.sendMessage("已有传输正在进行，请等待结束或先取消")
		return
	case len(req.paths) != 1:
		r.sendMessage("每次只能发送一个文件，请重新选择")
		return
	case r.l == nil:
		r.sendMessage("请先连接桥接器，再发送文件")
		return
	}
	if !utf8.ValidString(req.paths[0]) {
		r.sendMessage("文件名无效，请使用 UTF-8 文件名")
		return
	}
	path, err := filepath.Abs(req.paths[0])
	if err != nil {
		r.sendMessage("无法确定源文件路径，请重新选择文件")
		return
	}
	ctx, cancel := context.WithCancel(r.ctx)
	updates := make(chan sendUpdate)
	j := &sendJob{ctx: ctx, cancel: cancel, path: path, updates: updates, id: r.l.requestID(), l: r.l, wake: make(chan struct{}, 1)}
	r.tx, r.txUpdates = j, updates
	r.clearPeerRefresh()
	r.s.Active = &Transfer{ID: j.id, Direction: Sending, Peer: req.peer, Name: filepath.Base(j.path), FileCount: 1, Stage: "正在检查文件"}
	r.sendMessage("")
	limit := min(r.s.Info.MaxFileSize, uint64(1<<30))
	go j.run(req.peer, limit, min(int(r.s.Info.MaxPayload), wire.MaxPayload))
}

func openSource(path string, limit uint64) (*os.File, uint64, error) {
	name := filepath.Base(path)
	if !utf8.ValidString(name) || len(name) > 255 || name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return nil, 0, errors.New("文件名无效，请使用 1 至 255 字节的 UTF-8 文件名")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, errors.New("无法读取源文件，请检查文件是否存在及读取权限")
	}
	if info.IsDir() {
		return nil, 0, errors.New("无法发送文件夹，请选择一个常规文件")
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errors.New("仅支持发送常规文件，请重新选择")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, errors.New("无法读取源文件，请检查文件是否存在及读取权限")
	}
	opened, err := f.Stat()
	switch {
	case err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened):
		err = errors.New("源文件已变化，请重新选择常规文件")
	case opened.Size() == 0:
		err = errors.New("无法发送空文件，请选择有内容的文件")
	case uint64(opened.Size()) > limit:
		err = fmt.Errorf("文件超过桥接器的大小上限（%d 字节），请选择较小的文件", limit)
	default:
		return f, uint64(opened.Size()), nil
	}
	f.Close()
	return nil, 0, err
}

func (j *sendJob) run(peer wire.Peer, limit uint64, chunk int) {
	f, size, err := openSource(j.path, limit)
	if err != nil {
		j.report(sendUpdate{err: err})
		return
	}
	defer f.Close()
	stopClose := context.AfterFunc(j.ctx, func() { f.Close() })
	defer stopClose()
	if chunk == 0 {
		j.report(sendUpdate{err: errors.New("桥接器报告的数据块大小无效，请重新连接")})
		return
	}
	if !j.report(sendUpdate{size: size}) {
		return
	}
	if !j.write(wire.SendStart, wire.SendStartPayload(peer.MAC, size, filepath.Base(j.path)), 0) {
		return
	}
	var offset uint64
	var sum uint32
	const maxBatchFrames = 4
	buf := make([]byte, chunk)
	wireBuf := make([]byte, 0, maxBatchFrames*(16+chunk))
	for offset < size {
		select {
		case <-j.ctx.Done():
			return
		case <-j.wake:
		}
		for j.ctx.Err() == nil && offset < j.allow.Load() {
			wireBuf = wireBuf[:0]
			for frames := 0; frames < maxBatchFrames && j.ctx.Err() == nil && offset < j.allow.Load(); frames++ {
				p := buf[:min(uint64(chunk), j.allow.Load()-offset)]
				if _, err := io.ReadFull(f, p); err != nil {
					j.report(sendUpdate{err: errors.New("读取源文件失败，文件可能已变更，请重新选择"), storageError: true})
					return
				}
				var encErr error
				wireBuf, encErr = wire.AppendEncode(wireBuf, wire.Frame{Type: wire.SendData, ID: j.id, Payload: p})
				if encErr != nil {
					j.l.close()
					return
				}
				offset += uint64(len(p))
				sum = crc32.Update(sum, crc32.IEEETable, p)
			}
			if len(wireBuf) > 0 && !j.writeRaw(wireBuf, offset) {
				return
			}
		}
	}
	if j.write(wire.SendEnd, wire.SendEndPayload(size, sum), offset) {
		j.report(sendUpdate{endWritten: true})
	}
}

func (j *sendJob) report(update sendUpdate) bool {
	select {
	case j.updates <- update:
		return true
	case <-j.ctx.Done():
		return false
	}
}

func (j *sendJob) writeRaw(data []byte, offset uint64) bool {
	err := j.l.writeRawIf(data, func() error {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		j.issued.Store(offset)
		return nil
	})
	if err != nil && j.ctx.Err() == nil {
		j.l.close()
	}
	return err == nil
}

func (j *sendJob) write(kind byte, payload []byte, offset uint64) bool {
	err := j.l.writeIf(wire.Frame{Type: kind, ID: j.id, Payload: payload}, func() error {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		// A fast bridge can reply before the serial driver's Write returns.
		// Count this chunk only once it owns the port's write slot.
		j.issued.Store(offset)
		if kind == wire.SendEnd {
			j.endIssued.Store(true)
		}
		return nil
	})
	if err != nil && j.ctx.Err() == nil {
		j.l.close()
	}
	return err == nil
}

func (r *runtime) sendResult(update sendUpdate) {
	if update.storageError {
		r.stopSend(wire.StatusStorageError, TransferFailed, update.err.Error(), true)
		return
	}
	if update.err != nil {
		r.tx.cancel()
		r.tx, r.txUpdates, r.s.Active = nil, nil, nil
		r.sendMessage(update.err.Error())
		return
	}
	if update.endWritten {
		r.tx.endWritten = true
		if r.tx.doneReceived {
			r.sendSuccess()
		}
		return
	}
	r.s.Active.Total = update.size
	r.s.Active.Stage = "等待桥接器确认"
	r.txAckDeadline = time.After(commandTimeout)
	r.publish(r.s)
}

func (r *runtime) clearSend() {
	r.tx.cancel()
	r.tx, r.txUpdates, r.txAckDeadline = nil, nil, nil
}

func (r *runtime) sendSuccess() {
	path := r.tx.path
	r.clearSend()
	r.finishTransfer(TransferSucceeded, "", []string{path})
}

func (r *runtime) stopSend(reason byte, status TransferStatus, detail string, notify bool) {
	if r.tx == nil {
		return
	}
	id := r.tx.id
	r.clearSend()
	if notify {
		r.l.abortSend(id, reason)
	}
	r.s.Message = detail
	r.finishTransfer(status, detail, nil)
}

func (r *runtime) sendAck(id uint32, status byte, detail string) {
	j := r.tx
	if j == nil || j.id != id || j.acked || r.txAckDeadline == nil {
		return
	}
	r.txAckDeadline = nil
	if status != wire.StatusOK {
		msg := sendFailure(status)
		if detail != "" {
			msg += " " + detail
		}
		r.stopSend(status, TransferFailed, msg, false)
		return
	}
	j.acked = true
	r.s.Active.Stage = "正在发起发送"
	r.publish(r.s)
}

func (r *runtime) sendFrame(f wire.Frame) {
	j := r.tx
	if j == nil || j.id != f.ID {
		return
	}
	if !j.acked {
		r.stopSend(wire.StatusInvalidArg, TransferFailed, "桥接器尚未确认发送命令，请重试", true)
		return
	}
	a := r.s.Active
	if f.Type == wire.SendCredit {
		allow, consumed, err := wire.ParseSendCredit(f.Payload)
		if err != nil || j.stage != wire.SendTransferring || allow < j.allow.Load() || allow > a.Total || consumed < a.Bytes || consumed > j.issued.Load() || consumed > allow || allow-consumed > 65536 {
			r.stopSend(wire.StatusInvalidArg, TransferFailed, "桥接器报告的发送额度无效，请重试", true)
			return
		}
		j.allow.Store(allow)
		select {
		case j.wake <- struct{}{}:
		default:
		}
		if a.Bytes != consumed {
			a.Bytes = consumed
			r.publish(r.s)
		}
		return
	}
	stage, reason, err := wire.ParseSendState(f.Payload)
	if err != nil || stage < j.stage || stage == wire.SendDone && !j.endIssued.Load() {
		r.stopSend(wire.StatusInvalidArg, TransferFailed, "桥接器的发送阶段异常，请重试", true)
		return
	}
	switch stage {
	case wire.SendFailed:
		r.remoteSendFailure(reason)
	case wire.SendDone:
		j.doneReceived = true
		if j.endWritten {
			r.sendSuccess()
		}
	default:
		if stage == wire.SendTransferring && stage != j.stage {
			r.rateTime, r.rateBytes = time.Now(), 0
		}
		j.stage = stage
		a.Stage = [...]string{"", "唤醒中", "连接中", "等待对方接受", "传输中"}[stage]
		r.publish(r.s)
	}
}

func (r *runtime) remoteSendFailure(reason byte) {
	status := TransferFailed
	if reason == wire.StatusAborted {
		status = TransferCancelled
	}
	r.stopSend(reason, status, sendFailure(reason), false)
}

func sendFailure(status byte) string {
	switch status {
	case wire.StatusPeerRejected:
		return "对方已拒绝接收，请确认后重试"
	case wire.StatusPeerUnreachable:
		return "无法连接苹果设备，请检查距离、Wi-Fi 和隔空投送设置"
	case wire.StatusTimeout:
		return "发送超时，请确认苹果设备可用后重试"
	case wire.StatusCRCError:
		return "发送数据校验失败，请重试"
	case wire.StatusAborted:
		return "苹果设备已取消发送"
	case wire.StatusBusy:
		return "桥接器正在传输文件，请稍后重试"
	case wire.StatusInvalidArg:
		return "桥接器拒绝发送参数，请重新选择文件"
	default:
		return fmt.Sprintf("发送失败（状态 %d），请重试", status)
	}
}
