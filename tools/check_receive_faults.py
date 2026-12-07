"""Verify streaming receive commit, ACK deadlines and fault recovery on the trusted USB bridge."""

import argparse
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import time

from .bridge_protocol import Frame, ReceiveAsk, Status, Type, encode
from .bridge_receive import Receiver
from .bridge_session import BridgeConnection, open_port
from .check_usb_session import check, expect_no_session
from .mac_fixture import interactive_mac_fixture, link_local, ssh_to_mac


CASES = ("omit-end-complete", "omit-end-resume", "slow-ack", "heartbeat-loss",
         "crc-reject", "storage-reject", "cancel", "usb-crc", "ack-deadline")
SUCCESS = {"omit-end-complete", "omit-end-resume", "slow-ack", "recovery"}
CONTENTS = b"bridge receive fixture\n"


class FixturePort:
    """Insert one CRC-bad PING into a serialized USB write."""

    def __init__(self, port):
        self.port = port
        self.insert_bad_crc = False

    def __getattr__(self, name):
        return getattr(self.port, name)

    def write(self, data):
        if not self.insert_bad_crc:
            return self.port.write(data)
        self.insert_bad_crc = False
        corrupt = bytearray(encode(Frame(Type.PING, 0x70000000, b"test")))
        corrupt[12] ^= 1
        wire = corrupt + data
        check(self.port.write(wire) == len(wire), "short write during CRC check")
        return len(data)


class FixtureBridge(BridgeConnection):
    """Record the ACK actually submitted by the production Receiver."""

    last_ack = None

    def ack_receive(self, transfer_id, *, status, files, crc):
        super().ack_receive(transfer_id, status=status, files=files, crc=crc)
        self.last_ack = (transfer_id, status, files, crc)


def phase(mac, message):
    print(message, file=mac.stdin, flush=True)


def wait_frame(bridge, receiver, expected, transfer_id=None, timeout=30):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        frame = bridge.next_event(max(0, deadline - time.monotonic()))
        if frame.type == Type.READY:
            raise ValueError("bridge restarted during the receive check")
        if frame.id == 0:
            continue
        if transfer_id is None and frame.type == Type.TRANSFER_ABORT:
            continue
        check(transfer_id is None or frame.id == transfer_id, f"unexpected transfer ID {frame.id:#x}")
        if frame.type == expected:
            return frame
        if frame.type == Type.RECV_DATA and transfer_id is not None:
            receiver.handle(frame)
            continue
        raise ValueError(f"expected {expected.name}, received {frame.type:#x} {frame.payload.hex()}")
    raise TimeoutError(f"timed out waiting for {expected.name}")


def handle_ack(bridge, receiver, frame, *, status):
    bridge.last_ack = None
    receiver.handle(frame)
    expected = (frame.id, status, int(status == Status.OK), receiver.crc)
    check(bridge.last_ack == expected, f"expected RECV_ACK {expected}, received {bridge.last_ack}")


def check_summary(frame, receiver, expected):
    check(frame.payload == struct.pack("<QI", *expected),
          f"{Type(frame.type).name} disagrees with paired Mac's byte count or CRC")
    check((receiver.total, receiver.crc) == expected, "received USB data differs from the source")


