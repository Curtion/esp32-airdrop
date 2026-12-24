import struct
import tempfile
import threading
import time
import unittest
import zlib
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest.mock import patch

from test_receive_session import ObservedFile, ReceivePort, sample_archive
from tools.bridge_protocol import Frame, Status, Type, encode
from tools.bridge_receive import Receiver
from tools.bridge_session import BridgeConnection


class StalledFile(ObservedFile):
    def __init__(self, operation):
        super().__init__()
        self.operation = operation
        self.entered = threading.Event()
        self.release = threading.Event()

    def stall(self):
        self.entered.set()
        self.release.wait(5)
        raise OSError("late I/O error from the cancelled archive")

    def write(self, data):
        if self.operation == "write":
            self.stall()
        return super().write(data)

    def read(self, size):
        if self.operation == "read":
            self.stall()
        return super().read(size)


class ReceiveStallTests(unittest.TestCase):
    def test_blocked_queue_write_allows_local_cancel_and_another_receive(self):
        self.check_stall("write")

    def test_blocked_queue_read_allows_remote_cancel_and_another_receive(self):
        self.check_stall("read")

    def test_exhausted_budget_or_stalled_write_reports_storage_error(self):
        transfer = 0x80000001
        expected = Frame(Type.TRANSFER_ABORT, transfer, bytes([Status.STORAGE_ERROR]))
        for exhaust_budget in (True, False):
            with self.subTest(exhaust_budget=exhaust_budget):
                aborted = threading.Event()

                class AbortPort(ReceivePort):
                    def write(self, data):
                        size = super().write(data)
                        if data[4] == Type.TRANSFER_ABORT:
                            aborted.set()
                        return size

                disk = StalledFile("write")
                port = AbortPort()
                with patch("tools.bridge_session.RECEIVE_QUEUE_BYTES", 32768), \
                     patch("tools.bridge_session.DIRECT_RECEIVE_BYTES", 16384), \
                     patch("tools.bridge_session.STORAGE_STALL_SECONDS", 60 if exhaust_budget else .15), \
                     patch("tempfile.TemporaryFile", return_value=disk), BridgeConnection(port) as bridge:
                    bridge.open_session(keepalive=False)
                    bridge.next_event()
                    port.approve(bridge, transfer)
                    port.responses.put(encode(Frame(Type.RECV_BEGIN, transfer, bytes(24))))
                    self.assertEqual(bridge.next_event().type, Type.RECV_BEGIN)
                    block = encode(Frame(Type.RECV_DATA, transfer, bytes(4096)))
                    try:
                        for _ in range(5):
                            port.responses.put(block)
                        self.assertTrue(disk.entered.wait(1))
                        if exhaust_budget:
                            for _ in range(4):
                                port.responses.put(block)
                        # The deadline case receives no more data or heartbeat replies.
                        self.assertTrue(aborted.wait(1))
                        self.assertEqual(bridge.next_event(), expected)
                        self.assertIn(expected, port.host_frames)
                        # The blocked fifth frame and any further queued frames count,
                        # but the eighth frame exceeds the queue budget.
                        counts = (2, 4, 6) if exhaust_budget else (2, 4)
                        self.assertEqual([f for f in port.host_frames if f.type == Type.RECV_CREDIT],
                                         [Frame(0x27, transfer, struct.pack("<I", n)) for n in counts])
                        self.assertEqual(bridge.ping(42), 42)
                    finally:
                        disk.release.set()

    def check_stall(self, operation):
        port = ReceivePort()
        disk = StalledFile(operation)
        old, new = 0x80000001, 0x80000002
        abort = Frame(Type.TRANSFER_ABORT, old, bytes([Status.ABORTED]))
        with patch("tools.bridge_session.RECEIVE_QUEUE_BYTES", 32768), \
             patch("tools.bridge_session.DIRECT_RECEIVE_BYTES", 16384), \
             patch("tempfile.TemporaryFile", return_value=disk), \
             BridgeConnection(port, heartbeat_interval=.04) as bridge, ThreadPoolExecutor(1) as executor:
            bridge.open_session()
            bridge.next_event()
            port.approve(bridge, old)
            port.responses.put(encode(Frame(Type.RECV_BEGIN, old, bytes(24))))
            self.assertEqual(bridge.next_event().type, Type.RECV_BEGIN)
            block = encode(Frame(Type.RECV_DATA, old, bytes(4096)))
            for _ in range(5):
                port.responses.put(block)

            def consume_until_terminal():
                while True:
                    event = bridge.next_event(timeout=1)
                    if event.type != Type.RECV_DATA:
                        return event

            try:
                if operation == "read":
                    self.assertTrue(disk.written.wait(1), "no archive data reached the spill file")
                    next_terminal = executor.submit(consume_until_terminal)
                self.assertTrue(disk.entered.wait(1), f"spill {operation} never started")
                initial = bridge.heartbeat_count
                deadline = time.monotonic() + 1
                while bridge.heartbeat_count < initial + 2 and time.monotonic() < deadline:
                    time.sleep(.01)
                self.assertGreaterEqual(bridge.heartbeat_count - initial, 2)
                self.assertEqual(bridge.get_stats().uptime_ms, 0x12345678)
                if operation == "read":
                    port.responses.put(encode(abort))
                    self.assertEqual(next_terminal.result(1), abort)
                else:
                    bridge.abort_transfer(old, Status.ABORTED)
                    self.assertEqual(bridge.next_event(), abort)

                # A small new archive must progress while the old disk call is still blocked.
                archive = sample_archive()
                with tempfile.TemporaryDirectory() as output, Receiver(bridge, output, report=lambda _: None) as receiver:
                    port.approve(bridge, new)
                    for frame in (Frame(Type.RECV_BEGIN, new, bytes(24)), Frame(Type.RECV_DATA, new, archive)):
                        port.responses.put(encode(frame))
                        actual = bridge.next_event()
                        self.assertEqual(actual, frame)
                        receiver.handle(actual)
                    self.assertEqual((Path(output) / "hello.txt").read_bytes(), b"bridge")
                disk.release.set()
                self.assertTrue(disk.cleaned.wait(1), "cancelled spill file stayed open")
                self.assertEqual(bridge.ping(42), 42)
                with self.assertRaises(TimeoutError):
                    bridge.next_event(timeout=.05)
                aborts = [frame for frame in port.host_frames if frame.type == Type.TRANSFER_ABORT]
                self.assertEqual(aborts, [abort] if operation == "write" else [])
            finally:
                disk.release.set()
