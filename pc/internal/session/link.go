package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

type traffic struct {
	warn func(string, error)
	next atomic.Uint32
	bad  atomic.Uint64
}
type link struct {
	traffic   *traffic
	portName  string
	port      io.ReadWriteCloser
	events    chan wire.Event
	done      chan struct{}
	once      sync.Once
	writes    sync.Mutex
	lastWrite <-chan struct{}
	ping      atomic.Uint64 // outstanding request ID in the high word, token in the low word
}

func (l *link) close() {
	l.once.Do(func() { close(l.done); l.port.Close() })
}

func (l *link) read() {
	defer close(l.events)
	var parser wire.Decoder
	buf := make([]byte, 32768)
	for {
		n, err := l.port.Read(buf)
		for _, event := range parser.Feed(buf[:n]) {
			if event.Err != nil {
				l.traffic.bad.Add(1)
				l.traffic.warn(l.portName, event.Err)
			}
			select {
			case l.events <- event:
			case <-l.done:
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (l *link) requestID() uint32 {
	for {
		if id := l.traffic.next.Add(1) & 0x7fffffff; id != 0 {
			return id
		}
	}
}

func (l *link) write(f wire.Frame) error {
	return l.writeIf(f, nil)
}

// Check the transfer while holding its serial write slot so a queued
// source frame cannot escape after TRANSFER_ABORT or GOODBYE.
func (l *link) writeIf(f wire.Frame, before func() error) error {
	return l.writeReserved(l.reserveWrite(), f, before)
}

func (l *link) writeRawIf(data []byte, before func() error) error {
	slot := l.reserveWrite()
	defer close(slot.done)
	if slot.previous != nil {
		select {
		case <-slot.previous:
		case <-l.done:
			return io.ErrClosedPipe
		}
	}
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	n, err := l.port.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

type writeSlot struct {
	previous <-chan struct{}
	done     chan struct{}
}

func (l *link) reserveWrite() writeSlot {
	l.writes.Lock()
	defer l.writes.Unlock()
	slot := writeSlot{l.lastWrite, make(chan struct{})}
	l.lastWrite = slot.done
	return slot
}

func (l *link) writeReserved(slot writeSlot, f wire.Frame, before func() error) error {
	defer close(slot.done)
	if slot.previous != nil {
		select {
		case <-slot.previous:
		case <-l.done:
			return io.ErrClosedPipe
		}
	}
	data, err := wire.Encode(f)
	if err != nil {
		return err
	}
	if before != nil {
		if err := before(); err != nil {
			return err
		}
	}
	n, err := l.port.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

// Reserve ABORT before publishing the terminal outcome. A pending serial
// write may finish, but later sends and GOODBYE must follow the abort.
func (l *link) abortSend(id uint32, reason byte) {
	slot := l.reserveWrite()
	go func() {
		timer := time.AfterFunc(commandTimeout, l.close)
		defer timer.Stop()
		if err := l.writeReserved(slot, wire.Frame{Type: wire.TransferAbort, ID: id, Payload: []byte{reason}}, nil); err != nil {
			l.close()
		}
	}()
}

func (l *link) request(kind byte, payload []byte) error {
	return l.write(wire.Frame{Type: kind, ID: l.requestID(), Payload: payload})
}

// Keep the reader running after OPEN so unsolicited frames in the same read as
// HELLO_ACK are delivered to the newly established session.
func handshake(ctx context.Context, traffic *traffic, ports serial.Transport, port serial.Port, open bool) (*link, wire.Capabilities, error) {
	var info wire.Capabilities
	h, err := ports.Open(port)
	if err != nil {
		return nil, info, err
	}
	l := &link{traffic: traffic, port: h, portName: port.Name, events: make(chan wire.Event, 256), done: make(chan struct{})}
	stop := context.AfterFunc(ctx, l.close)
	success := false
	defer func() {
		stop()
		if !success {
			l.close()
		}
	}()
	go l.read()
	id := l.requestID()
	if err := l.write(wire.Frame{Type: wire.Hello, ID: id, Payload: wire.HelloPayload(open)}); err != nil {
		return nil, info, err
	}
	for {
		select {
		case <-ctx.Done():
			return nil, info, ctx.Err()
		case e, ok := <-l.events:
			if !ok {
				return nil, info, io.EOF
			}
			if e.Err != nil {
				continue
			}
			if e.Frame.Type == wire.Ready && e.Frame.ID == 0 {
				if _, err := wire.ParseReady(e.Frame.Payload); errors.Is(err, wire.ErrUnsupportedVersion) {
					return nil, info, err
				}
			}
			if e.Frame.ID != id {
				continue
			}
			switch e.Frame.Type {
			case wire.HelloAck:
				info, err = wire.ParseHelloAck(e.Frame.Payload)
				if err != nil {
					return nil, info, err
				}
				if open && !info.Active {
					return nil, info, errors.New("桥接器未开启会话")
				}
				if !stop() {
					return nil, info, ctx.Err()
				}
				success = true
				return l, info, nil
			case wire.CmdAck:
				status, detail, err := wire.ParseAck(e.Frame.Payload)
				if err != nil {
					return nil, info, err
				}
				if status == wire.StatusUnsupportedVersion {
					return nil, info, wire.ErrUnsupportedVersion
				}
				return nil, info, fmt.Errorf("桥接器拒绝握手（%d）%s", status, detail)
			}
		}
	}
}

func (l *link) heartbeat() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-l.done:
			return
		case now := <-t.C:
			id, token := l.requestID(), uint32(now.UnixMilli())
			l.ping.Store(uint64(id)<<32 | uint64(token))
			if l.write(wire.Frame{Type: wire.Ping, ID: id, Payload: wire.PingPayload(token)}) != nil {
				l.close()
				return
			}
		}
	}
}

func (l *link) goodbye() {
	// A wedged or unplugged peripheral must not keep the COM handle on exit.
	deadline := time.AfterFunc(250*time.Millisecond, l.close)
	defer deadline.Stop()
	_ = l.request(wire.Goodbye, nil)
	l.close()
}
