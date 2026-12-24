package session

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"path/filepath"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/archive"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

const archiveLimit = 1 << 30

// Keep roughly 1 MiB of receive data ahead of a temporarily slow disk. Short
// wire frames share batches; final frames remain ordered barriers.
const receiveQueueDepth = 64
const receiveBatchBytes = 16 << 10

var errWireChecksum = errors.New("archive length or CRC mismatch")

// A single worker decodes and stages the incoming archive in wire order. Only
// the dispatcher can acknowledge or abort the transfer.
type receiveJob struct {
	ctx          context.Context
	cancel       context.CancelFunc
	id           uint32
	dir          string
	length       uint64
	expectedSize uint64
	resolvePeer  bool
	dataFrames   uint32
	ended        bool
	queued       []wire.Frame // owned by the session event loop
	frames       chan wire.Frame
	events       chan<- receiveReply
	log          func(wire.LogEntry)
}

type receiveReply struct {
	job       *receiveJob
	frame     wire.Frame
	paths     []string
	fileBytes uint64
	detail    string
	result    chan error
}

func (r *runtime) beginReceive(f wire.Frame) {
	if f.ID <= 0x80000000 {
		return
	}
	if r.s.Active != nil {
		if r.s.Active.ID == f.ID {
			r.stopReceive(wire.StatusInvalidArg, TransferFailed, "桥接器重复开始接收，请重试", true)
		} else {
			r.abortID(f.ID, wire.StatusBusy)
		}
		return
	}
	ask := r.s.ReservedReceive
	if ask == nil || ask.ID != f.ID {
		if r.ownsAuthorization(f.ID) {
			r.clearAuthorization()
			r.publish(r.s)
		}
		r.abortID(f.ID, wire.StatusInvalidArg)
		return
	}
	r.clearAuthorization()
	if len(f.Payload) != 24 || [6]byte(f.Payload[:6]) != ask.Peer.MAC {
		r.publish(r.s)
		r.abortID(f.ID, wire.StatusInvalidArg)
		return
	}
	length := binary.LittleEndian.Uint64(f.Payload[8:16])
	if length > archiveLimit {
		r.publish(r.s)
		r.abortID(f.ID, wire.StatusInvalidArg)
		return
	}
	expectedSize := binary.LittleEndian.Uint64(f.Payload[16:])
	if expectedSize == 0 {
		expectedSize = ask.Total
	}
	count := int(binary.LittleEndian.Uint16(f.Payload[6:]))
	if count == 0 {
		count = ask.FileCount
	}
	total := length
	if total == 0 {
		total = expectedSize
	}
	r.s.Active = &Transfer{Generation: ask.Generation, ID: f.ID, Direction: Receiving, Peer: ask.Peer, Name: ask.Name, FileCount: count, Total: total, Stage: "接收中"}
	r.rateTime, r.rateBytes = time.Now(), 0
	ctx, cancel := context.WithCancel(r.ctx)
	job := &receiveJob{resolvePeer: ask.resolvePeer, ctx: ctx, cancel: cancel, id: f.ID, dir: r.s.SaveDir, length: length, expectedSize: expectedSize, frames: make(chan wire.Frame), events: r.rxEvents, log: r.appendLog}
	r.rx = job
	// A cancelled job may still be inside an OS disk operation. Give one
	// worker at a time ownership of disk I/O so repeated cancellations
	// cannot accumulate blocked workers or publication handles.
	r.rxWorkers.Go(func() {
		select {
		case r.receiveSlot <- struct{}{}:
			defer func() { <-r.receiveSlot }()
			if job.ctx.Err() == nil {
				job.run()
			}
		case <-job.ctx.Done():
		}
	})
	r.publish(r.s)
}

