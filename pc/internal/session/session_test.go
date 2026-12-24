package session_test

import (
	"context"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

var portA = serial.Port{Name: "COM7", Serial: "A"}
var portB = serial.Port{Name: "COM8", Serial: "B"}

func runController(t *testing.T, ports serial.Transport, dir string) (*session.Controller, func()) {
	t.Helper()
	c := session.New(ports, dir)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	synctest.Wait()
	return c, func() { cancel(); <-done }
}

func TestOnlyBridgeOpensAtWarnAndReportsHardware(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		var handshakes [][]byte
		for _, f := range b.Received() {
			if f.Type == wire.Hello {
				handshakes = append(handshakes, f.Payload)
			}
		}
		if !reflect.DeepEqual(handshakes, [][]byte{{3, 0, 0, 0}, {3, 1, 2, 0}}) {
			t.Fatalf("handshake payloads = %v", handshakes)
		}
		s := c.Snapshot()
		if s.Phase != session.Connected || s.Info.Name != "桌边桥接器" || s.Port != portA || !s.HasStats || !s.Stats.Synced || s.Stats.Channel != 6 {
			t.Fatalf("connected hardware = %+v", s)
		}
	})
}

func count(b *simulator.Bridge, kind byte) int {
	n := 0
	for _, f := range b.Received() {
		if f.Type == kind {
			n++
		}
	}
	return n
}

func TestDisconnectReleasesPortAndSuppressesPollingUntilConnect(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		c.Disconnect()
		synctest.Wait()
		if c.Snapshot().Phase != session.Disconnected || count(b, wire.Goodbye) != 1 {
			t.Fatal("missing graceful disconnect")
		}
		external, err := ports.Open(portA)
		if err != nil {
			t.Fatalf("cannot open released port: %v", err)
		}
		external.Close()
		time.Sleep(8 * time.Second)
		if count(b, wire.Hello) != 2 {
			t.Fatal("manual disconnect reprobed the port")
		}
		c.Connect()
		synctest.Wait()
		if c.Snapshot().Phase != session.Connected || count(b, wire.Hello) != 4 {
			t.Fatal("did not reconnect without a reinsertion")
		}
	})
}

func TestMultipleBridgesRememberSelectionAndSwitchAfterHotplug(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		c, stop := runController(t, ports, dir)
		a := ports.Add(portA, "东桥接器")
		b := ports.Add(portB, "西桥接器")
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		if s := c.Snapshot(); s.Phase != session.Choosing || len(s.Bridges) != 2 || count(a, wire.Hello) != 1 || count(b, wire.Hello) != 1 {
			stop()
			t.Fatalf("choice = %+v", s)
		}
		c.Select(portB)
		synctest.Wait()
		if s := c.Snapshot(); s.Phase != session.Connected || s.Port != portB {
			stop()
			t.Fatalf("selected = %+v", s)
		}
		stop()
		c, stop = runController(t, ports, dir)
		defer stop()
		if s := c.Snapshot(); s.Port != portB || s.Phase != session.Connected {
			t.Fatalf("remembered = %+v", s)
		}
		c.Select(portA)
		synctest.Wait()
		if s := c.Snapshot(); s.Port != portA || s.Phase != session.Connected || count(b, wire.Goodbye) != 2 {
			t.Fatalf("switch = %+v", s)
		}
		ports.Remove(portB)
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		if s := c.Snapshot(); s.Port != portA || len(s.Bridges) != 1 {
			t.Fatalf("removed candidate = %+v", s)
		}
		ports.Add(portB, "西桥接器")
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		if s := c.Snapshot(); s.Port != portA || len(s.Bridges) != 2 {
			t.Fatalf("new candidate = %+v", s)
		}
	})
}

