"""Ticket 02 diagnostics regression on a trusted ESP32-C5 USB port."""

import argparse
import struct
import sys
import time

from .bridge_cli import describe_log, describe_stats
from .bridge_protocol import (
    HEADER_SIZE, PROTOCOL_VERSION, Capabilities, Frame, FrameDecoder, Log, LogLevel, LogModule,
    Type, command_ack, encode,
)
from .bridge_session import BridgeConnection, CommandError, TRUSTED_SERIAL, open_port
from .check_health import check_board_health
from .check_usb_session import check, wait_event


BURST_FIRST_ID = 0x40000000
BURST_COUNT = 256


class ObservedPort:
    """Observe the pipelined replies that don't belong to a BridgeConnection request."""

    def __init__(self, port):
        self.port = port
        self.decoder = FrameDecoder()
        self.frames = []
        self.unframed_bytes = 0

    def __getattr__(self, name):
        return getattr(self.port, name)

    def read(self, size):
        data = self.port.read(size)
        framed = 0
        for frame in self.decoder.feed(data):
            framed += HEADER_SIZE + len(frame.payload)
            self.frames.append(frame)
        # At read boundaries this includes any unfinished frame. Compare only
        # after a complete STATS reply with a quiet WARN session.
        self.unframed_bytes += len(data) - framed
        return data


def write_all(port, wire):
    check(port.write(wire) == len(wire), "short USB write")


def expect_ack(bridge, level_payload, status):
    reply = bridge.request(Type.SET_LOG_LEVEL, level_payload)
    check(reply.type == Type.CMD_ACK, f"SET_LOG_LEVEL returned type {reply.type:#x}")
    actual, detail = command_ack(reply.payload)
    check(actual == status, f"expected status {status}, got {actual} {detail}")
    return reply


def collect_logs(bridge, port, start, seconds, threshold):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            frame = bridge.next_event(timeout=max(0, deadline - time.monotonic()))
        except TimeoutError:
            break
        if frame.type == Type.READY:
            raise ValueError("unexpected bridge restart")
        if frame.type == Type.STATS:
            raise ValueError("unsolicited STATS")
    # Use wire order. A record from the previous threshold may still be waiting
    # in next_event() when SET_LOG_LEVEL's correlated ACK reaches the caller.
    logs = []
    for frame in port.frames[start:]:
        if frame.type != Type.LOG:
            continue
        check(frame.id == 0, "LOG has a nonzero id")
        log = Log.decode(frame.payload)
        check(log.level <= threshold and log.text,
              f"{threshold.name}: unexpected {log.level.name} {log.module.name} LOG {log.text!r}")
        logs.append(log)
    return logs


def check_idle_logs(logs):
    for log in logs:
        check(log.module in (LogModule.AWDL, LogModule.MDNS),
              f"unexpected idle LOG: {describe_log(log)}")
        print(describe_log(log), flush=True)


def delta(after, before):
    return (after - before) & 0xffffffff


def check_snapshot(stats):
    check_board_health(stats)
    check(stats.awdl_synced in (0, 1) and stats.active_transfer == 0,
          "invalid radio sync flag or unexpected active transfer")


def check_filter(bridge, port, level):
    start = len(port.frames)
    ack = expect_ack(bridge, bytes([level]), 0)
    start = port.frames.index(ack, start) + 1
    before = bridge.get_stats()
    # An on-wire bit flip costs exactly one CRC error and one eligible USB warning.
    corrupt = bytearray(encode(Frame(Type.PING, 0x30000000, b"test")))
    corrupt[12] ^= 1
    write_all(port, corrupt)
    token = struct.pack("<I", 0x12345678)
    pong = bridge.request(Type.PING, token)
    check(pong.type == Type.PONG and pong.payload == token, "expected PONG echo after bad CRC")
    after = bridge.get_stats()
    check(delta(after.usb_crc_errors, before.usb_crc_errors) == 1,
          f"{level.name}: CRC error count did not increase by exactly one")
    logs = collect_logs(bridge, port, start, .4, level)
    expected = [] if level < LogLevel.WARN else [
        (LogLevel.WARN, f"Discarding malformed frame (total {after.usb_crc_errors})")
    ]
    if level == LogLevel.DEBUG:
        expected.append((LogLevel.DEBUG, f"PING id={pong.id}"))
    usb_logs = [log for log in logs if log.module == LogModule.USB]
    actual = [(log.level, log.text) for log in usb_logs]
    check(actual == expected, f"{level.name}: expected {expected}, got {actual}")
    elapsed = delta(after.uptime_ms, before.uptime_ms)
    for log in usb_logs:
        check(delta(log.uptime_ms, before.uptime_ms) <= elapsed,
              f"{level.name}: induced USB LOG timestamp outside CRC/PING window")
    for log in logs:
        print(describe_log(log), flush=True)