func (r *runtime) queueReceive(f wire.Frame) {
	if r.rx == nil || f.ID != r.rx.id || r.rx.ended {
		return
	}
	switch f.Type {
	case wire.RecvData:
		a := r.s.Active
		size := a.Bytes + uint64(len(f.Payload))
		if len(f.Payload) == 0 || len(f.Payload) > int(r.s.Info.MaxPayload) || size > archiveLimit || r.rx.length != 0 && size > r.rx.length {
			r.stopReceive(wire.StatusInvalidArg, TransferFailed, "归档数据长度无效，请重新发送", true)
			return
		}
		a.Bytes = size
	case wire.RecvEnd:
		r.rx.ended = true
		r.s.Active.Stage = "保存中"
	}
	queued := r.rx.queued
	if f.Type == wire.RecvData && len(queued) > 0 && queued[len(queued)-1].Type == wire.RecvData && len(queued[len(queued)-1].Payload) < receiveBatchBytes {
		tail := &queued[len(queued)-1]
		tail.Payload = append(tail.Payload, f.Payload...)
	} else {
		r.rx.queued = append(queued, f)
	}
	if f.Type != wire.RecvData || r.s.Active.Bytes == uint64(len(f.Payload)) {
		r.publish(r.s)
	}
	if f.Type == wire.RecvData {
		r.creditReceive()
	}
}

// Count accepted wire frames, even when several share one disk batch.
func (r *runtime) creditReceive() {
	r.rx.dataFrames++
	if r.rx.dataFrames%wire.ReceiveCreditEvery != 0 {
		return
	}
	p := wire.ReceiveCreditPayload(r.rx.dataFrames)
	if err := r.writeReceive(wire.Frame{Type: wire.RecvCredit, ID: r.rx.id, Payload: p}); err != nil {
		r.stopReceive(wire.StatusNoSession, TransferFailed, "更新接收窗口失败，请重新连接桥接器", false)
		r.lost()
	}
}

func (r *runtime) writeReceive(f wire.Frame) error {
	deadline := time.AfterFunc(commandTimeout, r.l.close)
	defer deadline.Stop()
	return r.l.write(f)
}

func (r *runtime) transferRate() {
	if r.s.Active == nil || r.tx != nil && r.tx.stage != wire.SendTransferring {
		return
	}
	now := time.Now()
	a := r.s.Active
	elapsed := now.Sub(r.rateTime).Seconds()
	if elapsed <= 0 {
		return
	}
	rate := float64(a.Bytes-r.rateBytes) / elapsed
	r.rateTime, r.rateBytes = now, a.Bytes
	if rate != 0 || a.Rate != 0 {
		a.Rate = rate
		r.publish(r.s)
	}
}

func abortDetail(reason byte) string {
	switch reason {
	case wire.StatusAborted:
		return "苹果设备已取消传输"
	case wire.StatusCRCError:
		return "桥接器报告数据校验失败，请重试"
	case wire.StatusTimeout:
		return "接收超时，请重新发送"
	default:
		return fmt.Sprintf("桥接器已中止接收（状态 %d），请重试", reason)
	}
}

func (r *runtime) abortID(id uint32, reason byte) {
	if r.l == nil {
		return
	}
	if err := r.writeReceive(wire.Frame{Type: wire.TransferAbort, ID: id, Payload: []byte{reason}}); err != nil {
		r.l.close()
	}
}

func (r *runtime) clearReceive() {
	r.s.Active.Total = r.rx.expectedSize
	if r.s.Active.Total == 0 {
		r.s.Active.Total = r.s.Active.Bytes
	}
	r.rx.queued = nil
	r.rx.cancel()
	r.rx = nil
	if r.idle != nil {
		r.idle.Reset(15 * time.Second)
	}
}

func (r *runtime) stopReceive(reason byte, status TransferStatus, detail string, notify bool) {
	if r.rx == nil {
		return
	}
	id := r.rx.id
	r.clearReceive()
	if notify {
		r.abortID(id, reason)
	}
	r.finishTransfer(status, detail, nil)
}