func TestOccupiedAndIncompatiblePortsHaveDistinctRecovery(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "实验桥接器")
		b.SetBusy(true)
		c, stop := runController(t, ports, dir)
		defer stop()
		if s := c.Snapshot(); s.Phase != session.Busy || s.Port != portA {
			t.Fatalf("occupied port = %+v", s)
		}
		b.SetBusy(false)
		b.SetVersion(2)
		c.Connect()
		synctest.Wait()
		if s := c.Snapshot(); s.Phase != session.Incompatible || s.Port != portA {
			t.Fatalf("incompatible port = %+v", s)
		}
		b.SetVersion(wire.Version)
		time.Sleep(10 * time.Second)
		if count(b, wire.Hello) != 1 {
			t.Fatal("incompatible bridge was automatically reprobed")
		}
		c.Connect()
		synctest.Wait()
		if c.Snapshot().Phase != session.Connected {
			t.Fatal("explicit retry failed")
		}
	})
}

func TestHeartbeatAndFifteenSecondSilenceWhileUIIsIdle(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "实验桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if p := count(b, wire.Ping); p != 2 || c.Snapshot().Phase != session.Connected {
			t.Fatalf("expected two live heartbeats, got %d", p)
		}
		b.SetSilent(true)
		time.Sleep(14 * time.Second)
		b.Emit(wire.Frame{Type: wire.Pong, ID: 99, Payload: []byte{1, 2, 3, 4}})
		synctest.Wait()
		if c.Snapshot().Phase != session.Connected {
			t.Fatal("expired before fifteen seconds")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if c.Snapshot().Phase == session.Connected {
			t.Fatal("unmatched PONG kept an inactive session alive")
		}
		b.SetSilent(false)
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if c.Snapshot().Phase != session.Connected {
			t.Fatal("failed to recover from silence")
		}
	})
}

func TestRebootSessionLossAndUnplugAutomaticallyReopen(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "实验桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		for i, event := range []wire.Frame{
			{Type: wire.Ready, Payload: []byte{wire.Version, 3}},
			{Type: wire.CmdAck, ID: 7, Payload: []byte{4, 0}},
		} {
			if err := b.Emit(event); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if count(b, wire.Hello) != 4+i*2 || c.Snapshot().Phase != session.Connected {
				t.Fatalf("did not reopen after event %#v", event)
			}
		}
		ports.Remove(portA)
		synctest.Wait()
		if c.Snapshot().Phase != session.Missing {
			t.Fatal("unplug did not release session")
		}
		ports.Add(portA, "实验桥接器")
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		if c.Snapshot().Phase != session.Connected {
			t.Fatal("reinsertion did not reopen the session")
		}
	})
}

func TestCorruptSerialInputDoesNotInterruptSession(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "实验桥接器")
		c, stop := runController(t, ports, dir)
		defer stop()
		bad, err := wire.Encode(wire.Frame{Type: wire.Ready, Payload: []byte{wire.Version, 0}})
		if err != nil {
			t.Fatal(err)
		}
		bad[len(bad)-1] ^= 0xff
		stats := make([]byte, 40)
		stats[18] = 44
		b.SetSilent(true)
		c.RefreshStats()
		synctest.Wait()
		frames := b.Received()
		good, err := wire.Encode(wire.Frame{Type: wire.Stats, ID: frames[len(frames)-1].ID, Payload: stats})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.EmitBytes(append(append([]byte("ROM boot"), bad...), good...)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := c.Snapshot(); s.CRCErrors != 1 || s.Phase != session.Connected || s.Stats.Channel != 44 || count(b, wire.Hello) != 2 {
			t.Fatalf("after corrupt input: %+v", s)
		}
	})
}

func TestHelloAndStatusUseDistinctRequestIDsOnTheWire(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桌边桥接器")
		_, stop := runController(t, ports, dir)
		defer stop()
		seen := map[uint32]bool{}
		for _, f := range b.Received() {
			if seen[f.ID] || f.ID == 0 || f.ID > 0x7fffffff {
				t.Fatalf("duplicated or invalid request ID %d", f.ID)
			}
			seen[f.ID] = true
		}
	})
}

func TestProbeTimeoutIsSharedAcrossParallelCandidates(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		a := ports.Add(portA, "兼容桥接器")
		b := ports.Add(portB, "无响应")
		z := ports.Add(serial.Port{Name: "COM10", Serial: "Z"}, "无响应")
		b.SetSilent(true)
		z.SetSilent(true)
		c, stop := runController(t, ports, dir)
		defer stop()
		if count(a, wire.Hello) != 1 || count(b, wire.Hello) != 1 || count(z, wire.Hello) != 1 {
			t.Fatal("probes did not start in parallel")
		}
		time.Sleep(800 * time.Millisecond)
		synctest.Wait()
		if s := c.Snapshot(); s.Phase != session.Connected || s.Port != portA {
			t.Fatalf("probe window exceeded: %+v", s)
		}
	})
}

