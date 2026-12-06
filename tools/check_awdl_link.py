"""Check USB session independence and a scoped IPv6 round trip on a paired Mac."""

import argparse
import subprocess
import sys

from .bridge_cli import describe_stats
from .bridge_session import BridgeConnection, open_port
from .check_health import check_board_health
from .mac_fixture import link_local, run_on_mac


def check_link(bridge, mac, alias, active):
    caps = bridge.probe()
    if caps.active != active:
        raise ValueError("USB session state changed unexpectedly")
    address = link_local(caps.mac)
    before = bridge.get_stats()
    try:
        run_on_mac(mac, alias, "mac_ipv6_echo.py", address, timeout=40)
    finally:
        after = bridge.get_stats()
        print(describe_stats(after), flush=True)
    if after.awdl_channel not in (6, 44, 149) or after.awdl_synced != 1:
        raise ValueError("missing a synchronized AWDL channel")
    if after.ucast_ok == before.ucast_ok or after.uptime_ms < before.uptime_ms:
        raise ValueError("expected unicast ACK progress without a reset")
    check_board_health(after)
    if after.usb_crc_errors != before.usb_crc_errors:
        raise ValueError("unexpected USB errors")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", help="trusted USB bridge port")
    parser.add_argument("--mac", required=True, help="paired Mac SSH destination, e.g. user@hostname")
    parser.add_argument("--host-key-alias", help="existing known_hosts identity for the paired Mac")
    args = parser.parse_args()
    try:
        with BridgeConnection(open_port(args.port)) as bridge:
            bridge.goodbye()
            check_link(bridge, args.mac, args.host_key_alias, active=False)
            bridge.open_session()
            check_link(bridge, args.mac, args.host_key_alias, active=True)
            bridge.goodbye()
            check_link(bridge, args.mac, args.host_key_alias, active=False)
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
