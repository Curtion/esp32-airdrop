"""Check USB send credit, native Mac acceptance and the file published in Downloads."""

import argparse
import hashlib
import json
import os
import struct
import subprocess
import sys
import tempfile
import time
import zlib
from pathlib import Path

from .bridge_cli import describe_stats
from .bridge_protocol import Log, LogLevel, LogModule, SendStart, SendState, Status, Type, command_ack
from .bridge_send import Sender
from .bridge_session import BridgeConnection, CommandError, open_port
from .check_health import check_board_health, check_transfer_health
from .check_peers import mac_identity
from .mac_fixture import interactive_mac_fixture, link_local, ssh_to_mac


def generate(directory, size):
    name = f"bridge-{os.urandom(6).hex()} 发送 测试.bin"
    path = directory / name
    digest = hashlib.sha256()
    crc = written = 0
    with path.open("xb") as stream:
        while written < size:
            block = os.urandom(min(size - written, 64 * 1024))
            stream.write(block)
            digest.update(block)
            crc = zlib.crc32(block, crc)
            written += len(block)
    return path, dict(name=name, size=size, sha256=digest.hexdigest(), crc32=crc)


def require_start_status(bridge, payload, status):
    reply = bridge.request(Type.SEND_START, payload)
    if reply.type != Type.CMD_ACK or command_ack(reply.payload)[0] != status:
        raise ValueError(f"SEND_START did not report {status.name}")


def check_admission(bridge, peer):
    valid = SendStart(peer, 0, 3, "bridge.bin").encode()
    bridge.goodbye()
    require_start_status(bridge, valid, Status.NO_SESSION)
    bridge.open_session(LogLevel.WARN)
    for size, name in ((0, b"x"), ((1 << 30) + 1, b"x"), (1, b""), (1, b"x" * 256),
                       (1, b"."), (1, b".."), (1, b"a/b"), (1, b"a\\b"), (1, b"a\0b"), (1, b"\xff")):
        payload = struct.pack("<6sHQH", peer, 0, size, len(name)) + name
        require_start_status(bridge, payload, Status.INVALID_ARG)
    print("PASS SEND_START size, basename, UTF-8 and session admission", flush=True)


def check_busy(bridge, peer):
    stats = bridge.get_stats()
    check_board_health(stats)
    if stats.active_transfer != 2:
        raise ValueError("GET_STATS did not report a send transfer")
    require_start_status(bridge, SendStart(peer, 0, 3, "second.bin").encode(), Status.BUSY)
    try:
        bridge.refresh_peers(force_names=True)
    except CommandError as exc:
        if exc.status == Status.BUSY:
            return
        raise
    raise ValueError("REFRESH_PEERS accepted during a native send")


def transmit(bridge, peer, monitor, path, check_concurrency, *, port=0, on_waking=None):
    states = []
    last_credit = None
    drain = []
    started = None
    size = path.stat().st_size
    with Sender(bridge, report=lambda _: None) as sender:
        transfer_id = sender.start(path, peer, port=port)
        deadline = time.monotonic() + 240
        while time.monotonic() < deadline:
            try:
                event = bridge.next_event(.5)
            except TimeoutError:
                if monitor.poll() not in (None, 0):
                    raise OSError("native receive monitor exited before USB completion")
                continue
            if event.type == Type.READY:
                raise ValueError("bridge restarted during send")
            if event.type == Type.LOG:
                entry = Log.decode(event.payload)
                if entry.module == LogModule.BLE:
                    print(f"BLE {entry.text}", flush=True)
                    if on_waking is None:
                        raise ValueError("unexpected BLE activity on the direct path")
            if event.id != transfer_id:
                continue
            if event.type == Type.SEND_CREDIT:
                allow, consumed = struct.unpack("<QQ", event.payload)
                if last_credit is None and (allow, consumed) != (min(65536, size), 0):
                    raise ValueError(f"wrong first credit: {allow}, {consumed}")
                if last_credit and (allow < last_credit[0] or consumed < last_credit[1]):
                    raise ValueError("send credit regressed")
                if not consumed <= sender.sent <= allow <= size or allow - consumed > 65536:
                    raise ValueError("credit or wireless consumption outside the send window")
                if allow == size:
                    drain.append(consumed)
                last_credit = (allow, consumed)
            sender.handle(event)
            if event.type == Type.SEND_STATE:
                state = sender.state
                states.append(state)
                print(f"SEND_STATE {state.name}  id={transfer_id}", flush=True)
                if state == SendState.WAKING and on_waking:
                    on_waking()
                if state == SendState.WAITING_ACCEPT and check_concurrency:
                    check_busy(bridge, peer)
                    print("ALLOW", file=monitor.stdin, flush=True)
                if state == SendState.TRANSFERRING:
                    started = time.monotonic()
                if state == SendState.FAILED:
                    raise ValueError(f"send failed: {sender.reason.name}")
                if state == SendState.DONE:
                    break
        else:
            raise TimeoutError("USB send did not complete")
    expected = [SendState.CONNECTING, SendState.WAITING_ACCEPT, SendState.TRANSFERRING, SendState.DONE]
    if on_waking:
        expected.insert(0, SendState.WAKING)
    if states != expected or last_credit != (size, size):
        raise ValueError(f"unexpected state sequence {states} or final credit {last_credit}")
    if size > 32768 and not any(0 < done < size for done in drain):
        raise ValueError("missing intermediate wireless progress during final window drain")
    seconds = time.monotonic() - started
    print(f"PASS credit/consumption  {size} bytes in {seconds:.3f}s  {size / seconds / 1024:.1f} KiB/s",
          flush=True)
    return seconds


