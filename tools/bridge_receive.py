"""Authorize incoming transfers and stream their archives into staged files."""

import struct
import time
import zlib
from pathlib import Path

from .bridge_protocol import ARCHIVE_LIMIT, ReceiveAsk, Status, Type
from .receive_archive import ArchiveIntegrityError, ArchiveStream


class Receiver:
    def __init__(self, bridge, output, report=print, *, auto_accept=False):
        self.bridge = bridge
        self.output = Path(output)
        self.report = report
        self.auto_accept = auto_accept
        self.transfer_id = None
        self._stream = None
        self.published = ()

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()

    def close(self):
        self.transfer_id = None
        if self._stream is not None:
            try:
                self._stream.close()
            finally:
                self._stream = None

    def _begin(self, frame):
        self.close()
        self.published = ()
        if not 0x80000001 <= frame.id <= 0xffffffff:
            return
        self.transfer_id = frame.id
        if len(frame.payload) != 24:
            self._abort(Status.INVALID_ARG)
            return
        peer, files, content_length, expected_size = struct.unpack("<6sHQQ", frame.payload)
        self.total = self.crc = 0
        self.estimate = content_length or expected_size
        self.content_length = content_length
        if content_length > ARCHIVE_LIMIT:
            self._abort(Status.INVALID_ARG)
            return
        self._stream = ArchiveStream(self.output, exact=bool(content_length), check_active=self._check_active)
        self._last_time = time.monotonic()
        self._last_total = 0
        self.report(f"RECV_BEGIN {frame.id:#x}  peer={peer.hex(':')}  expected_files={files}  "
                    f"content_length={content_length}  expected_size={expected_size}")

    def _abort(self, reason):
        try:
            self.bridge.abort_transfer(self.transfer_id, reason)
            self.report(f"Receive aborted ({reason.name})")
        finally:
            self.close()

    def _progress(self):
        now = time.monotonic()
        elapsed = now - self._last_time
        if elapsed < .5:
            return
        rate = (self.total - self._last_total) / (1024 * elapsed)
        percent = f"{min(99, 100 * self.total // self.estimate)}%" if self.estimate else "size unknown"
        self.report(f"Receiving {self.total} bytes  {rate:.1f} KiB/s  {percent}")
        self._last_time, self._last_total = now, self.total

    def _check_active(self):
        self.bridge.check_receive_active(self.transfer_id)

    def _ack(self, status, count=0):
        self.bridge.ack_receive(self.transfer_id, status=status, files=count, crc=self.crc)

    def _publish(self):
        try:
            files = self._stream.publish(confirm=lambda count: self._ack(Status.OK, count))
        except ConnectionAbortedError:
            self.report("Receive cancelled during publication")
            return
        except (ValueError, OSError) as exc:
            self._fail(exc)
            return
        finally:
            self.close()
        self.published = tuple(files)
        self.report(f"Received {self.total} archive bytes, CRC-32 {self.crc:08x}")
        for path in files:
            self.report(f"Saved {path}")

    def _fail(self, exc):
        try:
            self._check_active()
            self.report(f"Receive failed: {exc}")
            status = Status.CRC_ERROR if isinstance(exc, ArchiveIntegrityError) else Status.STORAGE_ERROR
            self._ack(status)
        except ConnectionAbortedError:
            self.report("Receive cancelled during validation")
        finally:
            self.close()

    def _data(self, payload):
        if not payload or self.total + len(payload) > (self.content_length or ARCHIVE_LIMIT):
            self._abort(Status.INVALID_ARG)
            return
        self.total += len(payload)
        self.crc = zlib.crc32(payload, self.crc)
        self._progress()
        try:
            self._stream.feed(payload)
        except ConnectionAbortedError:
            self.report("Receive cancelled during streaming decode")
            self.close()
            return
        except (ValueError, OSError) as exc:
            self._fail(exc)
            return
        if self._stream.complete:
            self._publish()

    def _end(self, frame):
        try:
            if (frame.payload != struct.pack("<QI", self.total, self.crc)
                    or (self.content_length and self.total != self.content_length)):
                self._ack(Status.CRC_ERROR)
                self.close()
                return
            self._stream.finish_input()
        except ConnectionAbortedError:
            self.report("Receive cancelled during validation")
            self.close()
            return
        except (ValueError, OSError) as exc:
            self._fail(exc)
            return
        self._publish()

    def _ask(self, frame):
        try:
            ask = ReceiveAsk.decode(frame.payload)
        except ValueError as exc:
            self.report(f"Rejecting invalid RECV_ASK {frame.id:#x}: {exc}")
            accept = False
        else:
            sender = ask.sender_name or ask.peer_mac.hex(":")
            self.report(f"RECV_ASK {frame.id:#x}  sender={sender!r}  file={ask.primary_name!r}  "
                        f"expected_files={ask.expected_files}  expected_size={ask.expected_size}")
            if not self.auto_accept:
                self.report(f"Enter 'accept {frame.id:#x}' or 'reject {frame.id:#x}' within 60 seconds")
                return
            accept = True
        try:
            self.bridge.reply_receive_ask(frame.id, accept=accept)
        except ConnectionAbortedError:
            self.report(f"Receive authorization {frame.id:#x} expired")

    def handle(self, frame):
        if frame.type == Type.READY:
            self.close()
        elif frame.type == Type.RECV_ASK:
            self._ask(frame)
        elif frame.type == Type.RECV_BEGIN:
            self._begin(frame)
        elif frame.type == Type.TRANSFER_ABORT and frame.id >= 0x80000001:
            if self.transfer_id == frame.id:
                self.close()
            self.report(f"Receive {frame.id:#x} aborted (reason {frame.payload.hex()})")
        elif frame.id == self.transfer_id:
            if frame.type == Type.RECV_DATA:
                self._data(frame.payload)
            elif frame.type == Type.RECV_END:
                self._end(frame)
