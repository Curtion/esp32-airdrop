// Package simulator models the USB peripheral at the serial byte-stream boundary
// for desktop integration tests. It never enumerates operating-system ports.
package simulator

import (
	"encoding/binary"
	"io"
	"io/fs"
	"net"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

type Transport struct {
	mu    sync.Mutex
	ports map[serial.Port]*Bridge
}

func New() *Transport { return &Transport{ports: make(map[serial.Port]*Bridge)} }

func (t *Transport) Add(port serial.Port, name string) *Bridge {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := &Bridge{name: name, version: wire.Version, stats: [40]byte{18: 6, 19: 1}}
	t.ports[port] = b
	return b
}

func (t *Transport) List() ([]serial.Port, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var ports []serial.Port
	for p := range t.ports {
		ports = append(ports, p)
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i].Name < ports[j].Name })
	return ports, nil
}

func (t *Transport) Remove(port serial.Port) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if b := t.ports[port]; b != nil {
		b.mu.Lock()
		if b.device != nil {
			b.device.Close()
		}
		b.mu.Unlock()
	}
	delete(t.ports, port)
}

func (t *Transport) Open(p serial.Port) (io.ReadWriteCloser, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	b := t.ports[p]
	if b == nil {
		return nil, fs.ErrNotExist
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.busy || b.device != nil {
		return nil, fs.ErrPermission
	}
	host, dev := net.Pipe()
	b.device = dev
	go b.serve(dev)
	return &handle{Conn: host, bridge: b, device: dev}, nil
}

type handle struct {
	net.Conn
	bridge *Bridge
	device net.Conn
}

func (h *handle) Close() error {
	h.bridge.mu.Lock()
	defer h.bridge.mu.Unlock()
	if h.bridge.device == h.device {
		h.bridge.device = nil
	}
	return h.Conn.Close()
}

type Bridge struct {
	pongs        atomic.Uint64
	mu           sync.Mutex
	device       net.Conn
	name         string
	version      byte
	busy, silent bool
	frames       []wire.Frame
	stats        [40]byte
}

// DeliveredPongs counts heartbeat replies fully read by the host USB reader.
func (b *Bridge) DeliveredPongs() uint64 { return b.pongs.Load() }

func (b *Bridge) SetStats(p [40]byte) { b.mu.Lock(); defer b.mu.Unlock(); b.stats = p }
func (b *Bridge) SetBusy(v bool)      { b.mu.Lock(); defer b.mu.Unlock(); b.busy = v }
func (b *Bridge) SetVersion(v byte)   { b.mu.Lock(); defer b.mu.Unlock(); b.version = v }
func (b *Bridge) SetSilent(v bool)    { b.mu.Lock(); defer b.mu.Unlock(); b.silent = v }
func (b *Bridge) Received() []wire.Frame {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.frames)
}

func (b *Bridge) Emit(f wire.Frame) error {
	data, err := wire.Encode(f)
	if err != nil {
		return err
	}
	return b.EmitBytes(data)
}

func (b *Bridge) EmitBytes(data []byte) error {
	b.mu.Lock()
	dev := b.device
	b.mu.Unlock()
	if dev == nil {
		return fs.ErrClosed
	}
	_, err := dev.Write(data)
	return err
}

func (b *Bridge) serve(dev net.Conn) {
	defer dev.Close()
	var decoder wire.Decoder
	buf := make([]byte, 8192)
	for {
		n, err := dev.Read(buf)
		for _, e := range decoder.Feed(buf[:n]) {
			if e.Err != nil {
				continue
			}
			reply := b.reply(e.Frame)
			if reply != nil {
				data, _ := wire.Encode(*reply)
				if _, err := dev.Write(data); err != nil {
					return
				}
				if reply.Type == wire.Pong {
					b.pongs.Add(1)
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func (b *Bridge) reply(f wire.Frame) *wire.Frame {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.frames = append(b.frames, f)
	if b.silent {
		return nil
	}
	out := wire.Frame{ID: f.ID}
	switch f.Type {
	case wire.Hello:
		if len(f.Payload) != 4 {
			return nil
		}
		if b.version != f.Payload[0] {
			out.Type = wire.CmdAck
			out.Payload = []byte{wire.StatusUnsupportedVersion, 0}
			break
		}
		p := make([]byte, 20)
		p[0], p[1] = b.version, f.Payload[1]
		binary.LittleEndian.PutUint16(p[2:4], 4096)
		binary.LittleEndian.PutUint64(p[4:12], 1<<30)
		p[19] = byte(len(b.name))
		out.Type, out.Payload = wire.HelloAck, append(p, b.name...)
	case wire.Ping:
		out.Type, out.Payload = wire.Pong, f.Payload
	case wire.GetStats:
		out.Type, out.Payload = wire.Stats, slices.Clone(b.stats[:])
	case wire.SetLogLevel:
		out.Type, out.Payload = wire.CmdAck, []byte{0, 0}
		if len(f.Payload) != 1 || f.Payload[0] > 4 {
			out.Payload[0] = wire.StatusInvalidArg
		}
	default:
		return nil
	}
	return &out
}
