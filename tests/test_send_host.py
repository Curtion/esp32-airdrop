import io
import struct
import tempfile
import threading
import time
import tracemalloc
import unittest
import zlib
from contextlib import redirect_stdout
from pathlib import Path
from unittest.mock import patch

from test_bridge_host import MemoryCdc
from tools.bridge_cli import display_events, shell
from tools.bridge_protocol import Frame, SendStart, SendState, Status, encode
from tools.bridge_receive import Receiver
from tools.bridge_send import Sender
from tools.bridge_session import BridgeConnection, CommandError


MAC = bytes.fromhex("aabbccddeeff")


class SendPort(MemoryCdc):
    """Serial peer can put an ACK and its unsolicited events in the same USB read."""

    def __init__(self):
        super().__init__()
        self.host_frames = []
        self.start_events = []
        self.ack = b"\x00\x00"

    def write(self, raw):
        kind, _, _, ident = struct.unpack_from("<BBHI", raw, 4)
        frame = Frame(kind, ident, bytes(raw[16:]))
        self.host_frames.append(frame)
        if kind == 0x30:
            frames = [Frame(7, ident, self.ack)]
            frames.extend(Frame(kind, ident, payload) for kind, payload in self.start_events)
            self.responses.put(b"".join(map(encode, frames)))
        return super().write(raw)


class SendWireTests(unittest.TestCase):
    def test_start_encodes_utf8_basename_and_checks_protocol_limits(self):
        valid = SendStart(MAC, 8770, 1 << 30, "桥 A.B")
        self.assertEqual(valid.encode(),
                         bytes.fromhex("aabbccddeeff 4222 0000004000000000 0700 e6a1a520412e42"))
        self.assertEqual(len(SendStart(MAC, 0, 1, "桥" * 85).encode()), 18 + 255)
        for name in ("", ".", "..", "dir/a", "dir\\a", "N\0ame", "桥" * 86, "\ud800"):
            with self.subTest(name=name), self.assertRaises(ValueError):
                SendStart(MAC, 0, 1, name).encode()
        for mac, port, size in ((bytes(5), 0, 1), (MAC, -1, 1), (MAC, 65536, 1),
                                (MAC, 0, 0), (MAC, 0, (1 << 30) + 1)):
            with self.subTest(mac=mac, port=port, size=size), self.assertRaises(ValueError):
                SendStart(mac, port, size, "a").encode()

    def test_same_id_ack_and_send_events_are_routed_independently(self):
        port = SendPort()
        port.start_events = [(0x31, b"\x02\x00"), (0x32, struct.pack("<QQ", 9, 0))]
        with BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            self.assertEqual(bridge.next_event(), Frame(17, 0, b"\0"))
            reply = bridge.request(0x30, MAC + bytes.fromhex("0000 0900000000000000 0100 61"))
            self.assertEqual(reply, Frame(7, reply.id, b"\x00\x00"))
            self.assertTrue(0 < reply.id < 0x80000000)
            for kind, payload in port.start_events:
                self.assertEqual(bridge.next_event(.3), Frame(kind, reply.id, payload))
            stray = Frame(0x31, reply.id + 1, b"\x06\x0c")
            port.responses.put(encode(stray))
            self.assertEqual(bridge.next_event(.3), stray)

    def test_lost_start_ack_aborts_that_id_and_preserves_the_session(self):
        class SilentStart(SendPort):
            def write(self, raw):
                if raw[4] == 0x30:
                    self.start_id, = struct.unpack_from("<I", raw, 8)
                    return len(raw)
                return super().write(raw)

        port = SilentStart()
        with BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            with self.assertRaises(TimeoutError):
                bridge.request(0x30, MAC + bytes.fromhex("0000 0100000000000000 0100 61"), timeout=.01)
            self.assertIn(Frame(0x40, port.start_id, b"\x0c"), port.host_frames)
            self.assertEqual(bridge.ping(42), 42)


