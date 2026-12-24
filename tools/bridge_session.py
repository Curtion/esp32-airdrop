"""USB v3 request routing and session lifecycle on an already opened serial port."""

import logging
import struct
import tempfile
import threading
import time
from collections import deque
from concurrent.futures import ThreadPoolExecutor, wait
from dataclasses import dataclass, field

import serial
from serial.tools import list_ports

from .bridge_protocol import (
    ARCHIVE_LIMIT, MAX_PAYLOAD, PROTOCOL_VERSION, Capabilities, Frame, FrameDecoder, LogLevel, ProtocolVersionError,
    SendState, Stats, Status, Type, command_ack, decode_peers, encode,
)


SILENCE_SECONDS = 15
RECEIVE_CREDIT_INTERVAL = 2  # Return credit halfway through the bridge's four-frame window.
RECEIVE_QUEUE_BYTES = 128 * 1024
DIRECT_RECEIVE_BYTES = RECEIVE_QUEUE_BYTES // 2
STORAGE_STALL_SECONDS = 15


@dataclass
class _SpilledData:
    """One run of receive frames in the event queue, ending at a frame number."""
    id: int
    end: int


@dataclass
class _ReceiveSpill:
    id: int
    pending: deque = field(default_factory=deque)
    submitted: int = 0
    delivered: int = 0
    read_requested: bool = False
    ready: bytes | None = None
    waiting_since: float | None = None

    def request_work(self):
        if self.waiting_since is None:
            self.waiting_since = time.monotonic()


class CommandError(RuntimeError):
    def __init__(self, status, detail):
        self.status = status
        self.detail = detail
        super().__init__(f"CMD_ACK status 0x{status:02x} {detail}".rstrip())