def run_transfer(case, bridge, port, ssh, address, work):
    output = work / "received"
    output.mkdir(parents=True)
    target = output
    if case == "storage-reject":
        target = work / "existing-file"
        target.write_bytes(b"sentinel")
    if case in ("omit-end-complete", "omit-end-resume"):
        mode = case
    elif case in ("cancel", "usb-crc"):
        mode = "blocked"
    elif case in ("slow-ack", "heartbeat-loss", "ack-deadline", "crc-reject"):
        mode = "fixed"
    else:
        mode = "normal"
    before = bridge.get_stats()
    check(before.active_transfer == 0, "bridge was busy before /Upload")
    with (Receiver(bridge, target) as receiver,
          interactive_mac_fixture(ssh, "mac_receive_faults.py", address, mode,
                                  imports=("mac_discover.py", "mac_receive_gate.py"),
                                  timeout=170 if case == "ack-deadline" else 75) as mac):
        ask = wait_frame(bridge, receiver, Type.RECV_ASK)
        meta = ReceiveAsk.decode(ask.payload)
        check(meta.primary_name == "fixture.txt" and meta.expected_size == len(CONTENTS),
              f"unexpected RECV_ASK metadata: {meta}")
        bridge.reply_receive_ask(ask.id, accept=True)
        sent = mac.stdout.readline().split()
        check(len(sent) == 5 and sent[0] == "SENT", f"missing paired Mac archive summary: {sent}")
        first_size, first_crc, full_size, full_crc = map(int, sent[1:])
        begin = wait_frame(bridge, receiver, Type.RECV_BEGIN, ask.id)
        check(begin.id >= 0x80000001 and len(begin.payload) == 24, "invalid RECV_BEGIN")
        expected_len = full_size if mode == "fixed" else 0
        check(struct.unpack_from("<Q", begin.payload, 8)[0] == expected_len, "unexpected upload length")
        receiver.handle(begin)

        if mode == "omit-end-complete":
            bridge.last_ack = None
            deadline = time.monotonic() + 5
            while not receiver.published and time.monotonic() < deadline:
                receiver.handle(wait_frame(bridge, receiver, Type.RECV_DATA, begin.id, timeout=5))
            check(receiver.published, "chunked archive without zero chunk did not commit proactively")
            check((receiver.total, receiver.crc) == (full_size, full_crc), "streamed data differs from source")
            check(bridge.last_ack == (begin.id, Status.OK, 1, full_crc), f"unexpected ACK {bridge.last_ack}")
        elif mode == "omit-end-resume":
            while receiver.total < first_size:
                receiver.handle(wait_frame(bridge, receiver, Type.RECV_DATA, begin.id, timeout=5))
            check((receiver.total, receiver.crc) == (first_size, first_crc), "prefix mismatch")
            check(not receiver.published and not any(p for p in output.iterdir() if not p.name.startswith(".")),
                  "published before trailer")
            phase(mac, "RESUME")
            bridge.last_ack = None
            deadline = time.monotonic() + 10
            while not receiver.published and time.monotonic() < deadline:
                frame = bridge.next_event(max(0, deadline - time.monotonic()))
                if frame.id == begin.id and frame.type in (Type.RECV_DATA, Type.RECV_END):
                    receiver.handle(frame)
            check(receiver.published and bridge.last_ack == (begin.id, Status.OK, 1, full_crc),
                  f"resumed upload did not commit: {bridge.last_ack}")
        elif mode == "blocked":
            while receiver.total < first_size:
                receiver.handle(wait_frame(bridge, receiver, Type.RECV_DATA, begin.id, timeout=5))
            check((receiver.total, receiver.crc) == (first_size, first_crc) and first_size < full_size,
                  "sender did not hold a partially received archive")
            if case == "usb-crc":
                port.insert_bad_crc = True
                bridge.ping()
                abort = wait_frame(bridge, receiver, Type.TRANSFER_ABORT, begin.id, timeout=4)
                check(abort.payload == bytes([Status.CRC_ERROR]), "expected TRANSFER_ABORT(CRC_ERROR)")
                receiver.handle(abort)
            else:
                bridge.abort_transfer(begin.id, Status.ABORTED)
                abort = wait_frame(bridge, receiver, Type.TRANSFER_ABORT, begin.id, timeout=4)
                check(abort.payload == bytes([Status.ABORTED]), "host cancellation reason changed")
                receiver.handle(abort)
        elif case == "storage-reject":
            bridge.last_ack = None
            deadline = time.monotonic() + 5
            while bridge.last_ack is None and time.monotonic() < deadline:
                frame = bridge.next_event(max(0, deadline - time.monotonic()))
                if frame.id == begin.id and frame.type in (Type.RECV_DATA, Type.RECV_END):
                    receiver.handle(frame)
            check(bridge.last_ack and bridge.last_ack[1] == Status.STORAGE_ERROR,
                  f"expected STORAGE_ERROR ACK, got {bridge.last_ack}")
        elif mode == "normal":
            bridge.last_ack = None
            deadline = time.monotonic() + 10
            while not receiver.published and time.monotonic() < deadline:
                frame = bridge.next_event(max(0, deadline - time.monotonic()))
                if frame.id == begin.id and frame.type in (Type.RECV_DATA, Type.RECV_END):
                    receiver.handle(frame)
            check(receiver.published and bridge.last_ack == (begin.id, Status.OK, 1, full_crc),
                  f"recovery upload failed: {bridge.last_ack}")
        else:
            end = wait_frame(bridge, receiver, Type.RECV_END, begin.id)
            end_time = time.monotonic()
            check_summary(end, receiver, (full_size, full_crc))
            if case in ("heartbeat-loss", "ack-deadline"):
                if case == "heartbeat-loss":
                    bridge.stop_keepalive()
                    bridge.ping()
                    start, seconds = time.monotonic(), 15
                else:
                    start, seconds = end_time, 120
                abort = wait_frame(bridge, receiver, Type.TRANSFER_ABORT, begin.id,
                                   timeout=max(0, start + seconds + 1.5 - time.monotonic()))
                elapsed = time.monotonic() - start
                check(seconds - 1 <= elapsed <= seconds + 1.5,
                      f"expected {seconds}s deadline, observed {elapsed:.2f}s")
                if case == "ack-deadline":
                    check(abort.payload == bytes([Status.TIMEOUT]), "expected TRANSFER_ABORT(TIMEOUT)")
                receiver.handle(abort)
                print(f"{case} aborted after {elapsed:.2f}s", flush=True)
            else:
                if case == "slow-ack":
                    beats = bridge.heartbeat_count
                    time.sleep(16.2)
                    check(bridge.heartbeat_count >= beats + 3, "missed the independent 5s heartbeats")
                phase(mac, "CHECK_PENDING")
                check(mac.stdout.readline().strip() == "PENDING", "sender did not wait for final ACK")
                check(not any(p for p in output.iterdir() if not p.name.startswith(".")),
                      "file appeared before final ACK handling")
                if case == "crc-reject":
                    end = Frame(end.type, end.id, struct.pack("<QI", full_size, full_crc ^ 1))
                    status = Status.CRC_ERROR
                else:
                    status = Status.OK
                handle_ack(bridge, receiver, end, status=status)

        phase(mac, "RESULT")
        result = mac.stdout.readline().strip()
        check(mac.wait(timeout=5) == 0, f"paired Mac fixture failed ({result!r})")
        if case in SUCCESS:
            check(result == "HTTP 200", f"expected HTTP 200, received {result!r}")
            check({p.name: p.read_bytes() for p in output.iterdir()} == {"fixture.txt": CONTENTS},
                  "published files differ from the source")
        else:
            check(result == "CLOSED" or (result.startswith("HTTP ") and 400 <= int(result[5:]) <= 599),
                  f"expected HTTP failure or closed upload, received {result!r}")
            check(not receiver.published and not any(output.iterdir()), "failed transfer published files")
            if case == "storage-reject":
                check(target.read_bytes() == b"sentinel", "storage failure changed the existing file")
        check(receiver.transfer_id is None, "host still holds a receive transfer")

    after = bridge.get_stats()
    check(after.active_transfer == 0, "bridge did not release receive transfer")
    check((after.usb_crc_errors - before.usb_crc_errors) & 0xffffffff == int(case == "usb-crc"),
          "unexpected USB CRC error count")
    check(bridge.probe().active == (case != "heartbeat-loss"), "unexpected session state after transfer")
    print(f"PASS {case}  {result}", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", help="restrict to this trusted USB bridge port")
    parser.add_argument("--mac", required=True, help="paired Mac SSH destination")
    parser.add_argument("--host-key-alias", help="paired Mac's known_hosts identity")
    parser.add_argument("--case", choices=CASES, nargs="+", action="extend",
                        help="selected receive faults (default: omit-end-complete)")
    args = parser.parse_args()
    cases = args.case or ["omit-end-complete"]
    ssh = ssh_to_mac(args.mac, args.host_key_alias)
    try:
        with tempfile.TemporaryDirectory(prefix="bridge-receive-faults-") as temporary:
            port = FixturePort(open_port(args.port))
            with FixtureBridge(port) as bridge:
                caps = bridge.open_session()
                check(caps.mac != bytes(6) and not caps.mac[0] & 1, "invalid bridge AWDL MAC")
                address = link_local(caps.mac)
                try:
                    while True:
                        bridge.next_event(timeout=0)
                except TimeoutError:
                    pass
                for index, case in enumerate(cases):
                    work = Path(temporary, f"{index}-{case}")
                    print(f"Checking {case}", flush=True)
                    run_transfer(case, bridge, port, ssh, address, work)
                    if case == "heartbeat-loss":
                        expect_no_session(bridge)
                        bridge.open_session()
                # Each next case already exercises the released receive slot.
                if cases[-1] not in SUCCESS:
                    run_transfer("recovery", bridge, port, ssh, address, Path(temporary, "recovery"))
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