type slowList struct {
	serial.Transport
	release <-chan struct{}
}

func (s slowList) List() ([]serial.Port, error) { <-s.release; return s.Transport.List() }

func TestEnumerationCannotExceedThreeSecondDiscoveryBudget(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		c, stop := runController(t, slowList{simulator.New(), release}, dir)
		defer stop()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if c.Snapshot().Phase != session.Failed {
			t.Fatalf("enumeration did not report expiration")
		}
	})
}

// Each simulated port starts with a damaged header before HELLO_ACK.
type noisyPort struct {
	io.ReadWriteCloser
	first bool
}

func (p *noisyPort) Read(buf []byte) (int, error) {
	if !p.first {
		p.first = true
		return copy(buf, []byte{0, 'A', 'D', 255, 0, 0, 255, 255, 0, 0, 0, 0, 0, 0, 0, 0}), nil
	}
	return p.ReadWriteCloser.Read(buf)
}

type noisyTransport struct{ serial.Transport }

func (s noisyTransport) Open(port serial.Port) (io.ReadWriteCloser, error) {
	h, err := s.Transport.Open(port)
	if err != nil {
		return nil, err
	}
	return &noisyPort{ReadWriteCloser: h}, nil
}

func TestBadUSBFramesLogHostWarningsDuringProbeOpenAndIdle(t *testing.T) {
	cfg := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ports := simulator.New()
		b := ports.Add(portA, "桥接器")
		c, stop := runController(t, noisyTransport{ports}, cfg)
		defer stop()
		broken, err := wire.Encode(wire.Frame{Type: wire.Ready, Payload: []byte{wire.Version, 0}})
		if err != nil {
			t.Fatal(err)
		}
		broken[12] ^= 1
		if err := b.EmitBytes(broken); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		warnings := c.Logs()
		if len(warnings) != 3 || c.Snapshot().CRCErrors != 3 || c.Snapshot().Phase != session.Connected {
			t.Fatalf("bad frames %d, warnings %+v", c.Snapshot().CRCErrors, warnings)
		}
		for _, entry := range warnings {
			if entry.Level != wire.LevelWarn || entry.Module.String() != "USB" || !strings.Contains(entry.Text, portA.Name) {
				t.Fatalf("host warning %+v", entry)
			}
		}
	})
}

func TestVersionMismatchStopsProbeOrActiveSession(t *testing.T) {
	for _, tc := range []struct {
		name  string
		probe bool
		frame wire.Frame
	}{
		{"boot during probe", true, wire.Frame{Type: wire.Ready, Payload: []byte{2, 0}}},
		{"probe reply", true, wire.Frame{Type: wire.HelloAck, Payload: append([]byte{2}, make([]byte, 19)...)}},
		{"reboot", false, wire.Frame{Type: wire.Ready, Payload: []byte{2, 0}}},
		{"command rejection", false, wire.Frame{Type: wire.CmdAck, Payload: []byte{wire.StatusUnsupportedVersion, 0}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				ports := simulator.New()
				b := ports.Add(portA, "桥接器")
				b.SetSilent(tc.probe)
				c, stop := runController(t, ports, dir)
				defer stop()
				f := tc.frame
				switch f.Type {
				case wire.HelloAck:
					f.ID = latestFrame(t, b, wire.Hello).ID
				case wire.CmdAck:
					c.RefreshPeers(true)
					synctest.Wait()
					f.ID = latestFrame(t, b, wire.RefreshPeers).ID
				}
				if err := b.Emit(f); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if s := c.Snapshot(); s.Phase != session.Incompatible || s.Port != portA || !strings.Contains(s.Message, "同时更新上位机和桥接器固件") {
					t.Fatalf("version mismatch = %+v", s)
				}
			})
		})
	}
}