class BridgeConnection:
    """One reader routes replies by request ID and queues asynchronous events."""

    def __init__(self, port, *, heartbeat_interval=5.0):
        self._port = port
        self._write_lock = threading.Lock()
        self._changed = threading.Condition()
        self._pending = {}
        self._events = deque()
        self._receive_id = None
        self._receive_phase = None
        self._receive_frames = 0
        self._send_id = None
        self._send_aborting = False
        self._receive_bytes = 0
        self._receive_total = 0
        self._receive_spill = None
        self._disk_worker = None
        self._disk_write_bytes = 0
        self._opening_id = None
        self._peer_payload = bytes([0])
        self._next_id = 1
        self._error = None
        self._closed = False
        self._owns_session = False
        self._interval = heartbeat_interval
        self._heartbeat = None
        self._heartbeat_stop = threading.Event()
        self._last_received = time.monotonic()
        self.heartbeat_count = 0
        self._reader = threading.Thread(target=self._read_loop, name="bridge-rx", daemon=True)
        self._reader.start()

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.close()

    def _read_loop(self):
        decoder = FrameDecoder()
        try:
            while not self._closed:
                data = self._port.read(min(getattr(self._port, "in_waiting", 0) or 1, 32768))
                received = False
                for frame in decoder.feed_events(data):
                    if frame is None:
                        self._bad_frame()
                        continue
                    received = True
                    if frame.type == Type.RECV_DATA:
                        self._queue_receive_data(frame)
                        continue
                    with self._changed:
                        if frame.id == 0 and frame.type == Type.PEER_LIST:
                            self._peer_payload = frame.payload
                        elif frame.id == 0 and frame.type == Type.READY:
                            if len(frame.payload) != 2:
                                raise ValueError("invalid READY length")
                            if frame.payload[0] != PROTOCOL_VERSION:
                                raise ProtocolVersionError(frame.payload[0])
                            self._peer_payload = bytes([0])
                            if self._receive_id is not None:
                                self._discard_receive(self._receive_id)
                            self._owns_session = False
                            self._cancel_active_send(Status.ABORTED)
                        elif frame.type == Type.HELLO_ACK and frame.id == self._opening_id:
                            self._opening_id = None
                            self._cancel_active_send(Status.ABORTED)
                            self._cancel_active_receive(Status.ABORTED)
                            self._owns_session = Capabilities.decode(frame.payload).active
                        elif frame.type == Type.RECV_ASK:
                            if not self._owns_session or frame.id < 0x80000001 or self._receive_id == frame.id:
                                continue
                            self._cancel_active_receive(Status.ABORTED)
                            self._receive_id = frame.id
                            self._receive_phase = "waiting"
                        elif frame.type == Type.RECV_BEGIN:
                            if frame.id != self._receive_id or self._receive_phase != "approved":
                                continue
                            self._receive_phase = "streaming"
                        elif frame.type == Type.TRANSFER_ABORT and frame.id == self._receive_id:
                            self._cancel_receive(frame)
                            continue
                        elif frame.type == Type.RECV_END:
                            if frame.id != self._receive_id or self._receive_phase != "streaming":
                                continue
                            self._receive_phase = "ending"
                        if (0 < frame.id < 0x80000000 and frame.type in
                                (Type.SEND_STATE, Type.SEND_CREDIT, Type.TRANSFER_ABORT)):
                            terminal = (frame.type == Type.SEND_STATE and frame.payload
                                        and frame.payload[0] in (SendState.DONE, SendState.FAILED))
                            if frame.id == self._send_id and (terminal or frame.type == Type.TRANSFER_ABORT):
                                self._send_id = None
                            self._events.append(frame)
                        elif frame.id in self._pending:
                            if (self._pending[frame.id] == Type.SEND_START and frame.type == Type.CMD_ACK
                                    and frame.payload[:1] == b"\0"):
                                self._send_id = frame.id
                                self._send_aborting = False
                            self._pending[frame.id] = frame
                        elif frame.id == 0 or frame.id >= 0x80000001:
                            self._events.append(frame)
                        self._changed.notify_all()
                now = time.monotonic()
                with self._changed:
                    spill = self._receive_spill
                    stalled = (spill is not None and spill.waiting_since is not None and
                               now - spill.waiting_since >= STORAGE_STALL_SECONDS)
                    if stalled:
                        self._cancel_active_receive(Status.STORAGE_ERROR)
                if stalled:
                    self._write_transfer(Type.TRANSFER_ABORT, spill.id, bytes([Status.STORAGE_ERROR]))
                if received:
                    self._last_received = now
                elif (self._heartbeat is not None and not self._heartbeat_stop.is_set()
                      and now - self._last_received >= SILENCE_SECONDS):
                    raise ConnectionError(f"bridge has been silent for {SILENCE_SECONDS} seconds")
        except (OSError, ValueError) as exc:
            with self._changed:
                self._error = exc
                self._changed.notify_all()

    def _check_link(self):
        if isinstance(self._error, TimeoutError):
            # A failed OS operation is terminal, unlike an empty next_event() poll.
            raise ConnectionError(f"serial connection timed out: {self._error}") from self._error
        if self._error:
            raise self._error
        if self._closed:
            raise ConnectionError("serial connection closed")

    def _queue_receive_data(self, frame):
        with self._changed:
            if self._closed or self._receive_id != frame.id or self._receive_phase != "streaming":
                return
            size = len(frame.payload)
            self._receive_total += size
            reason = None
            if not size or self._receive_total > ARCHIVE_LIMIT:
                reason = Status.INVALID_ARG
            elif self._receive_bytes + self._disk_write_bytes + size > RECEIVE_QUEUE_BYTES - MAX_PAYLOAD:
                # Reserve one read result. Never stop draining CDC or queue more
                # payloads when a slow filesystem consumes the write headroom.
                reason = Status.STORAGE_ERROR
            if reason is not None:
                self._cancel_active_receive(reason)
                kind, payload = Type.TRANSFER_ABORT, bytes([reason])
            else:
                self._receive_bytes += size
                if self._receive_spill is None and self._receive_bytes <= DIRECT_RECEIVE_BYTES:
                    self._events.append(frame)
                else:
                    if self._receive_spill is None:
                        self._receive_spill = _ReceiveSpill(frame.id)
                    spill = self._receive_spill
                    spill.pending.append(frame.payload)
                    spill.submitted += 1
                    spill.request_work()
                    if self._events and isinstance(self._events[-1], _SpilledData):
                        self._events[-1].end = spill.submitted
                    else:
                        self._events.append(_SpilledData(frame.id, spill.submitted))
                    if self._disk_worker is None:
                        self._disk_worker = threading.Thread(target=self._spill_loop, name="bridge-spill", daemon=True)
                        self._disk_worker.start()
                self._changed.notify_all()
                self._receive_frames += 1
                if self._receive_frames % RECEIVE_CREDIT_INTERVAL:
                    return
                kind, payload = Type.RECV_CREDIT, struct.pack("<I", self._receive_frames)
        # Return credit on enqueue, without waiting for disk or holding the session lock during USB I/O.
        self._write_transfer(kind, frame.id, payload)

    def _spill_loop(self):
        # Exactly one file owner per connection. A stuck filesystem call never
        # holds the session lock or spawns a replacement thread on cancellation.
        while True:
            with self._changed:
                self._changed.wait_for(lambda: self._receive_spill is not None or self._closed)
                if self._closed:
                    return
                spill = self._receive_spill
            file = None
            try:
                file = tempfile.TemporaryFile(prefix="airdrop-queue-", buffering=0)
                self._service_spill(spill, file)
            except OSError:
                with self._changed:
                    if self._receive_spill is not spill or self._closed:
                        continue
                    self._cancel_active_receive(Status.STORAGE_ERROR)
                try:
                    self._write_transfer(Type.TRANSFER_ABORT, spill.id, bytes([Status.STORAGE_ERROR]))
                except OSError:
                    return  # The serial link already recorded the failure.
            finally:
                if file is not None:
                    try:
                        file.close()
                    except OSError as exc:
                        logging.getLogger(__name__).warning("Failed to close temporary receive queue: %s", exc)

    def _service_spill(self, spill, file):
        cursor = end = 0
        while True:
            with self._changed:
                self._changed.wait_for(lambda: self._receive_spill is not spill or self._closed or
                                       spill.pending or (spill.read_requested and cursor < end))
                if self._receive_spill is not spill or self._closed:
                    return
                reading = spill.read_requested and cursor < end
                if not reading:
                    payload = spill.pending.popleft()
                    self._disk_write_bytes = len(payload)
                    self._receive_bytes -= len(payload)
            if reading:
                file.seek(cursor)
                header = file.read(2)
                if len(header) != 2:
                    raise OSError("short receive queue header")
                size, = struct.unpack("<H", header)
                if not 0 < size <= MAX_PAYLOAD:
                    raise OSError("invalid receive queue header")
                payload = file.read(size)
                if len(payload) != size:
                    raise OSError("short receive queue read")
                cursor += 2 + size
            else:
                try:
                    file.seek(end)
                    size = len(payload)
                    if file.write(struct.pack("<H", size)) != 2 or file.write(payload) != size:
                        raise OSError("short receive queue write")
                    end += 2 + size
                finally:
                    del payload
                    with self._changed:
                        self._disk_write_bytes = 0
            with self._changed:
                if self._receive_spill is not spill:
                    return
                if reading:
                    spill.ready = payload
                    del payload
                    spill.read_requested = False
                spill.waiting_since = time.monotonic() if spill.pending or spill.read_requested else None
                self._changed.notify_all()

    def _discard_receive(self, transfer_id):
        """Called under the session condition to release all pending data for this transfer."""
        self._receive_id = None
        self._receive_phase = None
        self._events = deque(event for event in self._events if event.id != transfer_id)
        self._receive_bytes = self._receive_total = 0
        self._receive_frames = 0
        if self._receive_spill is not None:
            self._receive_spill.pending.clear()
            self._receive_spill.ready = None
            self._receive_spill = None
            self._changed.notify_all()

    def _cancel_receive(self, abort):
        self._discard_receive(abort.id)
        self._events.append(abort)
        self._changed.notify_all()

    def _cancel_active_receive(self, reason):
        if self._receive_id is not None:
            self._cancel_receive(Frame(Type.TRANSFER_ABORT, self._receive_id, bytes([reason])))

    def _cancel_active_send(self, reason):
        if self._send_id is not None:
            self._events.append(Frame(Type.TRANSFER_ABORT, self._send_id, bytes([reason])))
            self._send_id = None
            self._changed.notify_all()

    def _bad_frame(self):
        with self._changed:
            transfer_id = self._receive_id or self._send_id
            self._cancel_active_receive(Status.CRC_ERROR)
            self._cancel_active_send(Status.CRC_ERROR)
        logging.getLogger(__name__).warning("Discarding USB frame with invalid length or CRC")
        if transfer_id is not None:
            self._write_transfer(Type.TRANSFER_ABORT, transfer_id, bytes([Status.CRC_ERROR]))

    def _send(self, kind, payload, expect_reply):
        with self._write_lock:
            with self._changed:
                self._check_link()
                req_id = self._next_id
                self._next_id = req_id % 0x7fffffff + 1
                if expect_reply:
                    self._pending[req_id] = kind
                if kind == Type.HELLO and payload[1:2] == b"\x01":
                    self._opening_id = req_id
            try:
                raw = encode(Frame(kind, req_id, payload))
                if self._port.write(raw) != len(raw):
                    raise OSError("short serial write")
            except BaseException:
                with self._changed:
                    self._pending.pop(req_id, None)
                raise
        return req_id

    def request(self, kind, payload=b"", *, timeout=3.0) -> Frame:
        """Return the correlated response, including a raw CMD_ACK if present."""
        req_id = self._send(kind, payload, True)
        with self._changed:
            try:
                available = self._changed.wait_for(
                    lambda: isinstance(self._pending[req_id], Frame) or self._closed or self._error, timeout
                )
                self._check_link()
                if available:
                    return self._pending[req_id]
            finally:
                del self._pending[req_id]
        if kind == Type.SEND_START:
            # The bridge may already have accepted the request and entered /Ask.
            self.abort_transfer(req_id, Status.ABORTED)
        raise TimeoutError(f"no reply to type 0x{kind:02x}, id {req_id}")

    def next_event(self, timeout=3.0) -> Frame:
        def available():
            if self._error or self._closed:
                return True
            if not self._events:
                return False
            if not isinstance(self._events[0], _SpilledData) or self._receive_spill.ready is not None:
                return True
            spill = self._receive_spill
            if not spill.read_requested:
                spill.read_requested = True
                spill.request_work()
                self._changed.notify_all()
            return False

        with self._changed:
            present = self._changed.wait_for(available, timeout)
            self._check_link()
            if not present:
                raise TimeoutError("no USB event")
            event = self._events[0]
            if not isinstance(event, _SpilledData):
                self._events.popleft()
                if event.type == Type.RECV_DATA:
                    self._receive_bytes -= len(event.payload)
                return event
            spill = self._receive_spill
            payload, spill.ready = spill.ready, None
            spill.delivered += 1
            if spill.delivered == event.end:
                self._events.popleft()
            if spill.delivered == spill.submitted:
                self._receive_spill = None
                self._changed.notify_all()
            return Frame(Type.RECV_DATA, event.id, payload)

    def check_receive_active(self, transfer_id):
        with self._changed:
            self._check_link()
            if (not self._owns_session or self._receive_id != transfer_id
                    or self._receive_phase not in ("streaming", "ending")):
                raise ConnectionAbortedError("receive transfer is no longer active")

    def _expect(self, kind, payload, expected, timeout):
        reply = self.request(kind, payload, timeout=timeout)
        if reply.type == Type.CMD_ACK:
            status, detail = command_ack(reply.payload)
            if status == Status.UNSUPPORTED_VERSION:
                raise ProtocolVersionError()
            if status:
                raise CommandError(status, detail)
        if reply.type != expected:
            raise ValueError(f"unexpected response type 0x{reply.type:02x}")
        return reply.payload

    def probe(self, *, timeout=.8) -> Capabilities:
        payload = self._expect(Type.HELLO, bytes([PROTOCOL_VERSION, 0, 0, 0]), Type.HELLO_ACK, timeout)
        return Capabilities.decode(payload)

    def open_session(self, log_level=LogLevel.WARN, *, keepalive=True) -> Capabilities:
        self.stop_keepalive()
        payload = self._expect(Type.HELLO, bytes([PROTOCOL_VERSION, 1, log_level, 0]), Type.HELLO_ACK, 3)
        caps = Capabilities.decode(payload)
        if not caps.active:
            raise ValueError("HELLO(OPEN) returned an inactive session")
        if keepalive:
            self._heartbeat_stop.clear()
            self._heartbeat = threading.Thread(
                target=self._keepalive, name="bridge-heartbeat", daemon=True
            )
            self._heartbeat.start()
        return caps

    def _keepalive(self):
        deadline = time.monotonic() + self._interval
        while not self._heartbeat_stop.wait(max(0, deadline - time.monotonic())):
            try:
                self.ping(timeout=min(3.0, self._interval))
                self.heartbeat_count += 1
            except TimeoutError:
                # The RX loop checks for 15 s of silence even with multiple lost PONGs.
                pass
            except (CommandError, OSError, ValueError) as exc:
                with self._changed:
                    self._error = exc
                    self._changed.notify_all()
                break
            deadline += self._interval

    def stop_keepalive(self):
        if self._heartbeat is not None:
            self._heartbeat_stop.set()
            self._heartbeat.join()
            self._heartbeat = None

    def ping(self, token=None, *, timeout=3.0) -> int:
        if token is None:
            token = (time.monotonic_ns() // 1_000_000) & 0xffffffff
        payload = struct.pack("<I", token)
        if self._expect(Type.PING, payload, Type.PONG, timeout) != payload:
            raise ValueError("PONG timestamp mismatch")
        return token

    def set_log_level(self, level: LogLevel):
        self._expect(Type.SET_LOG_LEVEL, bytes([level]), Type.CMD_ACK, 3)

    @property
    def peers(self):
        with self._changed:
            snapshot = self._peer_payload
        return decode_peers(snapshot)

    def refresh_peers(self, *, force_names=False):
        self._expect(Type.REFRESH_PEERS, bytes([int(force_names)]), Type.CMD_ACK, 3)

    def get_stats(self) -> Stats:
        return Stats.decode(self._expect(Type.GET_STATS, b"", Type.STATS, 3))

    def _write_transfer(self, kind, transfer_id, payload, *, complete_receive=False):
        if not 0 < transfer_id <= 0xffffffff:
            raise ValueError("invalid transfer ID")
        data = encode(Frame(kind, transfer_id, payload))
        with self._write_lock:
            with self._changed:
                self._check_link()
                if kind == Type.RECV_CREDIT and (self._receive_id != transfer_id or self._receive_phase != "streaming"):
                    return  # Cancelled or acknowledged while waiting for the write lock.
                if kind == Type.RECV_ACK:
                    self.check_receive_active(transfer_id)
                if kind == Type.RECV_ASK_REPLY:
                    if self._receive_id != transfer_id or self._receive_phase != "waiting":
                        raise ConnectionAbortedError("receive authorization is no longer pending")
                    if payload == b"\x01":
                        self._receive_phase = "approved"
                    else:
                        self._discard_receive(transfer_id)
                if kind in (Type.SEND_DATA, Type.SEND_END) and (transfer_id != self._send_id or self._send_aborting):
                    raise ConnectionAbortedError("send transfer is no longer active")
                if kind == Type.TRANSFER_ABORT and transfer_id == self._send_id:
                    self._send_aborting = True
            try:
                if self._port.write(data) != len(data):
                    raise OSError("short transfer frame write")
            except OSError as exc:
                with self._changed:
                    self._error = exc
                    self._changed.notify_all()
                raise
            if complete_receive:
                with self._changed:
                    if self._receive_id == transfer_id:
                        self._discard_receive(transfer_id)
                    self._changed.notify_all()

    def reply_receive_ask(self, transfer_id, *, accept: bool):
        if not 0x80000001 <= transfer_id <= 0xffffffff:
            raise ValueError("invalid receive transfer ID")
        if not isinstance(accept, bool):
            raise ValueError("receive decision must be a boolean")
        self._write_transfer(Type.RECV_ASK_REPLY, transfer_id, bytes([accept]))

    def ack_receive(self, transfer_id, *, status, files, crc):
        if transfer_id < 0x80000001:
            raise ValueError("invalid receive transfer ID")
        self._write_transfer(Type.RECV_ACK, transfer_id, struct.pack("<BBHI", 0, status, files, crc),
                             complete_receive=True)

    @property
    def batches_send_data(self):
        return isinstance(self._port, serial.Serial)

    def send_data(self, transfer_id, data):
        if not 0 < transfer_id < 0x80000000 or not data:
            raise ValueError("invalid SEND_DATA transfer ID or empty data")
        self._write_transfer(Type.SEND_DATA, transfer_id, data)

    def send_data_batch(self, transfer_id, chunks):
        if not 0 < transfer_id < 0x80000000 or not chunks:
            raise ValueError("invalid SEND_DATA transfer ID or empty batch")
        if len(chunks) == 1 or not isinstance(self._port, serial.Serial):
            for chunk in chunks:
                self.send_data(transfer_id, chunk)
            return
        data = b"".join(encode(Frame(Type.SEND_DATA, transfer_id, chunk)) for chunk in chunks)
        with self._write_lock:
            with self._changed:
                self._check_link()
                if transfer_id != self._send_id or self._send_aborting:
                    raise ConnectionAbortedError("send transfer is no longer active")
            try:
                if self._port.write(data) != len(data):
                    raise OSError("short transfer frame write")
            except OSError as exc:
                with self._changed:
                    self._error = exc
                    self._changed.notify_all()
                raise

    def send_end(self, transfer_id, total, crc):
        if not 0 < transfer_id < 0x80000000:
            raise ValueError("invalid SEND_END transfer ID")
        self._write_transfer(Type.SEND_END, transfer_id, struct.pack("<QI", total, crc))

    def abort_transfer(self, transfer_id, reason):
        with self._changed:
            if self._receive_id == transfer_id:
                self._cancel_receive(Frame(Type.TRANSFER_ABORT, transfer_id, bytes([reason])))
        self._write_transfer(Type.TRANSFER_ABORT, transfer_id, bytes([reason]))

    def goodbye(self):
        with self._changed:
            pending = self._receive_id if self._receive_phase == "waiting" else None
        if pending is not None:
            try:
                self.reply_receive_ask(pending, accept=False)
            except ConnectionAbortedError:
                pass  # The bridge withdrew the request before the decision.
        with self._changed:
            self._owns_session = False
            self._cancel_active_receive(Status.ABORTED)
            self._cancel_active_send(Status.ABORTED)
        self.stop_keepalive()
        self._send(Type.GOODBYE, b"", False)

    def close(self):
        if self._closed:
            return
        try:
            self.stop_keepalive()
            if self._owns_session and not self._error:
                self.goodbye()
        finally:
            with self._changed:
                self._closed = True
                self._changed.notify_all()
            self._reader.join()
            with self._changed:
                if self._receive_id is not None:
                    self._discard_receive(self._receive_id)
            self._port.close()


TRUSTED_SERIAL = "10:BD:A3:DC:62:FC"


def trusted_ports(serial_numbers=(TRUSTED_SERIAL,)):
    """Enumerate USB descriptors. Only allow explicitly trusted ESP serial numbers."""
    allowed = {value.casefold() for value in serial_numbers}
    return [info.device for info in list_ports.comports()
            if info.device.split("\\")[-1].casefold() != "com3"
            and (info.vid, info.pid) == (0x303a, 0x1001)
            and info.serial_number and info.serial_number.casefold() in allowed]


def open_port(port=None, *, serial_numbers=(TRUSTED_SERIAL,)):
    candidates = trusted_ports(serial_numbers)
    if port is not None:
        candidates = [name for name in candidates if name.casefold() == port.casefold()]
    if len(candidates) != 1:
        raise ValueError(f"expected one trusted bridge, found {candidates}")
    device = serial.Serial()
    try:
        device.dtr = False
        device.rts = False
        device.timeout = .05
        device.write_timeout = .8
        device.port = candidates[0]
        device.open()
        if hasattr(device, "set_buffer_size"):
            device.set_buffer_size(rx_size=65536, tx_size=65536)
        return device
    except BaseException:
        device.close()
        raise


def connect(port=None, *, serial_numbers=(TRUSTED_SERIAL,)) -> BridgeConnection:
    return BridgeConnection(open_port(port, serial_numbers=serial_numbers))


def probe_bridges(*, serial_numbers=(TRUSTED_SERIAL,)) -> dict[str, Capabilities]:
    """Probe all allowed ports concurrently without taking over a session."""
    ports = trusted_ports(serial_numbers)
    if not ports:
        return {}

    def probe_one(port):
        with connect(port, serial_numbers=serial_numbers) as bridge:
            return bridge.probe()

    executor = ThreadPoolExecutor(max_workers=len(ports))
    pending = {executor.submit(probe_one, port): port for port in ports}
    try:
        completed, _ = wait(pending, timeout=3.0)
        results = {}
        incompatible = None
        for future in completed:
            try:
                results[pending[future]] = future.result()
            except ProtocolVersionError as exc:
                incompatible = exc
            except (OSError, ValueError, CommandError):
                continue
        if not results and incompatible is not None:
            raise incompatible
        return results
    finally:
        executor.shutdown(wait=False, cancel_futures=True)
