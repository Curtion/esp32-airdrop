"""Check send cancellation and progress deadlines on a trusted bridge and its paired Mac."""

import argparse
import struct
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from .bridge_protocol import MAX_PAYLOAD, Log, LogLevel, LogModule, SendState, Status, Type
from .bridge_send import Sender
from .bridge_session import BridgeConnection, open_port
from .check_health import check_transfer_health, settled_idle
from .check_peers import mac_identity
from .check_send import generate, verify as verify_native
from .mac_fixture import interactive_mac_fixture, link_local, ssh_to_mac


WAKING = ("abort-waking", "abort-waking-immediate", "wake-timeout")
CASES = (*WAKING, "abort-connecting", "abort-waiting-accept", "abort-transferring", "credit-stall")
ADVERTISING = "AirDrop wake advertising started (100 ms interval)"
IDLE = "AirDrop wake controller idle"


class Journal:
    def __init__(self, bridge, transfer_id):
        self.bridge = bridge
        self.transfer_id = transfer_id
        self.ble = []

    def read(self, deadline):
        frame = self.bridge.next_event(max(0, deadline - time.monotonic()))
        if frame.type == Type.READY:
            raise ValueError("bridge restarted during recovery")
        if frame.type == Type.LOG:
            log = Log.decode(frame.payload)
            if log.module == LogModule.BLE:
                self.ble.append(log.text)
        if frame.type in (Type.SEND_STATE, Type.SEND_CREDIT, Type.TRANSFER_ABORT):
            if frame.id != self.transfer_id:
                raise ValueError(f"unexpected transfer event for id {frame.id}")
            return frame
        return None

    def event(self, kind, deadline):
        while time.monotonic() < deadline:
            try:
                frame = self.read(deadline)
            except TimeoutError:
                break
            if frame is None:
                continue
            if frame.type != kind:
                raise ValueError(f"expected {kind.name}, received {Type(frame.type).name} {frame.payload.hex()}")
            return frame
        raise TimeoutError(f"expected {kind.name} before deadline")

    def state(self, state, deadline, reason=Status.OK):
        frame = self.event(Type.SEND_STATE, deadline)
        if frame.payload != bytes((state, reason)):
            actual, status = frame.payload
            raise ValueError(f"expected {state.name}/{reason.name}, received {SendState(actual).name}/{Status(status).name}")
        return frame

    def expect_ble(self, text):
        deadline = time.monotonic() + 4
        while text not in self.ble:
            if self.read(deadline) is not None or time.monotonic() > deadline:
                raise ValueError(f"missing BLE diagnostic {text!r}: {self.ble}")

    def quiet(self, seconds):
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            try:
                frame = self.read(deadline)
            except TimeoutError:
                return
            if frame is not None:
                raise ValueError(f"unexpected second transfer event: {Type(frame.type).name} {frame.payload.hex()}")


def expect_line(mac, expected):
    actual = mac.stdout.readline().strip()
    if actual != expected:
        raise ValueError(f"expected paired Mac {expected}, received {actual!r}")


