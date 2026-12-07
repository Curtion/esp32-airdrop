"""Measure both native AirDrop directions in one heartbeat session on a paired Mac."""

import argparse
from pathlib import Path
import subprocess
import sys
import tempfile

from .bridge_protocol import LogLevel
from .bridge_session import BridgeConnection, open_port
from .check_health import check_board_health, check_transfer_health, settled_idle
from .check_peers import mac_identity
from .check_receive import verify as receive
from .check_send import generate, verify as send
from .mac_fixture import ssh_to_mac


def run(args):
    ssh = ssh_to_mac(args.mac, args.host_key_alias)
    with BridgeConnection(open_port(args.port)) as bridge:
        caps = bridge.open_session(LogLevel.INFO)
        before = bridge.get_stats()
        check_board_health(before)
        while True:
            try:
                bridge.next_event(0)
            except TimeoutError:
                break
        if before.usb_crc_errors or before.log_dropped or before.active_transfer:
            raise ValueError("benchmark must begin on a healthy idle bridge")
        warmed = None
        for number in range(1, args.rounds + 1):
            print(f"Round {number}", flush=True)
            with tempfile.TemporaryDirectory(prefix="bridge-bidir-") as work:
                directory = Path(work)
                source, meta = generate(directory, args.size)
                received = receive(bridge, ssh, [args.size], directory, caps=caps)
                peer, name = mac_identity(args.mac, args.host_key_alias)
                print(f"Sending to {name} ({peer.hex(':')})", flush=True)
                sent = send(bridge, ssh, peer, source, meta, check_concurrency=True)
            after = settled_idle(bridge, f"Round {number}", reference=warmed)
            check_transfer_health(before, after)
            if not bridge.probe().active:
                raise ValueError(f"lost USB session after round {number}")
            if warmed is None:
                warmed = after
            print(f"PASS round={number} bytes/direction={args.size} "
                  f"send={args.size / 1024 / sent:.2f} KiB/s receive={args.size / 1024 / received:.2f} KiB/s",
                  flush=True)
            before = after


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port")
    parser.add_argument("--mac", required=True)
    parser.add_argument("--host-key-alias")
    parser.add_argument("--rounds", type=int, default=1, help="receive and send once per round (default: 1)")
    parser.add_argument("--size", type=int, default=(10 << 20) + 13, help="random source bytes per direction")
    args = parser.parse_args()
    if not (1 <= args.rounds <= 20 and 1 <= args.size <= 128 << 20):
        parser.error("use 1..20 rounds and a file size from 1 byte to 128 MiB")
    try:
        run(args)
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