def check_burst(bridge, port):
    before = bridge.get_stats()
    start = len(port.frames)
    # One USB write feeds normal PINGs faster than the bounded LOG queue drains.
    # Different timestamps verify that no PONG was skipped, duplicated or misrouted.
    pings = [Frame(Type.PING, BURST_FIRST_ID + i, struct.pack("<I", i))
             for i in range(BURST_COUNT)]
    write_all(port, b"".join(encode(frame) for frame in pings))
    bridge.get_stats()  # All preceding requests have been dispatched.
    replies = sorted((frame for frame in port.frames[start:] if BURST_FIRST_ID <= frame.id < BURST_FIRST_ID + BURST_COUNT),
                     key=lambda frame: frame.id)
    check(replies == [Frame(Type.PONG, frame.id, frame.payload) for frame in pings],
          f"incorrect burst PONGs ({len(replies)} received for {len(pings)} requests)")
    logs = collect_logs(bridge, port, start, 1.0, LogLevel.DEBUG)
    after = bridge.get_stats()
    dropped = delta(after.log_dropped, before.log_dropped)
    expected = {f"PING id={frame.id}" for frame in pings}
    usb_logs = [log for log in logs if log.module == LogModule.USB]
    elapsed = delta(after.uptime_ms, before.uptime_ms)
    for log in usb_logs:
        check(log.level == LogLevel.DEBUG and log.text in expected,
              f"unexpected or duplicate USB burst LOG {log.text!r}")
        check(delta(log.uptime_ms, before.uptime_ms) <= elapsed, "burst LOG timestamp outside PING window")
        expected.remove(log.text)
    check(usb_logs and dropped > 0 and len(expected) == dropped,
          f"missing {len(expected)} of {BURST_COUNT} PING logs; global log_dropped increased by {dropped}")
    check(after.usb_crc_errors == before.usb_crc_errors, "valid PING burst changed CRC count")
    print(f"PASS {len(replies)} PONGs, {len(usb_logs)} PING logs, {dropped} dropped", flush=True)


def check_takeover(bridge, port):
    bridge.set_log_level(LogLevel.DEBUG)
    # Two PINGs and OPEN fit in one 64-byte USB packet. Any queued DEBUG must
    # be gone by the time the new OFF session's HELLO_ACK is published.
    request_id = 0x50000000
    pings = [Frame(Type.PING, request_id + i, struct.pack("<I", i)) for i in range(2)]
    hello = Frame(Type.HELLO, request_id + 2, bytes([PROTOCOL_VERSION, 1, LogLevel.OFF, 0]))
    start = len(port.frames)
    write_all(port, b"".join(encode(frame) for frame in [*pings, hello]))
    bridge.ping(0x76543210)
    collect_logs(bridge, port, start, .4, LogLevel.DEBUG)
    frames = port.frames[start:]
    for ping in pings:
        check(Frame(Type.PONG, ping.id, ping.payload) in frames, "old session missed PING")
    acks = [i for i, frame in enumerate(frames) if frame.type == Type.HELLO_ACK and frame.id == hello.id]
    check(len(acks) == 1, "missing or duplicate takeover HELLO_ACK")
    ack = acks[0]
    check(Capabilities.decode(frames[ack].payload).active, "takeover session inactive")
    check(any(frame.type == Type.PEER_LIST and frame.id == 0 for frame in frames[ack + 1:]),
          "takeover missed initial PEER_LIST")
    check(all(frame.type != Type.LOG for frame in frames[ack + 1:]), "stale LOG after OFF takeover ACK")
    print("PASS queued DEBUG did not cross the takeover HELLO_ACK", flush=True)


def verify(port):
    with BridgeConnection(port) as bridge:
        bridge.goodbye()
        check_snapshot(bridge.get_stats())
        check(not bridge.probe().active, "GET_STATS opened an inactive session")
        print("PASS idle GET_STATS before HELLO(OPEN)", flush=True)
        expect_ack(bridge, bytes([LogLevel.DEBUG]), 4)
        bridge.open_session()
        wait_event(bridge, Type.PEER_LIST, 3)
        before = bridge.get_stats()
        initial_noise = port.unframed_bytes  # Boot text can precede the first USB frame.
        check_snapshot(before)
        print(describe_stats(before), flush=True)
        print("Checking idle WARN with a 5-second heartbeat...", flush=True)
        check_idle_logs(collect_logs(bridge, port, len(port.frames), 6, LogLevel.WARN))
        bridge.stop_keepalive()
        after = bridge.get_stats()
        check(bridge.heartbeat_count >= 1, "idle check did not include a heartbeat")
        check(5500 <= delta(after.uptime_ms, before.uptime_ms) <= 9000,
              f"unexpected six-second uptime delta {delta(after.uptime_ms, before.uptime_ms)}")
        check(after.log_dropped == before.log_dropped and after.usb_crc_errors == before.usb_crc_errors,
              "healthy idle session changed diagnostic counters")
        check(after.min_internal_heap <= before.min_internal_heap, "heap low watermark increased")
        check_snapshot(after)
        print("PASS default WARN filtered idle heartbeats and uptime advanced", flush=True)

        start = len(port.frames)
        bridge.open_session(LogLevel.INFO, keepalive=False)
        logs = collect_logs(bridge, port, start, .4, LogLevel.INFO)
        check(any(log.level == LogLevel.INFO and log.module == LogModule.SYS for log in logs),
              "INFO session open did not emit a SYS log")
        for log in logs:
            print(describe_log(log), flush=True)
        for invalid in (b"", b"\x05", b"\xff", b"\x02\x00"):
            expect_ack(bridge, invalid, 3)
        for level in LogLevel:
            check_filter(bridge, port, level)
        print("PASS dynamic filtering and five precise CRC counter increments", flush=True)
        check_burst(bridge, port)
        check_takeover(bridge, port)
        bridge.set_log_level(LogLevel.WARN)
        start = len(port.frames)
        bridge.ping()
        check_idle_logs(collect_logs(bridge, port, start, .2, LogLevel.WARN))
        print(describe_stats(bridge.get_stats()), flush=True)
        check(port.decoder.crc_errors == 0, "received a corrupt frame from the bridge")
        check(port.unframed_bytes == initial_noise,
              f"{port.unframed_bytes - initial_noise} unframed bytes appeared in the USB session")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", help="restrict the operation to this trusted port")
    parser.add_argument("--serial", default=TRUSTED_SERIAL, help="trusted USB serial number")
    args = parser.parse_args(argv)
    try:
        with open_port(args.port, serial_numbers=[args.serial]) as device:
            verify(ObservedPort(device))
        return 0
    except (OSError, ValueError, CommandError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
