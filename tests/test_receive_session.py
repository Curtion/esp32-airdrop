import gzip
import io
import struct
import tempfile
import threading
import unittest
import zlib
from pathlib import Path
from unittest.mock import patch

from test_bridge_host import MemoryCdc
from test_receive_archive import TRAILER, dvzip, member
from tools.bridge_protocol import Frame, FrameDecoder, Status, Type, encode
from tools.bridge_receive import Receiver
from tools.bridge_session import BridgeConnection


def sample_archive():
    return gzip.compress(member("hello.txt", b"bridge") + TRAILER)


class ReceivePort(MemoryCdc):
    def __init__(self):
        super().__init__()
        self.host_frames = []

    def write(self, data):
        self.host_frames.extend(FrameDecoder().feed(data))
        return super().write(data)

    def approve(self, bridge, transfer):
        ask = Frame(Type.RECV_ASK, transfer, bytes(18))
        self.responses.put(encode(ask))
        if bridge.next_event() != ask:
            raise AssertionError("expected a pending RECV_ASK")
        bridge.reply_receive_ask(transfer, accept=True)


class ObservedFile(io.BytesIO):
    def __init__(self):
        super().__init__()
        self.written = threading.Event()
        self.cleaned = threading.Event()

    def write(self, data):
        size = super().write(data)
        self.written.set()
        return size

    def close(self):
        super().close()
        self.cleaned.set()


