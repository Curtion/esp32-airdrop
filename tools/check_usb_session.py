"""Ticket 01 on-board regression. Use --require-ready to include a fresh boot."""

import argparse
import sys
import time

from .bridge_cli import describe
from .bridge_protocol import Frame, MAGIC, PROTOCOL_VERSION, Status, Type, command_ack, decode_peers, encode
from .bridge_session import BridgeConnection, CommandError, TRUSTED_SERIAL, open_port


def check(condition, message):
    if not condition:
        raise ValueError(message)


class RegressionPort:
    """Decorate exactly one outbound frame while preserving the same USB handle."""

    def __init__(self, port):
        self.port = port
        self.corrupt_next = False

    def __getattr__(self, name):
        return getattr(self.port, name)

    def write(self, data):
        if not self.corrupt_next:
            return self.port.write(data)
        self.corrupt_next = False
        bad_crc = bytearray(encode(Frame(Type.PING, 0x7ffffffe, data)))
        bad_crc[12] ^= 1
        # The next magic starts inside the oversized header, and the real PING
        # starts inside the CRC-invalid frame. Dropping a whole frame loses it.
        oversized = MAGIC + bytes.fromhex("05000110")
        wire = b"boot noise\r\n" + oversized + bad_crc
        if self.port.write(wire) != len(wire):
            raise OSError("short write during stream recovery check")
        return len(data)


def wait_event(bridge, kind, timeout):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        frame = bridge.next_event(max(0, deadline - time.monotonic()))
        if frame.type == kind:
            check(frame.id == 0, f"{kind.name} must use event id 0")
            return frame.payload
    raise TimeoutError(f"missing {kind.name}")


def expect_no_session(bridge):
    try:
        bridge.ping(timeout=.8)
    except CommandError as exc:
        check(exc.status == 4, f"expected NO_SESSION, got {exc}")
        return
    raise ValueError("inactive session answered PING")


def verify(port, *, require_ready, ready_timeout, expected_mac):
    with BridgeConnection(port) as bridge:
        if require_ready:
            ready = wait_event(bridge, Type.READY, ready_timeout)
            check(len(ready) == 2 and ready[0] == PROTOCOL_VERSION and ready[1] > 0, f"invalid READY {ready.hex()}")
            print(f"READY protocol={ready[0]} reset_reason={ready[1]}", flush=True)

        caps = bridge.probe()
        print(describe(caps), flush=True)
        check(caps.max_payload == 4096 and caps.max_file_size == 1 << 30, "incorrect USB transfer limits")
        check(caps.firmware and caps.name, "missing firmware version or display name")
        check(caps.mac != bytes(6) and not (caps.mac[0] & 1), "invalid AWDL MAC")
        if expected_mac:
            check(caps.mac == expected_mac, f"unexpected AWDL MAC {caps.mac.hex(':')}")
        if require_ready:
            check(not caps.active, "session active immediately after boot")

        bridge.goodbye()
        expect_no_session(bridge)
        check(not bridge.probe().active, "PROBE opened an inactive session")
        reply = bridge.request(Type.HELLO, bytes([PROTOCOL_VERSION - 1, 0, 0, 0]))
        check(reply.type == Type.CMD_ACK and command_ack(reply.payload)[0] == Status.UNSUPPORTED_VERSION,
              "expected CMD_ACK(UNSUPPORTED_VERSION)")

        bridge.open_session(keepalive=False)
        decode_peers(wait_event(bridge, Type.PEER_LIST, 3))
        check(bridge.probe().active, "PROBE changed active session")
        bridge.open_session(keepalive=False)
        decode_peers(wait_event(bridge, Type.PEER_LIST, 3))
        port.corrupt_next = True
        bridge.ping(0x039e7a41)
        check(bridge.probe().active, "session lost during byte-stream recovery")
        bridge.goodbye()
        expect_no_session(bridge)
        print("PASS probe, version, takeover, resynchronization, GOODBYE", flush=True)

        bridge.open_session()
        wait_event(bridge, Type.PEER_LIST, 3)
        print("Checking independent 5-second heartbeats...", flush=True)
        time.sleep(16)
        check(bridge.heartbeat_count >= 3, f"only {bridge.heartbeat_count} PONGs in 16 seconds")
        bridge.ping(0x12345678)
        bridge.stop_keepalive()
        print("Checking 15-second firmware inactivity timeout...", flush=True)
        time.sleep(16)
        expect_no_session(bridge)
        check(not bridge.probe().active, "PROBE still reports an active session after timeout")
        print("PASS keepalive, timeout, NO_SESSION", flush=True)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", help="trusted serial device (autodetected by default)")
    parser.add_argument("--serial", default=TRUSTED_SERIAL, help="trusted USB serial number")
    parser.add_argument("--require-ready", action="store_true", help="require a READY event before HELLO")
    parser.add_argument("--ready-timeout", type=float, default=10, help="seconds to await READY")
    args = parser.parse_args(argv)
    expected_mac = (bytes.fromhex("12bda3dc62a6")
                    if args.serial.casefold() == TRUSTED_SERIAL.casefold() else None)
    try:
        with open_port(args.port, serial_numbers=[args.serial]) as device:
            port = RegressionPort(device)
            verify(port, require_ready=args.require_ready, ready_timeout=args.ready_timeout,
                   expected_mac=expected_mac)
        return 0
    except (OSError, ValueError, CommandError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
