"""Check AirDrop discovery and session gating over USB and the Mac's AWDL interface."""
import argparse
import subprocess
import sys

from .bridge_cli import describe_stats
from .bridge_session import BridgeConnection, open_port
from .mac_fixture import link_local, run_on_mac


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", help="trusted USB bridge port")
    parser.add_argument("--mac", required=True, help="paired Mac SSH destination")
    parser.add_argument("--host-key-alias", help="existing known_hosts identity for the paired Mac")
    args = parser.parse_args()
    try:
        with BridgeConnection(open_port(args.port)) as bridge:
            bridge.goodbye()
            caps = bridge.probe()
            address = link_local(caps.mac)
            for active in (False, True, False):
                if active:
                    bridge.open_session()
                else:
                    bridge.goodbye()
                if bridge.probe().active != active:
                    raise ValueError("unexpected USB session state")
                print(f"Checking TLS with session {'open' if active else 'closed'}", flush=True)
                mode = [] if active else ["--inactive"]
                run_on_mac(args.mac, args.host_key_alias, "mac_discover.py", address, caps.name,
                           *mode, timeout=75)
                print(describe_stats(bridge.get_stats()), flush=True)
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
