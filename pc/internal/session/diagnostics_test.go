package session_test

import (
	"encoding/binary"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
)

func TestDiagnosticsRequestsSnapshotsWhileWindowIsOpen(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		p := simulator.New()
		b := p.Add(portA, "桥接器")
		c, stop := runController(t, p, dir)
		defer stop()
		initial := count(b, wire.GetStats)
		c.SetDiagnosticsOpen(true)
		synctest.Wait()
		if count(b, wire.GetStats) != initial+1 {
			t.Fatal("opening did not request a snapshot")
		}
		c.RefreshStats()
		synctest.Wait()
		if count(b, wire.GetStats) != initial+2 {
			t.Fatal("refresh did not request a snapshot")
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if count(b, wire.GetStats) != initial+3 {
			t.Fatal("missing periodic snapshot")
		}
		c.SetDiagnosticsOpen(false)
		synctest.Wait()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if count(b, wire.GetStats) != initial+3 {
			t.Fatal("still polling after close")
		}
	})
}

func TestDiagnosticsChangesLevelOnlyOnMatchingAckAndRestoresWarnOnClose(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		p := simulator.New()
		b := p.Add(portA, "桥接器")
		c, stop := runController(t, p, dir)
		defer stop()
		c.SetDiagnosticsOpen(true)
		synctest.Wait()
		b.SetSilent(true)
		c.SetLogLevel(wire.LevelDebug)
		synctest.Wait()
		frames := b.Received()
		f := frames[len(frames)-1]
		if f.Type != wire.SetLogLevel || string(f.Payload) != "\x04" {
			t.Fatalf("DEBUG request: %+v", f)
		}
		ack := wire.Frame{Type: wire.CmdAck, ID: f.ID + 1, Payload: []byte{0, 0}}
		if err := b.Emit(ack); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if state := c.Snapshot(); state.LogLevel != wire.LevelWarn || !state.LevelPending {
			t.Fatalf("unconfirmed change: %+v", state)
		}
		ack.ID = f.ID
		if err := b.Emit(ack); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if state := c.Snapshot(); state.LogLevel != wire.LevelDebug || state.LevelPending {
			t.Fatalf("confirmed level: %+v", state)
		}
		c.SetDiagnosticsOpen(false)
		synctest.Wait()
		frames = b.Received()
		f = frames[len(frames)-1]
		if f.Type != wire.SetLogLevel || string(f.Payload) != "\x02" {
			t.Fatalf("WARN request: %+v", f)
		}
	})
}

func logPayload(level, module byte, uptime uint32, msg string) []byte {
	p := []byte{level, module}
	p = binary.LittleEndian.AppendUint32(p, uptime)
	p = binary.LittleEndian.AppendUint16(p, uint16(len(msg)))
	return append(p, msg...)
}

func TestLogStreamKeepsNewest2000ValidEventsInArrivalOrder(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		p := simulator.New()
		b := p.Add(portA, "桥接器")
		c, stop := runController(t, p, dir)
		defer stop()
		var data []byte
		push := func(id uint32, payload []byte) {
			frame, err := wire.Encode(wire.Frame{Type: wire.Log, ID: id, Payload: payload})
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, frame...)
		}
		for n := range 2003 {
			push(0, logPayload(1+byte(n%4), byte(n%6), uint32(n), "日志"))
		}
		push(23, logPayload(1, 0, 1, "wrong ID"))
		for _, msg := range []string{"\x1b[2J", "A\u0085B", "bad\n", string([]byte{255}), string(slices.Repeat([]byte{'a'}, 257))} {
			push(0, logPayload(1, 0, 1, msg))
		}
		push(0, logPayload(0, 0, 0, "off"))
		push(0, logPayload(5, 0, 0, "level"))
		push(0, logPayload(2, 6, 0, "module"))
		push(0, append(logPayload(2, 0, 0, "size"), 'X'))
		push(0, []byte{1, 2})
		if err := b.EmitBytes(data); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		logs := c.Logs()
		if len(logs) != 2000 {
			t.Fatalf("kept %d", len(logs))
		}
		for i, e := range logs {
			n := i + 3
			if e.UptimeMS != uint32(n) || e.Text != "日志" || byte(e.Level) != 1+byte(n%4) || byte(e.Module) != byte(n%6) {
				t.Fatalf("entry %d: %+v", i, e)
			}
		}
	})
}

func TestDiagnosticsDiscardsStaleStatsAndReportsMissingResponse(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		p := simulator.New()
		b := p.Add(portA, "桥接器")
		c, stop := runController(t, p, dir)
		defer stop()
		b.SetSilent(true)
		c.RefreshStats()
		synctest.Wait()
		frames := b.Received()
		id := frames[len(frames)-1].ID
		payload := make([]byte, 40)
		payload[18] = 149
		if err := b.Emit(wire.Frame{Type: wire.Stats, ID: id - 1, Payload: payload}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if c.Snapshot().Stats.Channel != 6 {
			t.Fatal("accepted stale snapshot")
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if c.Snapshot().StatsMessage == "" {
			t.Fatal("snapshot timeout was not reported")
		}
		b.SetSilent(false)
		c.RefreshStats()
		synctest.Wait()
		if c.Snapshot().StatsMessage != "" {
			t.Fatal("timeout persisted after refresh")
		}
	})
}

func TestCloseRestoresWarnIfDebugWasSentButItsAckWasLost(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		p := simulator.New()
		b := p.Add(portA, "桥接器")
		c, stop := runController(t, p, dir)
		defer stop()
		c.SetDiagnosticsOpen(true)
		synctest.Wait()
		b.SetSilent(true)
		c.SetLogLevel(wire.LevelDebug)
		synctest.Wait()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if c.Snapshot().DiagnosticMessage == "" {
			t.Fatal("missing level timeout")
		}
		c.SetDiagnosticsOpen(false)
		synctest.Wait()
		frames := b.Received()
		f := frames[len(frames)-1]
		if f.Type != wire.SetLogLevel || string(f.Payload) != "\x02" {
			t.Fatalf("did not restore WARN: %v", f)
		}
	})
}
