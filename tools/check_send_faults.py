"""Exercise native sender error handling against a controlled peer on the paired Mac."""

import argparse
import sys
import tempfile
import time
from pathlib import Path

from .bridge_protocol import SendState, Status, Type
from .bridge_send import Sender
from .bridge_session import BridgeConnection, open_port
from .check_peers import mac_identity
from .check_send import generate
from .mac_fixture import interactive_mac_fixture, link_local, ssh_to_mac

CASES = {"reject": Status.PEER_REJECTED, "bad-crc": Status.CRC_ERROR, "ask-timeout": Status.TIMEOUT}


class FaultBridge(BridgeConnection):
    change_checksum = False

    def send_end(self, transfer_id, total, crc):
        return super().send_end(transfer_id, total, crc ^ int(self.change_checksum))


def verify(case, bridge, ssh, peer, path):
    address = link_local(bridge.probe().mac)
    bridge.change_checksum = case == "bad-crc"
    with interactive_mac_fixture(ssh, "mac_send_faults.py", address, case, path.name, path.stat().st_size,
                                 timeout=135) as mac, Sender(bridge, report=lambda _: None) as sender:
        ready = mac.stdout.readline().split()
        if len(ready) != 2 or ready[0] != "PORT":
            raise ValueError("Mac did not open its temporary AWDL test port")
        transfer_id = sender.start(path, peer, port=int(ready[1]))
        waiting = None
        deadline = time.monotonic() + 115
        while time.monotonic() < deadline:
            try:
                event = bridge.next_event(min(deadline - time.monotonic(), 1))
            except TimeoutError:
                if mac.poll() not in (None, 0):
                    raise ValueError("Mac test peer failed")
                continue
            if event.id != transfer_id:
                continue
            sender.handle(event)
            if event.type == Type.SEND_STATE and sender.state == SendState.WAITING_ACCEPT:
                waiting = time.monotonic()
            if sender.state == SendState.FAILED:
                break
            if sender.state == SendState.DONE:
                raise ValueError("send succeeded despite injected failure")
        if waiting is None or sender.reason != CASES[case] or sender.state != SendState.FAILED:
            raise ValueError(f"{case}: expected FAILED/{CASES[case].name}, got {sender.state}/{sender.reason}")
        duration = time.monotonic() - waiting
        if case == "ask-timeout" and not 89 <= duration <= 93:
            raise ValueError(f"Ask timeout took {duration:.2f}s")
        result = mac.stdout.readline().strip()
        expected = {"ask-timeout": "ASK_CLOSED", "reject": "REJECTED", "bad-crc": "UNFINISHED "}
        if not result.startswith(expected[case]) or mac.wait(timeout=8):
            raise ValueError(f"unexpected remote observation: {result}")
        if bridge.get_stats().active_transfer != 0:
            raise ValueError("terminal failure did not release transfer")
        bridge.refresh_peers()
        print(f"PASS {case}  {sender.reason.name}  {duration:.2f}s since WAITING_ACCEPT  {result}", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port")
    parser.add_argument("--mac", required=True)
    parser.add_argument("--host-key-alias")
    parser.add_argument("--case", choices=CASES, nargs="+", default=["reject"],
                        help="selected send faults (default: reject)")
    args = parser.parse_args()
    try:
        peer, _ = mac_identity(args.mac, args.host_key_alias)
        ssh = ssh_to_mac(args.mac, args.host_key_alias)
        with tempfile.TemporaryDirectory(prefix="bridge-send-faults-") as work, FaultBridge(open_port(args.port)) as bridge:
            bridge.open_session()
            path, _ = generate(Path(work), 98317)
            for case in args.case:
                verify(case, bridge, ssh, peer, path)
        return 0
    except (OSError, ValueError, RuntimeError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