def reach_phase(case, journal, bridge, mac, path):
    """Return the timer origin, after observing the requested state on USB."""
    if case in WAKING:
        journal.state(SendState.WAKING, time.monotonic() + 8)
        start = time.monotonic()
        if case != "abort-waking-immediate":
            journal.expect_ble(ADVERTISING)
        return start
    journal.state(SendState.CONNECTING, time.monotonic() + 8)
    if case == "abort-connecting":
        expect_line(mac, "DISCOVER_PENDING")
        return time.monotonic()
    journal.state(SendState.WAITING_ACCEPT, time.monotonic() + 20)
    if case == "abort-waiting-accept":
        expect_line(mac, "ASK_PENDING")
        return time.monotonic()
    journal.state(SendState.TRANSFERRING, time.monotonic() + 15)
    first = journal.event(Type.SEND_CREDIT, time.monotonic() + 2)
    if struct.unpack("<QQ", first.payload) != (65536, 0):
        raise ValueError("expected unused 64 KiB initial credit")
    if case == "abort-transferring":
        # Submit half a window and cancel after the bridge has handed bytes to TLS.
        with path.open("rb") as source:
            for _ in range(32768 // MAX_PAYLOAD):
                bridge.send_data(journal.transfer_id, source.read(MAX_PAYLOAD))
        credit = journal.event(Type.SEND_CREDIT, time.monotonic() + 15)
        allow, consumed = struct.unpack("<QQ", credit.payload)
        if not 0 < consumed <= 32768 <= allow:
            raise ValueError("missing wireless progress for partially sent file")
    return time.monotonic()


def verify(case, bridge, ssh, peer, address, path, *, warmed_wake=None):
    before = bridge.get_stats()
    if before.active_transfer:
        raise ValueError("bridge busy before recovery test")
    with (interactive_mac_fixture(ssh, "mac_send_faults.py", address, case, path.name,
                                  path.stat().st_size, timeout=65) as mac,
          Sender(bridge, report=lambda _: None) as sender):
        port = mac.stdout.readline().strip().split()
        if len(port) != 2 or port[0] != "PORT" or not 0 < int(port[1]) <= 65535:
            raise ValueError(f"paired Mac did not reserve its AWDL port: {port}")
        transfer_id = sender.start(path, peer, port=int(port[1]))
        journal = Journal(bridge, transfer_id)
        start = reach_phase(case, journal, bridge, mac, path)
        beats = bridge.heartbeat_count
        active_heap = None
        if case != "abort-waking-immediate":
            active = bridge.get_stats()
            active_heap = active.free_internal_heap
            if active.active_transfer != 2:
                raise ValueError("bridge lost the active send before fault injection")
        if case == "wake-timeout":
            minimum, maximum, reason = 29, 32, Status.PEER_UNREACHABLE
        elif case == "credit-stall":
            minimum, maximum, reason = 14.5, 16.5, Status.TIMEOUT
        else:
            if case != "abort-waking-immediate":
                # A distinct valid USB send ID, deliberately outside this session's issued IDs.
                bridge.abort_transfer(transfer_id ^ 0x40000000, Status.ABORTED)
                journal.quiet(.20)
                if bridge.get_stats().active_transfer != 2:
                    raise ValueError("wrong-ID TRANSFER_ABORT cancelled the active send")
            start = time.monotonic()
            bridge.abort_transfer(transfer_id, Status.ABORTED)
            bridge.abort_transfer(transfer_id, Status.ABORTED)
            minimum, maximum, reason = 0, 1.25, Status.ABORTED
        terminal = journal.state(SendState.FAILED, start + maximum, reason)
        elapsed = time.monotonic() - start
        sender.handle(terminal)
        if not minimum <= elapsed <= maximum:
            raise ValueError(f"{case} took {elapsed:.3f}s, expected {minimum} to {maximum}s")
        pongs = bridge.heartbeat_count - beats
        if (case == "credit-stall" and pongs < 2) or (case == "wake-timeout" and pongs < 5):
            raise ValueError(f"independent USB heartbeat lost during {case} ({pongs} PONGs)")
        if case in WAKING:
            print("RELEASE", file=mac.stdin, flush=True)
            expect_line(mac, "PORT_RELEASED")
        elif case == "abort-connecting":
            expect_line(mac, "DISCOVER_CLOSED")
        elif case == "abort-waiting-accept":
            expect_line(mac, "ASK_CLOSED")
        else:
            line = mac.stdout.readline().split()
            if len(line) != 2 or line[0] != "UNFINISHED" or int(line[1]) <= 0:
                raise ValueError(f"Mac did not observe unfinished Upload: {line}")
        if mac.wait(timeout=5):
            raise ValueError("paired Mac fixture failed")
        bridge.abort_transfer(transfer_id, Status.ABORTED)
        after = bridge.get_stats()
        journal.quiet(.35)
        if case not in WAKING and journal.ble:
            raise ValueError(f"unexpected BLE activity on an open port: {journal.ble}")
        check_transfer_health(before, after)
        if not bridge.probe().active:
            raise ValueError("lost USB session during send recovery")
        if case in WAKING:
            if ADVERTISING in journal.ble:
                journal.expect_ble(IDLE)
                if journal.ble.index(IDLE) < journal.ble.index(ADVERTISING):
                    raise ValueError(f"controller teardown preceded advertising: {journal.ble}")
            after = settled_idle(bridge, case, reference=warmed_wake)
        bridge.refresh_peers()
        print(f"PASS {case}  {reason.name}  {elapsed:.3f}s  PONGs={pongs}  "
              f"free_internal_heap={before.free_internal_heap}/{active_heap}/{after.free_internal_heap}",
              flush=True)
        return after


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", help="restrict to this trusted USB bridge port")
    parser.add_argument("--mac", required=True, help="paired Mac SSH destination")
    parser.add_argument("--host-key-alias", help="paired Mac's known_hosts identity")
    parser.add_argument("--case", choices=CASES, nargs="+", default=["abort-transferring"],
                        help="selected recovery checks (default: abort-transferring)")
    args = parser.parse_args()
    try:
        ssh = ssh_to_mac(args.mac, args.host_key_alias)
        with (tempfile.TemporaryDirectory(prefix="bridge-send-recovery-") as work,
              BridgeConnection(open_port(args.port)) as bridge):
            caps = bridge.open_session(LogLevel.INFO)
            address = link_local(caps.mac)
            # Discard any startup event which preceded this session's HELLO_ACK.
            while True:
                try:
                    bridge.next_event(0)
                except TimeoutError:
                    break
            warmed_wake = None
            for case in args.case:
                path, meta = generate(Path(work), 98317)
                peer, name = mac_identity(args.mac, args.host_key_alias)
                print(f"Checking {case} on {name} awdl0={peer.hex(':')}", flush=True)
                after = verify(case, bridge, ssh, peer, address, path, warmed_wake=warmed_wake)
                if case in WAKING and warmed_wake is None:
                    warmed_wake = after
                if case == "credit-stall":
                    # Use the same open session for the very next send, through native sharingd.
                    verify_native(bridge, ssh, peer, path, meta, check_concurrency=False)
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
