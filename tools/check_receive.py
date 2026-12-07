"""Verify native AirDrop from the paired Mac through USB down to the published files."""

import argparse
import hashlib
import json
import shlex
import subprocess
import sys
import tempfile
import time
import zlib
from contextlib import nullcontext
from pathlib import Path

from .bridge_cli import describe_stats
from .bridge_protocol import Log, LogLevel, Status, Type
from .bridge_receive import Receiver
from .bridge_session import BridgeConnection, CommandError, open_port
from .check_health import check_board_health, check_transfer_health
from .mac_fixture import ssh_to_mac


def verify_file(path, meta):
    digest = hashlib.sha256()
    crc = size = 0
    with path.open("rb") as file:
        for block in iter(lambda: file.read(1 << 16), b""):
            size += len(block)
            crc = zlib.crc32(block, crc)
            digest.update(block)
    if (size, crc, digest.hexdigest()) != (meta["size"], meta["crc32"], meta["sha256"]):
        raise ValueError(f"size or digest differs for {path.name}")
    print(f"PASS {path.name}  {size} bytes  CRC-32 {crc:08x}  SHA-256 {digest.hexdigest()}", flush=True)


def check_busy(bridge):
    stats = bridge.get_stats()
    check_board_health(stats)
    if stats.active_transfer != 1:
        raise ValueError("GET_STATS did not report the receive transfer")
    try:
        bridge.refresh_peers(force_names=True)
    except CommandError as exc:
        if exc.status == Status.BUSY:
            return
        raise
    raise ValueError("name refresh accepted during receive")


def check_paused_consumer(bridge, frame):
    print("Pausing the Windows archive consumer for 17 seconds", flush=True)
    initial_heartbeats = bridge.heartbeat_count
    resume_at = time.monotonic() + 17
    while (remaining := resume_at - time.monotonic()) > 0:
        bridge.check_receive_active(frame.id)
        time.sleep(min(.1, remaining))
    bridge.check_receive_active(frame.id)
    heartbeats = bridge.heartbeat_count - initial_heartbeats
    if heartbeats < 2:
        raise ValueError(f"only {heartbeats} heartbeat replies during the pause")
    check_busy(bridge)
    print(f"PASS paused consumer  17 seconds  {heartbeats} heartbeats  GET_STATS and BUSY",
          flush=True)


def verify(bridge, ssh, sizes, output, *, caps=None, pause_consumer=False):
    caps = caps or bridge.open_session(LogLevel.INFO)
    before = bridge.get_stats()
    print(describe_stats(before), flush=True)
    cmd = shlex.join(["python3", "-", caps.name, *map(str, sizes)])
    source = Path(__file__).with_name("mac_native_send.py").read_bytes()
    started = finished = None
    with Receiver(bridge, output, report=lambda line: print(line, flush=True), auto_accept=True) as receiver:
        with tempfile.TemporaryFile() as log, subprocess.Popen(
                [*ssh, cmd], stdin=subprocess.PIPE, stdout=log, stderr=subprocess.STDOUT) as proc:
            try:
                proc.stdin.write(source)
                proc.stdin.close()
                deadline = time.monotonic() + 420
                while proc.poll() is None and time.monotonic() < deadline:
                    try:
                        frame = bridge.next_event(.3)
                    except TimeoutError:
                        continue
                    if frame.type == Type.READY and started is not None:
                        raise ValueError("bridge rebooted during receive")
                    if frame.type == Type.TRANSFER_ABORT and frame.id >= 0x80000001:
                        raise ValueError(f"transfer {frame.id:#x} aborted, reason {frame.payload.hex()}")
                    if frame.type == Type.RECV_BEGIN:
                        if started is not None:
                            raise ValueError("duplicate receive BEGIN")
                        started = time.monotonic()
                        check_busy(bridge)
                    if pause_consumer and frame.type == Type.RECV_DATA:
                        check_paused_consumer(bridge, frame)
                        pause_consumer = False
                    if frame.type == Type.LOG:
                        entry = Log.decode(frame.payload)
                        print(f"{entry.module.name} {entry.text}", flush=True)
                    receiver.handle(frame)
                    if finished is None and receiver.published:
                        finished = time.monotonic()
                if proc.poll() is None:
                    raise TimeoutError("native picker timed out")
            finally:
                if proc.poll() is None:
                    proc.kill()
                proc.wait()
                log.seek(0)
                lines = log.read().decode("utf-8", errors="replace").splitlines()
                for line in lines:
                    print(line, flush=True)
    if proc.returncode or "NATIVE_SENT" not in lines:
        raise ValueError("native AirDrop did not confirm successful delivery")
    manifest, = [json.loads(line[len("NATIVE_INPUT "):]) for line in lines if line.startswith("NATIVE_INPUT ")]
    paths = {path.name: path for path in receiver.published}
    if started is None or finished is None or set(paths) != {item["name"] for item in manifest}:
        raise ValueError(f"native source filenames differ from published files: {list(paths)}")
    for item in manifest:
        verify_file(paths[item["name"]], item)
    size = sum(item["size"] for item in manifest)
    duration = finished - started
    print(f"PASS native receive  {size} bytes in {duration:.3f}s  {size / duration / 1024:.1f} KiB/s", flush=True)
    after = bridge.get_stats()
    print(describe_stats(after), flush=True)
    check_transfer_health(before, after)
    bridge.refresh_peers()
    return duration


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port")
    parser.add_argument("--mac", required=True)
    parser.add_argument("--host-key-alias")
    parser.add_argument("--sizes", nargs="+", type=int, default=[3 * 1024 * 1024 + 13],
                        help="size of each random file in one native AirDrop batch")
    parser.add_argument("--output", type=Path, help="keep published test files in this directory")
    parser.add_argument("--pause-consumer", action="store_true",
                        help="pause archive consumption for 17 seconds and verify USB heartbeat and control replies")
    args = parser.parse_args()
    if not all(0 < size <= 128 << 20 for size in args.sizes) or sum(args.sizes) > 128 << 20:
        parser.error("the native test batch must be between 1 byte and 128 MiB")
    destination = nullcontext(args.output) if args.output else tempfile.TemporaryDirectory(prefix="bridge-receive-")
    try:
        with destination as output, BridgeConnection(open_port(args.port)) as bridge:
            verify(bridge, ssh_to_mac(args.mac, args.host_key_alias), args.sizes, Path(output),
                   pause_consumer=args.pause_consumer)
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