func (r *runtime) receiveResult(update receiveReply) {
	if r.rx != update.job {
		update.result <- context.Canceled
		return
	}
	f := update.frame
	err := r.writeReceive(f)
	update.result <- err
	if err != nil {
		r.stopReceive(wire.StatusNoSession, TransferFailed, "确认接收失败，请重新连接桥接器", false)
		r.lost()
		return
	}
	r.clearReceive()
	if len(update.paths) > 0 {
		r.s.Active.Total = update.fileBytes
		r.s.Active.Name = filepath.Base(update.paths[0])
		r.s.Active.FileCount = len(update.paths)
		r.finishTransfer(TransferSucceeded, "", update.paths)
		return
	}
	r.finishTransfer(TransferFailed, update.detail, nil)
}

func (j *receiveJob) reply(kind byte, payload []byte, paths []string, fileBytes uint64, detail string) error {
	reply := receiveReply{job: j, frame: wire.Frame{Type: kind, ID: j.id, Payload: payload}, paths: paths, fileBytes: fileBytes, detail: detail, result: make(chan error, 1)}
	select {
	case j.events <- reply:
		// Once accepted, the dispatcher owns the commit decision. In
		// particular a later disconnect cannot undo a successful final ACK.
		return <-reply.result
	case <-j.ctx.Done():
		return j.ctx.Err()
	}
}

type frameStream struct {
	job    *receiveJob
	buf    []byte
	total  uint64
	sum    uint32
	ended  bool
	endErr error
}

func (s *frameStream) Read(p []byte) (int, error) {
	for {
		if len(s.buf) > 0 {
			n := copy(p, s.buf)
			s.buf = s.buf[n:]
			s.total += uint64(n)
			s.sum = crc32.Update(s.sum, crc32.IEEETable, p[:n])
			return n, nil
		}
		if s.ended {
			return 0, s.endErr
		}
		select {
		case <-s.job.ctx.Done():
			return 0, s.job.ctx.Err()
		case f := <-s.job.frames:
			switch f.Type {
			case wire.RecvData:
				s.buf = f.Payload
			case wire.RecvEnd:
				s.ended = true
				if len(f.Payload) != 12 || binary.LittleEndian.Uint64(f.Payload) != s.total || binary.LittleEndian.Uint32(f.Payload[8:]) != s.sum || s.job.length != 0 && s.job.length != s.total {
					s.endErr = errWireChecksum
				} else {
					s.endErr = io.EOF
				}
				return 0, s.endErr
			}
		}
	}
}

func (j *receiveJob) run() {
	stream := &frameStream{job: j}
	ack := func(status byte, count int, paths []string, fileBytes uint64, detail string) error {
		p := binary.LittleEndian.AppendUint16([]byte{0, status}, uint16(count))
		return j.reply(wire.RecvAck, binary.LittleEndian.AppendUint32(p, stream.sum), paths, fileBytes, detail)
	}
	_, err := archive.Publish(j.ctx, stream, j.length != 0, j.dir, func(paths []string, size uint64) error {
		return ack(wire.StatusOK, len(paths), paths, size, "")
	})
	if err == nil {
		return
	}
	if errors.Is(err, archive.ErrRollback) {
		// A lost final ACK may already have closed this transfer. Keep any
		// unresolved path in host diagnostics even after its session ends.
		j.log(wire.LogEntry{Level: wire.LevelError, Module: wire.ModuleUSB, Text: "上位机 " + err.Error()})
	}
	if j.ctx.Err() != nil {
		return
	}
	status := byte(wire.StatusStorageError)
	detail := "无法验证或保存归档，请检查文件和保存目录"
	if errors.Is(err, errWireChecksum) {
		status = wire.StatusCRCError
		detail = "归档长度或 CRC 校验失败，请重新发送"
	} else if errors.Is(err, archive.ErrIntegrity) {
		status = wire.StatusCRCError
		detail = "归档完整性校验失败，请重新发送"
	}
	_ = ack(status, 0, nil, 0, detail)
}
