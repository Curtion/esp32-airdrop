"""Exercise delayed port readiness through the paired Mac's native AirDrop receiver."""

import argparse
from pathlib import Path
import subprocess
import sys
import tempfile

from .bridge_protocol import LogLevel
from .bridge_session import BridgeConnection, open_port
from .check_health import check_transfer_health, settled_idle
from .check_peers import mac_identity
from .check_send import generate, verify
from .mac_fixture import interactive_mac_fixture, link_local, ssh_to_mac


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port")
    parser.add_argument("--mac", required=True)
    parser.add_argument("--host-key-alias")
    parser.add_argument("--trigger", choices=("advertisement", "timer"), default="advertisement",
                        help="open the paired Mac test port on exact BLE evidence or a controlled delay")
    args = parser.parse_args()
    try:
        peer, _ = mac_identity(args.mac, args.host_key_alias)
        ssh = ssh_to_mac(args.mac, args.host_key_alias)
        with BridgeConnection(open_port(args.port)) as bridge, tempfile.TemporaryDirectory(prefix="bridge-wake-") as work:
            caps = bridge.open_session(LogLevel.INFO)
            path, meta = generate(Path(work), 98317)
            with interactive_mac_fixture(ssh, "mac_wake_relay.py", link_local(caps.mac), args.trigger,
                                         imports=("mac_send_faults.py",), timeout=145) as relay:
                port = relay.stdout.readline().split()
                if len(port) != 2 or port[0] != "PORT":
                    raise RuntimeError("Mac relay did not reserve an AWDL port")
                before = bridge.get_stats()
                try:
                    verify(bridge, ssh, peer, path, meta, check_concurrency=False, port=int(port[1]),
                           on_waking=lambda: print("WAKING", file=relay.stdin, flush=True))
                finally:
                    if relay.poll() is None:
                        try:
                            print("STOP", file=relay.stdin, flush=True)
                        except BrokenPipeError:
                            pass
                lines = relay.stdout.read().splitlines()
                if relay.wait(timeout=10) or not any(row.startswith(f"LISTEN {args.trigger} ") for row in lines):
                    raise RuntimeError(f"Mac relay did not confirm {args.trigger} readiness")
                print(*lines, sep="\n", flush=True)
                after = settled_idle(bridge, "Native send after wake")
                check_transfer_health(before, after)
                print(f"Idle free internal heap: {before.free_internal_heap} -> {after.free_internal_heap}", flush=True)
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
