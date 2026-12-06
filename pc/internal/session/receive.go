package session

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/archive"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

const archiveLimit = 1 << 30

// Keep roughly 1 MiB of receive data ahead of a temporarily slow disk. Short
// wire frames share batches; probe and final frames remain ordered barriers.
const receiveQueueDepth = 64
const receiveBatchBytes = 16 << 10

// A single worker owns the spool and processes the transfer's frames in wire
// order. Only the dispatcher can acknowledge or abort the transfer.
type receiveJob struct {
	ctx          context.Context
	cancel       context.CancelFunc
	id           uint32
	dir          string
	length       uint64
	expectedSize uint64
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
	if len(f.Payload) != 24 {
		r.abortID(f.ID, wire.StatusInvalidArg)
		return
	}
	length := binary.LittleEndian.Uint64(f.Payload[8:16])
	if length > archiveLimit {
		r.abortID(f.ID, wire.StatusInvalidArg)
		return
	}
	total := length
	if total == 0 {
		total = binary.LittleEndian.Uint64(f.Payload[16:])
	}
	peer := wire.Peer{MAC: [6]byte(f.Payload[:6])}
	for _, p := range r.s.Peers {
		if p.MAC == peer.MAC {
			peer = p
			break
		}
	}
	r.clearPeerRefresh()
	r.s.Active = &Transfer{ID: f.ID, Direction: Receiving, Peer: peer, FileCount: int(binary.LittleEndian.Uint16(f.Payload[6:])), Total: total, Stage: "正在接收"}
	r.rateTime, r.rateBytes = time.Now(), 0
	ctx, cancel := context.WithCancel(r.ctx)
	job := &receiveJob{ctx: ctx, cancel: cancel, id: f.ID, dir: r.s.SaveDir, length: length, expectedSize: binary.LittleEndian.Uint64(f.Payload[16:]), frames: make(chan wire.Frame), events: r.rxEvents, log: r.appendLog}
	r.rx = job
	// A cancelled job may still be inside an OS disk operation. Give one
	// worker at a time ownership of disk I/O so repeated cancellations
	// cannot accumulate blocked workers, open spools or publication handles.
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
	if r.rx == nil || f.ID != r.rx.id {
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
	case wire.RecvProbe:
		r.s.Active.Stage = "正在校验归档"
	case wire.RecvEnd:
		r.s.Active.Stage = "正在保存文件"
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
	deadline := time.AfterFunc(commandTimeout, r.l.close)
	defer deadline.Stop()
	if err := r.l.write(wire.Frame{Type: wire.TransferAbort, ID: id, Payload: []byte{reason}}); err != nil {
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
	deadline := time.AfterFunc(commandTimeout, r.l.close)
	err := r.l.write(f)
	deadline.Stop()
	update.result <- err
	if err != nil {
		r.stopReceive(wire.StatusNoSession, TransferFailed, "确认接收失败，请重新连接桥接器", false)
		r.lost()
		return
	}
	if f.Type == wire.RecvAck && f.Payload[0] == 1 && (f.Payload[1] == wire.StatusOK || f.Payload[1] == wire.StatusIncomplete) {
		r.s.Active.Stage = "正在接收"
		r.publish(r.s)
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

func (j *receiveJob) run() {
	spool, err := os.CreateTemp("", "airdrop-recv-*.archive")
	if err != nil {
		j.reply(wire.TransferAbort, []byte{wire.StatusStorageError}, nil, 0, "无法创建临时归档，请检查可用空间和权限")
		return
	}
	defer os.Remove(spool.Name())
	defer spool.Close()
	var total uint64
	var sum uint32
	for j.ctx.Err() == nil {
		select {
		case <-j.ctx.Done():
			return
		case f := <-j.frames:
			switch f.Type {
			case wire.RecvData:
				n, err := spool.Write(f.Payload)
				if err != nil || n != len(f.Payload) {
					j.reply(wire.TransferAbort, []byte{wire.StatusStorageError}, nil, 0, "无法写入临时归档，请检查可用空间和权限")
					return
				}
				total += uint64(n)
				sum = crc32.Update(sum, crc32.IEEETable, f.Payload)
			default:
				if !j.verify(spool, f, total, sum) {
					return
				}
			}
		}
	}
}

func (j *receiveJob) verify(spool *os.File, f wire.Frame, total uint64, sum uint32) bool {
	probe := f.Type == wire.RecvProbe
	var fileBytes uint64
	ack := func(status byte, count int, paths []string, detail string) error {
		flags := byte(0)
		if probe {
			flags = 1
		}
		p := binary.LittleEndian.AppendUint16([]byte{flags, status}, uint16(count))
		return j.reply(wire.RecvAck, binary.LittleEndian.AppendUint32(p, sum), paths, fileBytes, detail)
	}
	if len(f.Payload) != 12 || binary.LittleEndian.Uint64(f.Payload) != total || binary.LittleEndian.Uint32(f.Payload[8:]) != sum || !probe && j.length != 0 && j.length != total {
		ack(wire.StatusCRCError, 0, nil, "归档长度或 CRC 校验失败，请重新发送")
		return false
	}
	var err error
	if probe {
		var n int
		n, err = archive.Probe(j.ctx, spool.Name())
		if err == nil {
			return ack(wire.StatusOK, n, nil, "") == nil
		}
		if errors.Is(err, archive.ErrIncomplete) {
			return ack(wire.StatusIncomplete, 0, nil, "") == nil
		}
	} else {
		if err = spool.Close(); err == nil {
			_, err = archive.Publish(j.ctx, spool.Name(), j.dir, func(paths []string, size uint64) error {
				fileBytes = size
				return ack(wire.StatusOK, len(paths), paths, "")
			})
		}
		if err == nil {
			return false
		}
	}
	if errors.Is(err, archive.ErrRollback) {
		// A lost final ACK may already have closed this transfer. Keep any
		// unresolved path in host diagnostics even after its session ends.
		j.log(wire.LogEntry{Level: wire.LevelError, Module: wire.ModuleUSB, Text: "上位机 " + err.Error()})
	}
	if j.ctx.Err() != nil {
		return false
	}
	status := byte(wire.StatusStorageError)
	detail := "无法验证或保存归档，请检查文件和保存目录"
	if errors.Is(err, archive.ErrIntegrity) || probe && (errors.Is(err, archive.ErrInvalid) || errors.Is(err, io.ErrUnexpectedEOF)) {
		status = wire.StatusCRCError
		detail = "归档完整性校验失败，请重新发送"
	}
	ack(status, 0, nil, detail)
	return false
}