class ReceiveTests(unittest.TestCase):
    def test_receive_credit_counts_queued_frames_before_consumption_and_resets_on_abort(self):
        port = ReceivePort()
        with BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            for transfer in (0x80000001, 0x80000002):
                port.approve(bridge, transfer)
                self.assertEqual(port.host_frames[-1], Frame(0x26, transfer, b"\x01"))
                short = encode(Frame(Type.RECV_DATA, transfer, b"x"))
                full = encode(Frame(Type.RECV_DATA, transfer, bytes(4096)))
                stale = encode(Frame(Type.RECV_DATA, transfer - 1, b"old"))
                port.responses.put(short + encode(Frame(Type.RECV_BEGIN, transfer, bytes(24))) +
                                   full + stale + short + short + full + short +
                                   encode(Frame(Type.RECV_END, transfer, bytes(12))) + short * 2)
                bridge.ping(2)
                self.assertEqual([f for f in port.host_frames if f.type == 0x27],
                                 [Frame(0x27, transfer, struct.pack("<I", n)) for n in (2, 4)])
                bridge.abort_transfer(transfer, Status.ABORTED)
                self.assertEqual(bridge.next_event().type, Type.TRANSFER_ABORT)
                port.host_frames.clear()
                port.responses.put(short * 2)

    def test_invalid_second_frame_aborts_without_returning_credit(self):
        port = ReceivePort()
        transfer = 0x80000001
        with BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            port.approve(bridge, transfer)
            port.responses.put(encode(Frame(Type.RECV_BEGIN, transfer, bytes(24))) +
                               encode(Frame(Type.RECV_DATA, transfer, b"a")) +
                               encode(Frame(Type.RECV_DATA, transfer)))
            bridge.ping(3)
            self.assertEqual(bridge.next_event(), Frame(Type.TRANSFER_ABORT, transfer, bytes([Status.INVALID_ARG])))
            self.assertFalse(any(f.type == 0x27 for f in port.host_frames))

    def test_short_credit_write_fails_the_connection(self):
        class ShortWrite(ReceivePort):
            def write(self, data):
                if data[4] == Type.RECV_CREDIT:
                    return len(data) - 1
                return super().write(data)

        port = ShortWrite()
        transfer = 0x80000001
        with BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            port.approve(bridge, transfer)
            port.responses.put(encode(Frame(Type.RECV_BEGIN, transfer, bytes(24))) +
                               encode(Frame(Type.RECV_DATA, transfer, b"x")) * 2)
            with self.assertRaisesRegex(OSError, "short transfer frame write"):
                bridge.ping(4)

    def test_goodbye_rejects_pending_authorization_before_releasing_the_session(self):
        port = ReceivePort()
        with BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            ask = Frame(Type.RECV_ASK, 0x80000008, bytes(18))
            port.responses.put(encode(ask))
            self.assertEqual(bridge.next_event(), ask)
            bridge.goodbye()
            self.assertEqual(port.host_frames[-2], Frame(0x26, ask.id, b"\0"))
            self.assertEqual(port.host_frames[-1].type, Type.GOODBYE)
            with self.assertRaises(ConnectionAbortedError):
                bridge.reply_receive_ask(ask.id, accept=True)

    def test_timed_out_or_cancelled_asks_cannot_be_answered_later(self):
        transfer = 0x80000001
        ask = Frame(0x25, transfer, bytes(18))
        for reason in (Status.TIMEOUT, Status.ABORTED):
            with self.subTest(reason=reason):
                port = ReceivePort()
                with BridgeConnection(port) as bridge:
                    bridge.open_session(keepalive=False)
                    bridge.next_event()
                    port.responses.put(encode(ask))
                    self.assertEqual(bridge.next_event(), ask)
                    with self.assertRaises(ValueError):
                        bridge.reply_receive_ask(transfer, accept=2)
                    abort = Frame(Type.TRANSFER_ABORT, transfer, bytes([reason]))
                    port.responses.put(encode(abort))
                    self.assertEqual(bridge.next_event(), abort)
                    with self.assertRaises(ConnectionAbortedError):
                        bridge.reply_receive_ask(transfer, accept=True)
                    self.assertFalse(any(frame.type == 0x26 for frame in port.host_frames))
                    port.approve(bridge, transfer + 1)

    def test_only_the_matching_accepted_ask_can_start_an_archive(self):
        port = ReceivePort()
        transfer = 0x80000031
        ask = Frame(0x25, transfer, bytes(18))
        begin = Frame(0x20, transfer, bytes(24))
        with BridgeConnection(port, heartbeat_interval=.03) as bridge:
            bridge.open_session()
            bridge.next_event()
            port.responses.put(encode(begin) + encode(ask) + encode(begin))
            self.assertEqual(bridge.next_event(), ask)
            self.assertTrue(port.ping_received.wait(.5), "heartbeat stopped during authorization")
            with self.assertRaises(TimeoutError):
                bridge.next_event(.05)
            with self.assertRaises(ConnectionAbortedError):
                bridge.reply_receive_ask(transfer + 1, accept=True)
            bridge.reply_receive_ask(transfer, accept=False)
            self.assertEqual(port.host_frames[-1], Frame(0x26, transfer, b"\0"))
            with self.assertRaises(ConnectionAbortedError):
                bridge.reply_receive_ask(transfer, accept=True)
            port.responses.put(encode(begin))
            next_id = transfer + 1
            next_ask = Frame(0x25, next_id, bytes(18))
            port.responses.put(encode(next_ask))
            self.assertEqual(bridge.next_event(), next_ask)
            bridge.reply_receive_ask(next_id, accept=True)
            self.assertEqual(port.host_frames[-1], Frame(0x26, next_id, b"\x01"))
            next_begin = Frame(0x20, next_id, bytes(24))
            port.responses.put(encode(begin) + encode(next_begin))
            self.assertEqual(bridge.next_event(), next_begin)
            bridge.check_receive_active(next_id)

    def test_full_receive_queue_preserves_frames_and_routes_control_during_pause(self):
        transfer = 0x80000001
        port = ReceivePort()
        first_batch_written = threading.Event()

        class BatchFile(ObservedFile):
            def write(self, data):
                size = super().write(data)
                if self.tell() >= 12 * 4096:
                    first_batch_written.set()
                return size

        frames = [Frame(0x21, transfer, bytes([i]) * 4096) for i in range(40)]
        frames.insert(35, Frame(9, 0, b"log event"))
        frames.append(Frame(0x21, transfer, b"partial last frame"))
        frames.append(Frame(0x23, transfer, bytes(12)))
        with patch("tempfile.TemporaryFile", return_value=BatchFile()), \
             BridgeConnection(port, heartbeat_interval=.03) as bridge:
            bridge.open_session()
            bridge.next_event()
            port.approve(bridge, transfer)
            port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
            self.assertEqual(bridge.next_event().type, 0x20)
            for index, frame in enumerate(frames):
                port.responses.put(encode(frame))
                if index == 28:
                    self.assertTrue(first_batch_written.wait(1), "first batch never reached storage")
            # The pong is behind all archive frames on the serial wire.
            self.assertEqual(bridge.ping(42, timeout=.5), 42)
            self.assertLessEqual(bridge._receive_bytes, 128 * 1024)
            port.ping_received.clear()
            self.assertTrue(port.ping_received.wait(1))
            self.assertEqual([bridge.next_event() for _ in frames], frames)

    def test_spilled_data_is_released_on_abort_and_next_receive(self):
        transfer = 0x80000001
        port = ReceivePort()
        spill = ObservedFile()
        with patch("tools.bridge_session.DIRECT_RECEIVE_BYTES", 1), BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            port.approve(bridge, transfer)
            port.responses.put(encode(Frame(Type.RECV_BEGIN, transfer, bytes(24))))
            bridge.next_event()
            with patch("tempfile.TemporaryFile", return_value=spill):
                port.responses.put(encode(Frame(Type.RECV_DATA, transfer, b"old data")))
                self.assertTrue(spill.written.wait(1))
            abort = Frame(Type.TRANSFER_ABORT, transfer, bytes([Status.ABORTED]))
            begin = Frame(Type.RECV_BEGIN, transfer + 1, bytes(24))
            data = Frame(Type.RECV_DATA, transfer + 1, b"fresh data")
            port.responses.put(encode(abort))
            bridge.ping(43)  # The abort must have reached the queue before the consumer resumes.
            self.assertEqual(bridge.next_event(), abort)
            port.approve(bridge, transfer + 1)
            port.responses.put(encode(begin) + encode(data))
            self.assertEqual([bridge.next_event() for _ in range(2)], [begin, data])
            self.assertTrue(spill.cleaned.wait(1))

    def test_spill_failure_aborts_only_that_receive(self):
        transfer = 0x80000001

        class FullDisk(ObservedFile):
            def write(self, data):
                raise OSError("disk full")

        class UnreadableDisk(ObservedFile):
            def read(self, size):
                return b""

        for disk in (FullDisk(), UnreadableDisk()):
            with self.subTest(disk=type(disk).__name__), \
                 patch("tools.bridge_session.DIRECT_RECEIVE_BYTES", 1), \
                 patch("tempfile.TemporaryFile", return_value=disk):
                port = ReceivePort()
                with BridgeConnection(port) as bridge:
                    bridge.open_session(keepalive=False)
                    bridge.next_event()
                    port.approve(bridge, transfer)
                    port.responses.put(encode(Frame(Type.RECV_BEGIN, transfer, bytes(24))))
                    bridge.next_event()
                    port.responses.put(encode(Frame(Type.RECV_DATA, transfer, b"overflow")))
                    abort = Frame(Type.TRANSFER_ABORT, transfer, bytes([Status.STORAGE_ERROR]))
                    self.assertEqual(bridge.next_event(), abort)
                    self.assertEqual(bridge.ping(42), 42)
                    self.assertIn(abort, port.host_frames)
                    self.assertTrue(disk.cleaned.wait(1))

    def test_receive_budget_counts_drained_frames_as_well_as_spilled_frames(self):
        transfer = 0x80000001
        port = ReceivePort()
        with patch("tools.bridge_session.DIRECT_RECEIVE_BYTES", 1), \
             patch("tools.bridge_session.ARCHIVE_LIMIT", 4), BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            port.approve(bridge, transfer)
            begin = Frame(Type.RECV_BEGIN, transfer, bytes(24))
            port.responses.put(encode(begin) + encode(Frame(Type.RECV_DATA, transfer, b"123")))
            self.assertEqual(bridge.next_event(), begin)
            self.assertEqual(bridge.next_event().payload, b"123")
            port.responses.put(encode(Frame(Type.RECV_DATA, transfer, b"45")))
            self.assertEqual(bridge.next_event(), Frame(Type.TRANSFER_ABORT, transfer, bytes([Status.INVALID_ARG])))

    def test_malformed_only_reads_do_not_keep_an_idle_session_alive(self):
        class NoisePort(ReceivePort):
            def write(self, data):
                if data[4] == 5:
                    self.responses.put(b"ROM noise")
                    return len(data)
                return super().write(data)

        with patch("tools.bridge_session.SILENCE_SECONDS", .12), \
             BridgeConnection(NoisePort(), heartbeat_interval=.03) as bridge:
            bridge.open_session()
            bridge.next_event()
            with self.assertRaisesRegex(ConnectionError, "silent"):
                bridge.next_event(timeout=.6)

    def test_streaming_decode_rejects_corrupt_archives_immediately(self):
        transfer = 0x80000003
        wire = sample_archive()
        bad_checksum = bytearray(wire)
        bad_checksum[-8] ^= 1
        for payload, status in ((bytes(bad_checksum), Status.CRC_ERROR),
                                (gzip.compress(b"X" * 76), Status.STORAGE_ERROR)):
            with self.subTest(status=status), tempfile.TemporaryDirectory() as tmp:
                port = ReceivePort()
                with BridgeConnection(port) as bridge, Receiver(bridge, tmp, report=lambda _: None) as receiver:
                    bridge.open_session(keepalive=False)
                    bridge.next_event()
                    crc = zlib.crc32(payload)
                    port.approve(bridge, transfer)
                    for frame in (Frame(0x20, transfer, bytes(24)), Frame(0x21, transfer, payload)):
                        port.responses.put(encode(frame))
                        receiver.handle(bridge.next_event())
                    self.assertEqual(port.host_frames[-1], Frame(0x24, transfer, struct.pack("<BBHI", 0, status, 0, crc)))
                    self.assertIsNone(receiver.transfer_id)
                    self.assertEqual(list(Path(tmp).iterdir()), [])

    def test_failed_final_ack_rolls_back_only_the_newly_published_file(self):
        transfer = 0x80000003
        archive = sample_archive()
        with tempfile.TemporaryDirectory() as tmp:
            output = Path(tmp)
            original = output / "hello.txt"
            original.write_text("original")

            class UnplugAtCommit(ReceivePort):
                def write(self, data):
                    if data[4] == 0x24 and data[16:18] == bytes(2):
                        self.published_at_ack = (output / "hello (1).txt").read_bytes()
                        raise OSError("USB unplugged")
                    return super().write(data)

            port = UnplugAtCommit()
            with BridgeConnection(port) as bridge, Receiver(bridge, output, report=lambda _: None) as receiver:
                bridge.open_session(keepalive=False)
                bridge.next_event()
                port.approve(bridge, transfer)
                port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
                receiver.handle(bridge.next_event())
                port.responses.put(encode(Frame(0x21, transfer, archive)))
                with self.assertRaisesRegex(OSError, "USB unplugged"):
                    receiver.handle(bridge.next_event())
                self.assertEqual(port.published_at_ack, b"bridge")
                self.assertEqual(list(output.iterdir()), [original])
                self.assertEqual(original.read_text(), "original")

    def test_ending_or_reopening_the_session_discards_the_old_receive(self):
        transfer = 0x80000003
        for reopen in (False, True):
            with self.subTest(reopen=reopen), tempfile.TemporaryDirectory() as tmp, \
                 patch("tools.bridge_session.DIRECT_RECEIVE_BYTES", 1):
                port = ReceivePort()
                with BridgeConnection(port) as bridge, Receiver(bridge, tmp, report=lambda _: None) as receiver:
                    bridge.open_session(keepalive=False)
                    bridge.next_event()
                    port.approve(bridge, transfer)
                    port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
                    with patch.object(tempfile, "tempdir", tmp):
                        receiver.handle(bridge.next_event())
                    spill = ObservedFile()
                    with patch("tempfile.TemporaryFile", return_value=spill):
                        port.responses.put(encode(Frame(0x21, transfer, b"abc")) +
                                           encode(Frame(0x23, transfer, bytes.fromhex("0300000000000000c2412435"))))
                        self.assertTrue(spill.written.wait(1))
                    if reopen:
                        bridge.open_session(keepalive=False)
                    else:
                        bridge.goodbye()
                    receiver.handle(bridge.next_event(timeout=.25))
                    self.assertTrue(spill.cleaned.wait(1))
                    self.assertEqual(list(Path(tmp).iterdir()), [])
                    self.assertFalse(any(frame.type == 0x24 for frame in port.host_frames))

    def test_lost_session_releases_staged_files_while_cli_is_still_open(self):
        from tools.bridge_cli import display_events
        transfer = 0x80000003
        port = ReceivePort()
        archive = dvzip(member("hello.txt", b"bridge") + TRAILER, stored=True)
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port, heartbeat_interval=.05) as bridge:
            bridge.open_session()
            bridge.next_event()
            out = Path(tmp) / "received"
            with Receiver(bridge, out, report=lambda _: None) as receiver:
                port.approve(bridge, transfer)
                port.responses.put(encode(Frame(0x20, transfer, bytes(24))) +
                                   encode(Frame(0x21, transfer, archive[:-10])))
                receiver.handle(bridge.next_event())
                receiver.handle(bridge.next_event())
                self.assertTrue(list(out.iterdir()))
                port.active = False
                display_events(bridge, threading.Event(), receiver)
                self.assertEqual(list(out.iterdir()), [])

    def test_serial_read_timeout_reports_link_loss_and_releases_the_staged_files(self):
        from tools.bridge_cli import display_events

        class TimedOutPort(ReceivePort):
            def read(self, size):
                data = super().read(size)
                if data is None:
                    raise TimeoutError("USB read timed out")
                return data

        port = TimedOutPort()
        archive = dvzip(member("hello.txt", b"bridge") + TRAILER, stored=True)
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            with Receiver(bridge, tmp, report=lambda _: None) as receiver:
                port.approve(bridge, 0x80000003)
                port.responses.put(encode(Frame(0x20, 0x80000003, bytes(24))) +
                                   encode(Frame(0x21, 0x80000003, archive[:-10])))
                receiver.handle(bridge.next_event())
                receiver.handle(bridge.next_event())
                port.responses.put(None)
                with self.assertRaises(ConnectionError):
                    bridge.next_event(timeout=.5)
                display_events(bridge, threading.Event(), receiver)
                self.assertEqual(list(Path(tmp).iterdir()), [])

    def test_malformed_usb_frame_aborts_only_the_active_receive_and_resynchronizes(self):
        transfer = 0x80000003
        bad_crc = bytearray(encode(Frame(0x21, transfer, b"junk")))
        bad_crc[-1] ^= 1
        bad_length = bytes.fromhex("004144ff2100ffff0300008000000000")
        for bad in (bad_crc, bad_length):
            with self.subTest(header=bad[:16]), tempfile.TemporaryDirectory() as tmp:
                port = ReceivePort()
                with BridgeConnection(port) as bridge, Receiver(bridge, tmp, report=lambda _: None) as receiver:
                    bridge.open_session(keepalive=False)
                    bridge.next_event()
                    port.approve(bridge, transfer)
                    port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
                    receiver.handle(bridge.next_event())
                    port.responses.put(bad + encode(Frame(0x23, transfer, bytes(12))) + bad +
                                       encode(Frame(Type.RECV_ASK, transfer + 1, bytes(18))))
                    bridge.ping(42)  # All events in that OS read have now been routed.
                    self.assertEqual([frame for frame in port.host_frames if frame.type == 0x40],
                                     [Frame(0x40, transfer, b"\x07")])
                    receiver.handle(bridge.next_event())
                    self.assertIsNone(receiver.transfer_id)
                    self.assertEqual(list(Path(tmp).iterdir()), [])
                    self.assertEqual(bridge.next_event().type, Type.RECV_ASK)
                    bridge.reply_receive_ask(transfer + 1, accept=True)
                    port.responses.put(encode(Frame(Type.RECV_BEGIN, transfer + 1, bytes(24))))
                    receiver.handle(bridge.next_event())
                    self.assertEqual(receiver.transfer_id, transfer + 1)

    def test_storage_failure_during_streaming_rejects_with_storage_error_and_keeps_session(self):
        transfer = 0x80000003
        archive = sample_archive()
        port = ReceivePort()
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            with Receiver(bridge, Path(tmp), report=lambda _: None) as receiver:
                port.approve(bridge, transfer)
                port.responses.put(encode(Frame(0x20, transfer, bytes(24))) +
                                   encode(Frame(0x21, transfer, archive)))
                receiver.handle(bridge.next_event())
                with patch("os.fsync", side_effect=OSError("disk full")):
                    receiver.handle(bridge.next_event())
                self.assertEqual(port.host_frames[-1],
                                 Frame(0x24, transfer, struct.pack("<BBHI", 0, Status.STORAGE_ERROR, 0, zlib.crc32(archive))))
                self.assertIsNone(receiver.transfer_id)
                self.assertEqual(list(Path(tmp).iterdir()), [])
                self.assertEqual(bridge.ping(42), 42)

    def test_chunked_archive_publishes_proactively_on_final_data_while_fixed_waits_for_end(self):
        archive = sample_archive()
        crc = zlib.crc32(archive)
        # 1. Chunked (content_length == 0): publishes on final RECV_DATA without RECV_END.
        with tempfile.TemporaryDirectory() as tmp:
            port = ReceivePort()
            with BridgeConnection(port) as bridge, Receiver(bridge, Path(tmp), report=lambda _: None) as receiver:
                bridge.open_session(keepalive=False)
                bridge.next_event()
                transfer = 0x80000003
                prefix = archive[:-8]
                port.approve(bridge, transfer)
                for frame in (Frame(0x20, transfer, struct.pack("<6sHQQ", bytes(6), 1, 0, 6)),
                              Frame(0x21, transfer, prefix)):
                    port.responses.put(encode(frame))
                    receiver.handle(bridge.next_event())
                self.assertFalse(receiver.published)
                self.assertFalse(any(frame.type == 0x24 for frame in port.host_frames))
                port.responses.put(encode(Frame(0x21, transfer, archive[-8:])))
                receiver.handle(bridge.next_event())
                self.assertEqual((Path(tmp) / "hello.txt").read_bytes(), b"bridge")
                self.assertEqual(port.host_frames[-1], Frame(0x24, transfer, struct.pack("<BBHI", 0, 0, 1, crc)))

        # 2. Fixed-length (content_length > 0): waits for RECV_END before publishing.
        with tempfile.TemporaryDirectory() as tmp:
            port = ReceivePort()
            with BridgeConnection(port) as bridge, Receiver(bridge, Path(tmp), report=lambda _: None) as receiver:
                bridge.open_session(keepalive=False)
                bridge.next_event()
                transfer = 0x80000004
                port.approve(bridge, transfer)
                for frame in (Frame(0x20, transfer, struct.pack("<6sHQQ", bytes(6), 1, len(archive), 6)),
                              Frame(0x21, transfer, archive)):
                    port.responses.put(encode(frame))
                    receiver.handle(bridge.next_event())
                self.assertFalse(receiver.published)
                self.assertFalse(any(frame.type == 0x24 for frame in port.host_frames))
                port.responses.put(encode(Frame(0x23, transfer, struct.pack("<QI", len(archive), crc))))
                receiver.handle(bridge.next_event())
                self.assertEqual((Path(tmp) / "hello.txt").read_bytes(), b"bridge")
                self.assertEqual(port.host_frames[-1], Frame(0x24, transfer, struct.pack("<BBHI", 0, 0, 1, crc)))

    def test_pending_commit_is_cancelled_when_the_bridge_aborts(self):
        archive = sample_archive()
        transfer = 0x80000003
        port = ReceivePort()
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port, heartbeat_interval=.03) as bridge:
            bridge.open_session()
            bridge.next_event()
            with Receiver(bridge, tmp, report=lambda _: None) as receiver:
                port.approve(bridge, transfer)
                port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
                receiver.handle(bridge.next_event())

                def abort_during_file_sync(_fd):
                    port.ping_received.clear()
                    self.assertTrue(port.ping_received.wait(1), "heartbeat stopped during extraction")
                    port.responses.put(encode(Frame(0x40, transfer, bytes([12]))))
                    bridge.ping(42)  # PONG follows the abort on the wire.

                port.responses.put(encode(Frame(0x21, transfer, archive)))
                with patch("os.fsync", side_effect=abort_during_file_sync):
                    receiver.handle(bridge.next_event())
                self.assertIsNone(receiver.transfer_id)
                self.assertEqual(list(Path(tmp).iterdir()), [])
                self.assertFalse(any(frame.type == 0x24 for frame in port.host_frames))

    def test_corrupt_archive_is_discarded_before_publication(self):
        transfer = 0x80000001
        archive = sample_archive()
        port = ReceivePort()
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            with Receiver(bridge, Path(tmp), report=lambda _: None) as receiver:
                port.approve(bridge, transfer)
                for frame in (Frame(0x20, transfer, struct.pack("<6sHQQ", bytes(6), 1, len(archive), 6)),
                              Frame(0x21, transfer, archive),
                              Frame(0x23, transfer, struct.pack("<QI", len(archive), 0))):
                    port.responses.put(encode(frame))
                    receiver.handle(bridge.next_event())
            self.assertEqual(port.host_frames[-1],
                             Frame(0x24, transfer, struct.pack("<BBHI", 0, Status.CRC_ERROR, 0, zlib.crc32(archive))))
            self.assertEqual(list(Path(tmp).iterdir()), [])

    def test_commit_ack_uses_the_bridges_transfer_id(self):
        port = ReceivePort()
        with BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            transfer = 0x80001029
            port.approve(bridge, transfer)
            port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
            self.assertEqual(bridge.next_event().id, transfer)
            bridge.ack_receive(transfer, status=0, files=3, crc=0x12345678)
            self.assertEqual(port.host_frames[-1],
                             Frame(0x24, transfer, bytes.fromhex("0000030078563412")))
            with self.assertRaises(ConnectionAbortedError):
                bridge.check_receive_active(transfer)
            with self.assertRaises(ConnectionAbortedError):
                bridge.ack_receive(transfer, status=0, files=3, crc=0x12345678)
