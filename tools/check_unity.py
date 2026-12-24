"""Run a bridge_unity test image over framed USB and verify every Unity verdict."""

import argparse
import re
import secrets
import time

from .bridge_protocol import Frame, FrameDecoder, Log, LogLevel, LogModule, Type, command_ack, encode
from .bridge_session import open_port


EXPECTED = {
    "test_v3_single_byte_resynchronization",
    "test_v3_payload_limit",
    "test_receive_authorization_wire",
    "test_owl_election_order_and_loop_rejection",
    "test_awdl_channel_switch_window",
    "test_mdns_compression_boundaries",
    "test_mdns_goodbye_grace_and_refresh",
    "test_ask_object_offsets_and_references",
    "test_ask_body_size_limit",
    "test_ask_file_size_overflow",
    "test_send_utf8_filename_bounds",
    "test_ask_utf16be_filename",
    "test_odc_header_filename_and_padding",
    "test_dvzip_stored_block_limits",
    "test_aes_gcm_vectors",
    "test_aes_gcm_records",
    "test_aes_cbc_records",
    "test_aes_gcm_concurrent",
    "test_aes_gcm_timing",
}
CASE = re.compile(r"test_(?:protocol|aes)\.cpp:\d+:(test_\w+):(PASS|FAIL|IGNORE)\b")
TOTALS = re.compile(r"(\d+) Tests (\d+) Failures (\d+) Ignored\s*")


def run(device, timeout):
    request_id = secrets.randbelow(0x7fffffff) + 1
    request = Frame(Type.PING, request_id, b"UNIT")
    decoder = FrameDecoder()
    deadline = time.monotonic() + timeout
    next_ping = 0.0
    started = False
    cases = {}
    while time.monotonic() < deadline:
        now = time.monotonic()
        if not started and now >= next_ping:
            device.write(encode(request))
            next_ping = now + 0.75
        for frame in decoder.feed_events(device.read(device.in_waiting or 1)):
            if frame is None:
                raise RuntimeError("invalid USB frame in test stream")
            if frame.type == Type.CMD_ACK and frame.id == request_id:
                raise RuntimeError(f"expected the Unity image, received CMD_ACK {command_ack(frame.payload)}")
            if frame.type == Type.PONG and frame.id == request_id and frame.payload == request.payload:
                started = True
                continue
            if not started or frame.type != Type.LOG or frame.id != 0:
                continue
            log = Log.decode(frame.payload)
            if log.level != LogLevel.INFO or log.module != LogModule.SYS:
                continue
            print(log.text, flush=True)
            case = CASE.match(log.text)
            if case:
                name, status = case.groups()
                if name in cases:
                    raise RuntimeError(f"duplicate Unity result for {name}")
                cases[name] = status
            totals = TOTALS.fullmatch(log.text)
            if totals:
                totals = tuple(map(int, totals.groups()))
                missing = EXPECTED - cases.keys()
                extra = cases.keys() - EXPECTED
                failures = [name for name, status in cases.items() if status != "PASS"]
                if totals != (len(EXPECTED), 0, 0) or missing or extra or failures:
                    raise RuntimeError(f"Unity totals={totals}, missing={sorted(missing)}, "
                                       f"extra={sorted(extra)}, failed/ignored={failures}")
                return
    raise TimeoutError(f"Unity timeout, received {len(cases)} cases, PONG={started}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", help="port of the trusted bridge (default: match USB serial number)")
    parser.add_argument("--timeout", type=float, default=120, help="whole-suite timeout in seconds")
    args = parser.parse_args()
    with open_port(args.port) as device:
        run(device, args.timeout)


if __name__ == "__main__":
    main()