class SendSessionTests(unittest.TestCase):
    def test_cli_releases_source_while_input_is_idle_if_serial_link_fails(self):
        class DisconnectedPort(SendPort):
            def read(self, n):
                raw = super().read(n)
                if raw is None:
                    raise ConnectionResetError("bridge unplugged")
                return raw

        port = DisconnectedPort()
        with (tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge,
              Receiver(bridge, tmp, report=lambda _: None) as receiver,
              Sender(bridge, report=lambda _: None) as sender):
            bridge.open_session(keepalive=False)
            path = Path(tmp) / "unplug"
            path.write_bytes(b"abc")
            sender.start(path, MAC)
            port.responses.put(None)
            display_events(bridge, threading.Event(), receiver, sender)
            self.assertEqual((sender.transfer_id, sender.state), (None, SendState.FAILED))
            path.unlink()

    def test_source_disappears_or_start_is_rejected_without_leaving_files_open(self):
        port = SendPort()
        with (tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge,
              Sender(bridge, report=lambda _: None) as sender):
            bridge.open_session(keepalive=False)
            with self.assertRaises(ValueError):
                sender.start(tmp, MAC)
            path = Path(tmp) / "source"
            with self.assertRaises((OSError, ValueError)):
                sender.start(path, MAC)
            path.touch()
            with self.assertRaises(ValueError):
                sender.start(path, MAC)
            self.assertFalse(any(frame.type == 0x30 for frame in port.host_frames))
            path.write_bytes(b"abc")
            port.ack = b"\x05\x00"
            with self.assertRaises(CommandError) as error:
                sender.start(path, MAC)
            self.assertEqual(error.exception.status, Status.BUSY)
            self.assertIsNone(sender.transfer_id)
            path.unlink()

    def test_multi_megabyte_file_is_streamed_within_each_grant_and_bounded_memory(self):
        class CountingPort(SendPort):
            count = crc = max_chunk = 0

            def write(self, raw):
                if raw[4] == 0x33:
                    data = raw[16:]
                    self.count += len(data)
                    self.max_chunk = max(self.max_chunk, len(data))
                    self.crc = zlib.crc32(data, self.crc)
                    return len(raw)
                return super().write(raw)

        window, step, total = 65536, 32768, (3 << 20) + 11
        port = CountingPort()
        with (tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge,
              Sender(bridge, report=lambda _: None) as sender):
            path = Path(tmp) / "stream.data"
            block = bytes(range(256)) * 128
            with path.open("wb") as f:
                for _ in range(total // step):
                    f.write(block)
                f.write(b"final bytes")
            bridge.open_session(keepalive=False)
            bridge.next_event()
            tracemalloc.start()
            try:
                tid = sender.start(path, MAC)
                port.responses.put(encode(Frame(0x31, tid, b"\x04\x00")))
                sender.handle(bridge.next_event(.3))
                for consumed in range(0, total, step):
                    allow = min(total, consumed + window)
                    port.responses.put(encode(Frame(0x32, tid, struct.pack("<QQ", allow, consumed))))
                    sender.handle(bridge.next_event(.3))
                    self.assertEqual((sender.consumed, port.count), (consumed, allow))
                self.assertLess(tracemalloc.get_traced_memory()[1], 1 << 20)
            finally:
                tracemalloc.stop()
            self.assertLessEqual(port.max_chunk, 4096)
            self.assertEqual(port.crc, zlib.crc32(path.read_bytes()))
            self.assertEqual(port.host_frames[-1], Frame(0x34, tid, struct.pack("<QI", total, port.crc)))

    def test_cancel_at_each_wire_stage_is_idempotent_and_heartbeat_stays_live(self):
        with tempfile.TemporaryDirectory() as tmp:
            port = SendPort()
            with BridgeConnection(port, heartbeat_interval=.025) as bridge, Sender(bridge, report=lambda _: None) as sender:
                bridge.open_session()
                bridge.next_event()
                path = Path(tmp) / "cancel.txt"
                path.write_bytes(b"abcdef")
                for stage in (1, 2, 3, 4):
                    with self.subTest(stage=stage):
                        tid = sender.start(path, MAC)
                        port.responses.put(encode(Frame(0x31, tid, bytes([stage, 0]))))
                        sender.handle(bridge.next_event(.3))
                        port.ping_received.clear()
                        self.assertTrue(port.ping_received.wait(.5))
                        sender.cancel()
                        sender.cancel()
                        port.responses.put(encode(Frame(0x32, tid, struct.pack("<QQ", 6, 0))) +
                                           encode(Frame(0x31, tid, b"\x06\x0c")))
                        sender.handle(bridge.next_event(.3))
                        sender.handle(bridge.next_event(.3))
                        self.assertEqual([f for f in port.host_frames if f.id == tid and f.type != 0x30],
                                         [Frame(0x40, tid, b"\x0c")])
                        self.assertEqual((sender.transfer_id, sender.state, sender.reason),
                                         (None, SendState.FAILED, Status.ABORTED))

    def test_cancel_interrupts_an_in_flight_grant_after_the_current_frame(self):
        first_write = threading.Event()

        class SlowPort(SendPort):
            def write(self, raw):
                if raw[4] == 0x33:
                    first_write.set()
                    time.sleep(.03)
                return super().write(raw)

        port = SlowPort()
        with (tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge,
              Sender(bridge, report=lambda _: None) as sender):
            path = Path(tmp) / "cancel"
            path.write_bytes(bytes(65536))
            bridge.open_session(keepalive=False)
            bridge.next_event()
            tid = sender.start(path, MAC)
            port.responses.put(encode(Frame(0x31, tid, b"\x04\0")) +
                               encode(Frame(0x32, tid, struct.pack("<QQ", 65536, 0))))
            sender.handle(bridge.next_event(.3))
            write_window = threading.Thread(target=sender.handle, args=(bridge.next_event(.3),))
            write_window.start()
            self.assertTrue(first_write.wait(.5))
            sender.cancel()
            write_window.join(1)
            self.assertFalse(write_window.is_alive())
            self.assertEqual([f.type for f in port.host_frames if f.id == tid], [0x30, 0x33, 0x40])

    def test_session_takeover_during_cancel_releases_the_pending_transfer(self):
        port = SendPort()
        with (tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge,
              Sender(bridge, report=lambda _: None) as sender):
            path = Path(tmp) / "source"
            path.write_bytes(b"abc")
            bridge.open_session(keepalive=False)
            bridge.next_event()
            tid = sender.start(path, MAC)
            sender.cancel()
            with self.assertRaises(ConnectionAbortedError):
                bridge.send_data(tid, b"x")
            bridge.open_session(keepalive=False)
            while sender.transfer_id is not None:
                sender.handle(bridge.next_event(.05))
            self.assertNotEqual(sender.start(path, MAC), tid)

    def test_cli_can_ping_and_cancel_while_sending_a_quoted_mixed_case_path(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "测试 File.TxT"
            path.write_bytes(b"data")
            port = SendPort()
            port.start_events = [(0x31, b"\x03\x00")]
            output = io.StringIO()
            with (patch("tools.bridge_cli.connect", return_value=BridgeConnection(port)),
                  patch("builtins.input", side_effect=[f'SEND AA:BB:CC:DD:EE:FF "{path}"',
                                                       "ping", "cancel", "quit"]), redirect_stdout(output)):
                shell(None, [], Path(tmp))
            frames = [frame for frame in port.host_frames if frame.type in (0x30, 0x40)]
            self.assertEqual([f.type for f in frames], [0x30, 0x40])
            self.assertEqual(frames[0].payload[18:], path.name.encode())
            self.assertEqual(frames[1], Frame(0x40, frames[0].id, b"\x0c"))
            self.assertIn("PONG", output.getvalue())

    def test_invalid_credit_aborts_without_more_data_and_releases_source(self):
        for invalid in ((9, 0), (4, 1), (1, 0), (4, 5), None):
            with self.subTest(invalid=invalid), tempfile.TemporaryDirectory() as tmp:
                port = SendPort()
                with BridgeConnection(port) as bridge, Sender(bridge, report=lambda _: None) as sender:
                    bridge.open_session(keepalive=False)
                    bridge.next_event()
                    path = Path(tmp) / "f"
                    path.write_bytes(b"12345678")
                    tid = sender.start(path, MAC)
                    frames = [Frame(0x31, tid, b"\x04\0"), Frame(0x32, tid, struct.pack("<QQ", 4, 0)),
                              Frame(0x32, tid, struct.pack("<QQ", 4, 2)),
                              Frame(0x32, tid, b"" if invalid is None else struct.pack("<QQ", *invalid))]
                    port.responses.put(b"".join(map(encode, frames)))
                    for _ in frames:
                        sender.handle(bridge.next_event(.3))
                    self.assertEqual([f for f in port.host_frames if f.type in (0x33, 0x34, 0x40)],
                                     [Frame(0x33, tid, b"1234"), Frame(0x40, tid, b"\x03")])
                    self.assertEqual((sender.state, sender.reason), (SendState.FAILED, Status.INVALID_ARG))
                    self.assertIsNone(sender.transfer_id)
                    path.unlink()

    def test_crc_failure_takeover_goodbye_and_reset_stop_stale_writes(self):
        for loss in ("crc", "takeover", "goodbye", "reset"):
            with self.subTest(loss=loss), tempfile.TemporaryDirectory() as tmp:
                port = SendPort()
                with BridgeConnection(port) as bridge, Sender(bridge, report=lambda _: None) as sender:
                    bridge.open_session(keepalive=False)
                    bridge.next_event()
                    path = Path(tmp) / "a"
                    path.write_bytes(b"data")
                    tid = sender.start(path, MAC)
                    credit = encode(Frame(0x32, tid, struct.pack("<QQ", 4, 0)))
                    port.responses.put(encode(Frame(0x31, tid, b"\x04\x00")) + credit)
                    if loss == "crc":
                        port.responses.put(credit[:-1] + b"\xff")
                        bridge.ping(42)
                    elif loss == "takeover":
                        bridge.open_session(keepalive=False)
                    elif loss == "goodbye":
                        bridge.goodbye()
                    else:
                        port.responses.put(encode(Frame(1, 0, b"\x02\x00")))
                        bridge.ping(42)
                    while sender.transfer_id is not None:
                        sender.handle(bridge.next_event(.5))
                    self.assertEqual(sender.state, SendState.FAILED)
                    self.assertFalse(any(f.type == 0x33 for f in port.host_frames))
                    if loss == "crc":
                        self.assertIn(Frame(0x40, tid, b"\x07"), port.host_frames)
                    path.unlink()

    def test_small_file_waits_for_over_the_air_progress_even_after_usb_end(self):
        port = SendPort()
        port.start_events = [(0x31, b"\x02\x00"), (0x31, b"\x03\x00"), (0x31, b"\x04\x00"),
                             (0x32, struct.pack("<QQ", 9, 0))]
        reports = []
        with (tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge,
              Sender(bridge, report=reports.append) as sender):
            bridge.open_session(keepalive=False)
            bridge.next_event()
            path = Path(tmp) / "测试 File.txt"
            path.write_bytes(b"123456789")
            tid = sender.start(path, MAC)
            name = path.name.encode("utf-8")
            self.assertEqual(port.host_frames[-1], Frame(0x30, tid, MAC + struct.pack("<HQH", 0, 9, 15) + name))
            for _ in port.start_events:
                sender.handle(bridge.next_event(.3))
            self.assertEqual(port.host_frames[-2:], [Frame(0x33, tid, b"123456789"),
                                                     Frame(0x34, tid, bytes.fromhex("09000000000000002639f4cb"))])
            self.assertEqual((sender.state, sender.consumed, sender.sent), (SendState.TRANSFERRING, 0, 9))
            for consumed in (4, 4, 9):
                port.responses.put(encode(Frame(0x32, tid, struct.pack("<QQ", 9, consumed))))
                sender.handle(bridge.next_event(.3))
                self.assertEqual(sender.consumed, consumed)
            self.assertTrue(any("4/9" in line and "KiB/s" in line for line in reports))
            self.assertEqual(sum(f.type == 0x34 for f in port.host_frames), 1)
            port.responses.put(encode(Frame(0x31, tid, b"\x05\x00")))
            sender.handle(bridge.next_event(.3))
            self.assertEqual(sender.state, SendState.DONE)
            self.assertIsNone(sender.transfer_id)
            path.unlink()

    def test_batched_drain_credits_report_wireless_rate_over_the_transfer(self):
        port = SendPort()
        size = 32783
        reports = []
        with (tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge,
              Sender(bridge, report=reports.append) as sender, patch("tools.bridge_send.time") as clock):
            path = Path(tmp) / "batched"
            path.write_bytes(bytes(size))
            bridge.open_session(keepalive=False)
            bridge.next_event()
            tid = sender.start(path, MAC)
            clock.monotonic.return_value = 10
            port.responses.put(encode(Frame(0x31, tid, b"\x04\0")) +
                               encode(Frame(0x32, tid, struct.pack("<QQ", size, 0))))
            sender.handle(bridge.next_event(.3))
            sender.handle(bridge.next_event(.3))
            clock.monotonic.return_value = 10.4
            port.responses.put(b"".join(encode(Frame(0x32, tid, struct.pack("<QQ", size, consumed)))
                                        for consumed in (16384, 32768, size)))
            for _ in range(3):
                sender.handle(bridge.next_event(.3))
            self.assertEqual(reports[-3:], [
                "Sending 16384/32783 bytes  49.9%  40.0 KiB/s avg",
                "Sending 32768/32783 bytes  99.9%  80.0 KiB/s avg",
                "Sending 32783/32783 bytes  100.0%  80.0 KiB/s avg",
            ])
