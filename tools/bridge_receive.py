"""Receive a v1 archive into a temporary file until the bridge requests publication."""

import struct
import tempfile
import time
import zlib
from pathlib import Path

from .bridge_protocol import ARCHIVE_LIMIT, Status, Type
from .receive_archive import ArchiveIntegrityError, IncompleteArchive, publish_archive, validate_archive


class Receiver:
    def __init__(self, bridge, output, report=print):
        self.bridge = bridge
        self.output = Path(output)
        self.report = report
        self.transfer_id = None
        self._file = None
        self.published = ()

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()

    def close(self):
        self.transfer_id = None
        if self._file is not None:
            path = Path(self._file.name)
            try:
                self._file.close()
            except OSError as exc:
                self.report(f"Discarding temporary archive after close failed: {exc}")
            finally:
                self._file = None
                path.unlink(missing_ok=True)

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
        try:
            self._file = tempfile.NamedTemporaryFile(prefix="airdrop-recv-", buffering=65536, delete=False)
        except OSError:
            self._abort(Status.STORAGE_ERROR)
            return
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

    def _data(self, payload):
        if not payload or self.total + len(payload) > (self.content_length or ARCHIVE_LIMIT):
            self._abort(Status.INVALID_ARG)
            return
        try:
            if self._file.write(payload) != len(payload):
                raise OSError("short archive write")
        except OSError:
            self._abort(Status.STORAGE_ERROR)
            return
        self.total += len(payload)
        self.crc = zlib.crc32(payload, self.crc)
        self._progress()

    def _check_active(self):
        self.bridge.check_receive_active(self.transfer_id)

    def _ack(self, probe, status, count=0):
        self.bridge.ack_receive(self.transfer_id, probe=probe, status=status, files=count, crc=self.crc)

    def _verify(self, probe):
        path = Path(self._file.name)
        try:
            if probe:
                self._file.flush()
                count = validate_archive(path, check_active=self._check_active)
                self._ack(True, Status.OK, count)
                return True

            self._file.close()
            files = publish_archive(path, self.output, check_active=self._check_active,
                                    confirm=lambda count: self._ack(False, Status.OK, count))
        except (ValueError, OSError) as exc:
            # Link failures and cancellations invalidate the transfer before another ACK.
            self._check_active()
            if probe and isinstance(exc, IncompleteArchive):
                self._ack(True, Status.INCOMPLETE)
                return True
            self.report(f"Receive failed: {exc}")
            status = Status.CRC_ERROR if isinstance(exc, ArchiveIntegrityError) else Status.STORAGE_ERROR
            self._ack(probe, status)
            return False

        self.published = tuple(files)
        self.report(f"Received {self.total} archive bytes, CRC-32 {self.crc:08x}")
        for path in files:
            self.report(f"Saved {path}")
        return False

    def _finish(self, frame):
        probe = frame.type == Type.RECV_PROBE
        keep_receiving = False
        try:
            if (frame.payload != struct.pack("<QI", self.total, self.crc)
                    or (not probe and self.content_length and self.total != self.content_length)):
                self._ack(probe, Status.CRC_ERROR)
                return
            keep_receiving = self._verify(probe)
        except ConnectionAbortedError:
            self.report("Receive cancelled during validation")
        finally:
            if not keep_receiving:
                self.close()

    def handle(self, frame):
        if frame.type == Type.READY:
            self.close()
        if frame.type == Type.RECV_BEGIN:
            self._begin(frame)
        elif frame.id == self.transfer_id:
            if frame.type == Type.RECV_DATA:
                self._data(frame.payload)
            elif frame.type in (Type.RECV_PROBE, Type.RECV_END):
                self._finish(frame)
            elif frame.type == Type.TRANSFER_ABORT:
                self.close()
                self.report(f"Receive aborted (reason {frame.payload.hex()})")
