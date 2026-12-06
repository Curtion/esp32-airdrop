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
            port.responses.put(encode(Frame(Type.RECV_BEGIN, transfer, bytes(24))))
            bridge.next_event()
            with patch("tempfile.TemporaryFile", return_value=spill):
                port.responses.put(encode(Frame(Type.RECV_DATA, transfer, b"old data")))
                self.assertTrue(spill.written.wait(1))
            abort = Frame(Type.TRANSFER_ABORT, transfer, bytes([Status.ABORTED]))
            begin = Frame(Type.RECV_BEGIN, transfer + 1, bytes(24))
            data = Frame(Type.RECV_DATA, transfer + 1, b"fresh data")
            port.responses.put(encode(abort) + encode(begin) + encode(data))
            bridge.ping(43)  # The abort must have reached the queue before the consumer resumes.
            self.assertEqual([bridge.next_event() for _ in range(3)], [abort, begin, data])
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

    def test_probe_distinguishes_incomplete_archives_from_irreparable_damage(self):
        transfer = 0x80000003
        wire = sample_archive()
        bad_checksum = bytearray(wire)
        bad_checksum[-8] ^= 1
        block = dvzip(member("hello.txt", b"bridge") + TRAILER)
        for payload, status in ((wire[:1], 8), (block[:-1], 8), (bytes(bad_checksum), 7),
                                (gzip.compress(b"X" * 76), 9)):
            with self.subTest(status=status), tempfile.TemporaryDirectory() as tmp:
                port = ReceivePort()
                with BridgeConnection(port) as bridge, Receiver(bridge, tmp, report=lambda _: None) as receiver:
                    bridge.open_session(keepalive=False)
                    bridge.next_event()
                    crc = zlib.crc32(payload)
                    for frame in (Frame(0x20, transfer, bytes(24)), Frame(0x21, transfer, payload),
                                  Frame(0x22, transfer, struct.pack("<QI", len(payload), crc))):
                        port.responses.put(encode(frame))
                        receiver.handle(bridge.next_event())
                    self.assertEqual(port.host_frames[-1], Frame(0x24, transfer, struct.pack("<BBHI", 1, status, 0, crc)))
                    self.assertEqual(receiver.transfer_id, transfer if status == 8 else None)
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
                for frame in (Frame(0x20, transfer, bytes(24)), Frame(0x21, transfer, archive)):
                    port.responses.put(encode(frame))
                    receiver.handle(bridge.next_event())
                port.responses.put(encode(Frame(0x23, transfer, struct.pack("<QI", len(archive), zlib.crc32(archive)))))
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

    def test_lost_session_releases_staged_archive_while_cli_is_still_open(self):
        from tools.bridge_cli import display_events
        transfer = 0x80000003
        port = ReceivePort()
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port, heartbeat_interval=.05) as bridge:
            bridge.open_session()
            bridge.next_event()
            with Receiver(bridge, Path(tmp) / "received", report=lambda _: None) as receiver:
                port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
                with patch.object(tempfile, "tempdir", tmp):
                    receiver.handle(bridge.next_event())
                self.assertTrue(list(Path(tmp).iterdir()))
                port.active = False
                display_events(bridge, threading.Event(), receiver)
                self.assertEqual(list(Path(tmp).iterdir()), [])

    def test_serial_read_timeout_reports_link_loss_and_releases_the_staged_archive(self):
        from tools.bridge_cli import display_events

        class TimedOutPort(ReceivePort):
            def read(self, size):
                data = super().read(size)
                if data is None:
                    raise TimeoutError("USB read timed out")
                return data

        port = TimedOutPort()
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            with Receiver(bridge, tmp, report=lambda _: None) as receiver:
                port.responses.put(encode(Frame(0x20, 0x80000003, bytes(24))))
                with patch.object(tempfile, "tempdir", tmp):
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
                    port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
                    receiver.handle(bridge.next_event())
                    port.responses.put(bad + encode(Frame(0x23, transfer, bytes(12))) + bad +
                                       encode(Frame(0x20, transfer + 1, bytes(24))))
                    bridge.ping(42)  # All events in that OS read have now been routed.
                    self.assertEqual([frame for frame in port.host_frames if frame.type == 0x40],
                                     [Frame(0x40, transfer, b"\x07")])
                    receiver.handle(bridge.next_event())
                    self.assertIsNone(receiver.transfer_id)
                    self.assertEqual(list(Path(tmp).iterdir()), [])
                    receiver.handle(bridge.next_event())
                    self.assertEqual(receiver.transfer_id, transfer + 1)

    def test_unreadable_staged_archive_rejects_probe_with_storage_error(self):
        transfer = 0x80000003
        port = ReceivePort()
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            with Receiver(bridge, Path(tmp), report=lambda _: None) as receiver:
                port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
                receiver.handle(bridge.next_event())
                port.responses.put(encode(Frame(0x22, transfer, bytes(12))))
                with patch("os.fstat", side_effect=OSError("disk is offline")):
                    receiver.handle(bridge.next_event())
                self.assertEqual(port.host_frames[-1], Frame(0x24, transfer, bytes.fromhex("0109000000000000")))
                self.assertIsNone(receiver.transfer_id)
                self.assertEqual(list(Path(tmp).iterdir()), [])

    def test_full_spool_can_fail_both_flush_and_close_without_losing_the_session(self):
        transfer = 0x80000003
        port = ReceivePort()
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            with Receiver(bridge, tmp, report=lambda _: None) as receiver:
                spool = tempfile.NamedTemporaryFile(dir=tmp, delete=False)
                close_file = spool.close

                def full_spool():
                    close_file()
                    raise OSError("disk full")

                with patch("tempfile.NamedTemporaryFile", return_value=spool):
                    port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
                    receiver.handle(bridge.next_event())
                port.responses.put(encode(Frame(0x22, transfer, bytes(12))))
                with (patch.object(spool, "flush", side_effect=OSError("disk full")),
                      patch.object(spool, "close", side_effect=full_spool)):
                    receiver.handle(bridge.next_event())
                self.assertEqual(port.host_frames[-1], Frame(0x24, transfer, bytes.fromhex("0109000000000000")))
                self.assertEqual(list(Path(tmp).iterdir()), [])
                self.assertEqual(bridge.ping(42), 42)

    def test_chunked_archive_survives_an_incomplete_probe_and_publishes_only_on_end(self):
        archive = sample_archive()
        transfer = 0x80000003
        port = ReceivePort()
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            with Receiver(bridge, Path(tmp), report=lambda _: None) as receiver:
                prefix = archive[:-8]  # Everything except the gzip footer.
                for frame in (Frame(0x20, transfer, struct.pack("<6sHQQ", bytes(6), 1, 0, 6)),
                              Frame(0x21, transfer, prefix),
                              Frame(0x22, transfer, struct.pack("<QI", len(prefix), zlib.crc32(prefix)))):
                    port.responses.put(encode(frame))
                    receiver.handle(bridge.next_event())
                self.assertEqual(port.host_frames[-1], Frame(0x24, transfer, struct.pack("<BBHI", 1, 8, 0, zlib.crc32(prefix))))
                self.assertEqual(list(Path(tmp).iterdir()), [])
                port.responses.put(encode(Frame(0x21, transfer, archive[-8:])))
                receiver.handle(bridge.next_event())
                crc = zlib.crc32(archive)
                port.responses.put(encode(Frame(0x22, transfer, struct.pack("<QI", len(archive), crc))))
                receiver.handle(bridge.next_event())
                self.assertEqual(port.host_frames[-1], Frame(0x24, transfer, struct.pack("<BBHI", 1, 0, 1, crc)))
                self.assertEqual(list(Path(tmp).iterdir()), [])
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
                for frame in (Frame(0x20, transfer, bytes(24)), Frame(0x21, transfer, archive)):
                    port.responses.put(encode(frame))
                    receiver.handle(bridge.next_event())

                def abort_during_file_sync(_fd):
                    port.ping_received.clear()
                    self.assertTrue(port.ping_received.wait(1), "heartbeat stopped during extraction")
                    port.responses.put(encode(Frame(0x40, transfer, bytes([12]))))
                    bridge.ping(42)  # PONG follows the abort on the wire.

                port.responses.put(encode(Frame(0x23, transfer, struct.pack("<QI", len(archive), zlib.crc32(archive)))))
                with patch("os.fsync", side_effect=abort_during_file_sync):
                    receiver.handle(bridge.next_event())
                self.assertIsNone(receiver.transfer_id)
                self.assertEqual(list(Path(tmp).iterdir()), [])
                self.assertFalse(any(frame.type == 0x24 for frame in port.host_frames))

    def test_corrupt_archive_is_discarded_before_publication(self):
        transfer = 0x80000001
        port = ReceivePort()
        with tempfile.TemporaryDirectory() as tmp, BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            with Receiver(bridge, Path(tmp), report=lambda _: None) as receiver:
                for frame in (Frame(0x20, transfer, bytes(24)), Frame(0x21, transfer, b"abc"),
                              Frame(0x23, transfer, struct.pack("<QI", 3, 0))):
                    port.responses.put(encode(frame))
                    receiver.handle(bridge.next_event())
            self.assertEqual(port.host_frames[-1],
                             Frame(0x24, transfer, bytes.fromhex("00070000c2412435")))
            self.assertEqual(list(Path(tmp).iterdir()), [])

    def test_commit_ack_uses_the_bridges_transfer_id(self):
        port = ReceivePort()
        with BridgeConnection(port) as bridge:
            bridge.open_session(keepalive=False)
            bridge.next_event()
            transfer = 0x80001029
            port.responses.put(encode(Frame(0x20, transfer, bytes(24))))
            self.assertEqual(bridge.next_event().id, transfer)
            bridge.ack_receive(transfer, probe=False, status=0, files=3, crc=0x12345678)
            self.assertEqual(port.host_frames[-1],
                             Frame(0x24, transfer, bytes.fromhex("0000030078563412")))
            with self.assertRaises(ConnectionAbortedError):
                bridge.check_receive_active(transfer)
            with self.assertRaises(ConnectionAbortedError):
                bridge.ack_receive(transfer, probe=False, status=0, files=3, crc=0x12345678)