def verify(bridge, ssh, target, source, meta, *, check_concurrency, port=0, on_waking=None):
    caps = bridge.probe()
    args = [caps.name, source.name, meta["size"], meta["crc32"], meta["sha256"]]
    if check_concurrency:
        args += ["--check-busy-address", link_local(caps.mac)]
    with interactive_mac_fixture(ssh, "mac_native_receive.py", *args,
                                 imports=("mac_discover.py", "mac_receive_gate.py"), timeout=290) as monitor:
        try:
            if monitor.stdout.readline().strip() != "MAC_READY":
                raise RuntimeError("native receive monitor did not become ready")
            before = bridge.get_stats()
            duration = transmit(bridge, target, monitor, source, check_concurrency, port=port, on_waking=on_waking)
            output = monitor.stdout.read().splitlines()
            if monitor.wait(timeout=10) or (check_concurrency and "MAC_BUSY_OK" not in output):
                raise ValueError(f"native receiver did not complete all checks: {output}")
            manifests = [json.loads(line[len("MAC_STORED "):]) for line in output if line.startswith("MAC_STORED ")]
            if manifests != [meta]:
                raise ValueError(f"native file differs from USB source: {manifests}")
            after = bridge.get_stats()
            check_transfer_health(before, after)
            print(f"PASS native Downloads  {source.name}  {meta['size']} bytes  CRC-32 {meta['crc32']:08x}  "
                  f"SHA-256 {meta['sha256']}", flush=True)
            print(describe_stats(after), flush=True)
            bridge.refresh_peers()
            return duration
        finally:
            if monitor.poll() is None:
                try:
                    print("STOP", file=monitor.stdin, flush=True)
                    monitor.wait(timeout=8)
                except (OSError, subprocess.TimeoutExpired):
                    pass


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port")
    parser.add_argument("--mac", required=True)
    parser.add_argument("--host-key-alias")
    parser.add_argument("--sizes", type=int, nargs="+", default=[3145741],
                        help="send one file per size (default: one 3145741-byte file)")
    parser.add_argument("--skip-busy", action="store_true", help="time the native transfer without concurrent checks")
    args = parser.parse_args()
    if not all(1 <= size <= 128 << 20 for size in args.sizes):
        parser.error("native test file size must be between 1 byte and 128 MiB")
    try:
        target, name = mac_identity(args.mac, args.host_key_alias)
        print(f"Paired Mac {name}  awdl0={target.hex(':')}", flush=True)
        with tempfile.TemporaryDirectory(prefix="bridge-send-") as directory, BridgeConnection(open_port(args.port)) as bridge:
            check_admission(bridge, target)
            bridge.set_log_level(LogLevel.INFO)
            # A READY can already be queued from before this session's HELLO_ACK.
            while True:
                try:
                    bridge.next_event(0)
                except TimeoutError:
                    break
            for size in args.sizes:
                path, meta = generate(Path(directory), size)
                verify(bridge, ssh_to_mac(args.mac, args.host_key_alias), target, path, meta,
                       check_concurrency=not args.skip_busy)
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
