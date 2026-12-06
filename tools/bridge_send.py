"""Stream one regular file within the bridge's USB credit window."""

import os
import stat
import struct
import threading
import time
import zlib
from pathlib import Path

from .bridge_protocol import MAX_PAYLOAD, SendStart, SendState, Status, Type, command_ack
from .bridge_session import CommandError


class Sender:
    def __init__(self, bridge, report=print):
        self.bridge = bridge
        self.report = report
        self.transfer_id = self.state = None
        self.reason = Status.OK
        self.sent = self.consumed = self.size = 0
        self._file = None
        self._lock = threading.RLock()

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()

    def _release_file(self):
        if self._file is not None:
            self._file.close()
            self._file = None

    def start(self, path, target_mac, port=0):
        """Return the bridge-acknowledged transfer ID. Feed next_event() frames to handle()."""
        path = Path(path)
        with self._lock:
            if self.transfer_id is not None:
                raise CommandError(Status.BUSY, "send already in progress")
            if not path.is_file():
                raise ValueError(f"not a regular file: {path}")
            source = path.open("rb")
            try:
                info = os.fstat(source.fileno())
                if not stat.S_ISREG(info.st_mode):
                    raise ValueError(f"not a regular file: {path}")
                payload = SendStart(target_mac, port, info.st_size, path.name).encode()
                reply = self.bridge.request(Type.SEND_START, payload)
                if reply.type != Type.CMD_ACK:
                    raise ValueError("expected SEND_START acknowledgement")
                status, detail = command_ack(reply.payload)
                if status:
                    raise CommandError(status, detail)
            except BaseException:
                source.close()
                raise
            self.transfer_id = reply.id
            self.size = info.st_size
            self.sent = self.consumed = self._allow = self._crc = 0
            self.state = None
            self.reason = Status.OK
            self._file = source
            self._cancel_id = None
            self._abort_sent = False
            return reply.id

    def _finish(self, state, reason):
        self._release_file()
        self.transfer_id = None
        self.state, self.reason = state, reason
        self.report(f"Send {state.name} ({reason.name})")

    def cancel(self):
        transfer_id = self.transfer_id
        if transfer_id is None:
            return
        # Signal before waiting on a USB write so the data pump yields after that frame.
        self._cancel_id = transfer_id
        with self._lock:
            if self.transfer_id == transfer_id and not self._abort_sent:
                self._abort_sent = True
                self._release_file()
                self.bridge.abort_transfer(transfer_id, Status.ABORTED)

    def close(self):
        with self._lock:
            if self.transfer_id is None:
                return
            try:
                self.cancel()
            except (OSError, CommandError) as exc:
                self.report(f"Send cancellation could not reach the bridge: {exc}")
            finally:
                self._finish(SendState.FAILED, Status.ABORTED)

    def _credit(self, payload):
        if self.state != SendState.TRANSFERRING or len(payload) != 16:
            raise ValueError("unexpected SEND_CREDIT")
        allow, consumed = struct.unpack("<QQ", payload)
        if not (self._allow <= allow <= self.size and self.consumed <= consumed <= self.sent
                and consumed <= allow <= consumed + 65536):
            raise ValueError("invalid SEND_CREDIT window")
        self._allow = allow
        if consumed != self.consumed:
            self.consumed = consumed
            percent = (1000 * consumed // self.size) / 10
            elapsed = time.monotonic() - self._transfer_started
            speed = f"  {consumed / (1024 * elapsed):.1f} KiB/s avg" if elapsed > 0 else ""
            self.report(f"Sending {consumed}/{self.size} bytes  {percent:.1f}%{speed}")

    def _pump(self, transfer_id):
        while True:
            with self._lock:
                if self.transfer_id != transfer_id or self._cancel_id == transfer_id or self.sent >= self._allow:
                    return
                batch_limit = 4 * MAX_PAYLOAD if getattr(self.bridge, "batches_send_data", False) else MAX_PAYLOAD
                budget = min(batch_limit, self._allow - self.sent)
                chunks = []
                while budget > 0:
                    length = min(MAX_PAYLOAD, budget)
                    data = self._file.read(length)
                    if len(data) != length:
                        raise OSError("source file shortened during send")
                    chunks.append(data)
                    budget -= length
                if len(chunks) == 1 or not hasattr(self.bridge, "send_data_batch"):
                    for data in chunks:
                        self.bridge.send_data(transfer_id, data)
                else:
                    self.bridge.send_data_batch(transfer_id, chunks)
                for data in chunks:
                    self.sent += len(data)
                    self._crc = zlib.crc32(data, self._crc)
                if self.sent == self.size and self._cancel_id != transfer_id:
                    self.bridge.send_end(transfer_id, self.sent, self._crc)
                    self._release_file()

    def _handle(self, frame):
        with self._lock:
            if frame.id != self.transfer_id:
                return
            if frame.type == Type.TRANSFER_ABORT:
                reason, = frame.payload
                self._finish(SendState.FAILED, Status(reason))
                return
            if frame.type == Type.SEND_STATE:
                state, reason = frame.payload
                state, reason = SendState(state), Status(reason)
                if (state == SendState.FAILED) != (reason != Status.OK):
                    raise ValueError("invalid SEND_STATE reason")
                if state == SendState.DONE and self.sent != self.size:
                    raise ValueError("SEND_STATE(DONE) before end of file")
                if state in (SendState.FAILED, SendState.DONE):
                    self._finish(state, reason)
                else:
                    if state == SendState.TRANSFERRING and self.state != state:
                        self._transfer_started = time.monotonic()
                    self.state = state
                    self.report(f"Send {state.name}")
                return
            if frame.type != Type.SEND_CREDIT or self._cancel_id == frame.id:
                return
            self._credit(frame.payload)
        self._pump(frame.id)

    def handle(self, frame):
        try:
            self._handle(frame)
        except ConnectionAbortedError:
            # The reader already queued the terminal event or session reset.
            return
        except (OSError, ValueError) as exc:
            reason = Status.STORAGE_ERROR if isinstance(exc, OSError) else Status.INVALID_ARG
            with self._lock:
                if frame.id == self.transfer_id:
                    try:
                        self.bridge.abort_transfer(frame.id, reason)
                    finally:
                        self._finish(SendState.FAILED, reason)
                    self.report(str(exc))
