"""Hardware regression for USB peer snapshots and the paired Mac's readable name."""

import argparse
from pathlib import Path
import re
import subprocess
import sys
import time

from .bridge_protocol import Log, LogLevel, Type, decode_peers
from .bridge_session import BridgeConnection, CommandError, open_port
from .check_health import settled_idle
from .mac_fixture import link_local, ssh_to_mac


def mac_identity(destination, alias):
    output = subprocess.check_output(
        [*ssh_to_mac(destination, alias), "ifconfig awdl0 && scutil --get ComputerName"],
        encoding="utf-8", timeout=10,
    )
    match = re.search(r"(?m)^\s*ether ([0-9a-f:]{17})\s*$", output)
    if not match:
        raise ValueError("no MAC reported for awdl0")
    return bytes.fromhex(match[1].replace(":", "")), output.strip().splitlines()[-1]


class Journal:
    def __init__(self, bridge, mac):
        self.bridge = bridge
        self.mac = mac
        self.previous = None
        self.peer = None
        self.logs = []

    def read(self, timeout):
        frame = self.bridge.next_event(timeout)
        if frame.type == Type.READY:
            raise ValueError("bridge restarted during discovery")
        if frame.type == Type.PEER_LIST:
            peers = decode_peers(frame.payload)
            current = tuple(sorted((p.mac, p.name) for p in peers))
            if current == self.previous:
                raise ValueError("duplicate peer snapshot without a membership or name change")
            self.previous = current
            self.peer = next((p for p in peers if p.mac == self.mac), None)
        elif frame.type == Type.LOG:
            log = Log.decode(frame.payload)
            if self.mac.hex(":") in log.text.lower():
                self.logs.append(log.text.lower())
                print(log.text, flush=True)

    def wait(self, predicate, seconds, message):
        end = time.monotonic() + seconds
        while not predicate():
            remaining = end - time.monotonic()
            if remaining <= 0:
                raise ValueError(message)
            try:
                self.read(min(.5, remaining))
            except TimeoutError:
                pass

    def observed(self, phrase):
        return any(phrase in text for text in self.logs)


def observe_queries(ssh, address, on_listening, expected):
    source = Path(__file__).with_name("mac_peer_queries.py").read_bytes()
    with subprocess.Popen([*ssh, f"python3 - {address}"], stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE) as proc:
        try:
            proc.stdin.write(source)
            proc.stdin.close()
            proc.stdin = None
            if proc.stdout.readline().strip() != b"LISTENING":
                raise ValueError("Mac could not open the AWDL mDNS observer")
            on_listening()
            output, _ = proc.communicate(timeout=15)
            if proc.returncode or not output.startswith(b"FOUND "):
                raise ValueError("Mac mDNS observer did not complete")
            actual = set(output[6:].decode("ascii").split())
            if actual != expected:
                raise ValueError(f"expected mDNS browse {expected}, observed {actual}")
            print("PASS Mac observed browse services", sorted(actual), flush=True)
        finally:
            if proc.poll() is None:
                proc.kill()


def verify(bridge, ssh, mac, name, cached, rounds):
    bridge.goodbye()
    try:
        bridge.refresh_peers()
    except CommandError as exc:
        if exc.status != 4:
            raise
    else:
        raise ValueError("REFRESH_PEERS accepted without a session")

    # READY or older list events can precede the NO_SESSION command reply on
    # the wire. The following checks start at the new OPEN session boundary.
    while True:
        try:
            bridge.next_event(0)
        except TimeoutError:
            break
    journal = Journal(bridge, mac)
    address = link_local(bridge.probe().mac)
    observe_queries(ssh, address, lambda: bridge.open_session(LogLevel.DEBUG),
                    {"_airdrop", "_appsvcprepair"})
    journal.wait(lambda: journal.peer is not None and journal.peer.name == name, 60,
                 f"Did not discover {name!r} with current AWDL MAC {mac.hex(':')}")
    peer = journal.peer
    print(f"PEER_LIST {peer.name} {peer.mac.hex(':')} {peer.rssi} dBm flags={peer.flags}", flush=True)
    if not peer.flags & 1 or not -128 <= peer.rssi < 0:
        raise ValueError("missing traditional service or measured signal")
    if cached:
        # Diagnostics and snapshots share USB, but the log queue drains separately.
        journal.wait(lambda: journal.observed("name cache hit"), 3, "no NVS cache hit after restart")
        if journal.observed("name lookup started"):
            raise ValueError("cached peer triggered a fresh TLS lookup")
    if len(bridge.peers) != bridge.get_stats().peer_count:
        raise ValueError("PEER_LIST count differs from GET_STATS")

    warmed = None
    for number in range(1, rounds + 1):
        journal.logs.clear()
        bridge.refresh_peers(force_names=True)
        journal.wait(lambda: journal.observed("name lookup finished"), 30,
                     "forced TLS name resolution did not complete")
        if bridge.get_stats().active_transfer != 0:
            raise ValueError("discovery occupied the file transfer slot")
        after = settled_idle(bridge, f"Name lookup {number}", reference=warmed)
        if warmed is None:
            warmed = after

    # Use GET_STATS as a wire barrier after GOODBYE, then drop already delivered
    # events. A fresh snapshot after that point would cross the session boundary.
    bridge.goodbye()
    bridge.get_stats()
    while True:
        try:
            bridge.next_event(0)
        except TimeoutError:
            break
    end = time.monotonic() + 2
    while time.monotonic() < end:
        try:
            frame = bridge.next_event(max(0, end - time.monotonic()))
        except TimeoutError:
            break
        if frame.type == Type.PEER_LIST:
            raise ValueError("PEER_LIST delivered after GOODBYE")
    observe_queries(ssh, address, lambda: None, set())
    bridge.open_session(LogLevel.DEBUG, keepalive=False)
    time.sleep(16)
    if bridge.probe().active:
        raise ValueError("silent USB session did not expire")
    observe_queries(ssh, address, lambda: None, set())
    print("PASS forced lookups, snapshot change filtering, GOODBYE and idle expiry", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port")
    parser.add_argument("--mac", required=True, help="paired Mac SSH destination")
    parser.add_argument("--host-key-alias")
    parser.add_argument("--expect-cached", action="store_true",
                        help="after a bridge reboot, require an NVS hit before name lookup")
    parser.add_argument("--rounds", type=int, default=1, help="number of forced name lookups (default: 1)")
    args = parser.parse_args()
    if args.rounds < 1:
        parser.error("--rounds must be at least 1")
    try:
        mac, name = mac_identity(args.mac, args.host_key_alias)
        with BridgeConnection(open_port(args.port)) as bridge:
            verify(bridge, ssh_to_mac(args.mac, args.host_key_alias), mac, name, args.expect_cached, args.rounds)
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
