"""ESP32-C5 USB v3 wire format (docs/protocol.md)."""

import struct
import zlib
from dataclasses import dataclass
from enum import IntEnum

MAGIC = b"\x00AD\xff"
PROTOCOL_VERSION = 3
MAX_PAYLOAD = 4096
ARCHIVE_LIMIT = 1 << 30
_PREFIX = struct.Struct("<4sBBHI")
_CRC = struct.Struct("<I")
HEADER_SIZE = _PREFIX.size + _CRC.size


class ProtocolVersionError(ValueError):
    def __init__(self, version=None):
        actual = "" if version is None else f" {version}"
        super().__init__(f"unsupported protocol version{actual}, expected {PROTOCOL_VERSION}. "
                         "Update both the host application and the bridge firmware.")


class Type(IntEnum):
    READY = 0x01
    HELLO = 0x02
    HELLO_ACK = 0x03
    GOODBYE = 0x04
    PING = 0x05
    PONG = 0x06
    CMD_ACK = 0x07
    SET_LOG_LEVEL = 0x08
    LOG = 0x09
    GET_STATS = 0x0A
    STATS = 0x0B
    REFRESH_PEERS = 0x10
    PEER_LIST = 0x11
    RECV_BEGIN = 0x20
    RECV_DATA = 0x21
    RECV_END = 0x23
    RECV_ACK = 0x24
    RECV_ASK = 0x25
    RECV_ASK_REPLY = 0x26
    RECV_CREDIT = 0x27
    SEND_START = 0x30
    SEND_STATE = 0x31
    SEND_CREDIT = 0x32
    SEND_DATA = 0x33
    SEND_END = 0x34
    TRANSFER_ABORT = 0x40


class Status(IntEnum):
    OK = 0
    UNKNOWN_TYPE = 1
    UNSUPPORTED_VERSION = 2
    INVALID_ARG = 3
    NO_SESSION = 4
    BUSY = 5
    TIMEOUT = 6
    CRC_ERROR = 7
    STORAGE_ERROR = 9
    PEER_UNREACHABLE = 10
    PEER_REJECTED = 11
    ABORTED = 12
    INTERNAL = 13


class SendState(IntEnum):
    WAKING = 1
    CONNECTING = 2
    WAITING_ACCEPT = 3
    TRANSFERRING = 4
    DONE = 5
    FAILED = 6


@dataclass(frozen=True)
class SendStart:
    target_mac: bytes
    port: int
    file_size: int
    filename: str

    def encode(self) -> bytes:
        name = self.filename.encode("utf-8")
        if (not 1 <= len(name) <= 255 or self.filename in (".", "..")
                or any(c in self.filename for c in ("/", "\\", "\0"))):
            raise ValueError("invalid UTF-8 filename")
        if not 1 <= self.file_size <= 1 << 30:
            raise ValueError("file size must be between 1 byte and 1 GiB")
        if len(self.target_mac) != 6 or not 0 <= self.port <= 65535:
            raise ValueError("invalid target MAC or port")
        return struct.pack("<6sHQH", self.target_mac, self.port, self.file_size, len(name)) + name


class LogLevel(IntEnum):
    OFF = 0
    ERROR = 1
    WARN = 2
    INFO = 3
    DEBUG = 4


class LogModule(IntEnum):
    SYS = 0
    AWDL = 1
    MDNS = 2
    AIRDROP = 3
    BLE = 4
    USB = 5


@dataclass(frozen=True)
class Log:
    level: LogLevel
    module: LogModule
    uptime_ms: int
    text: str

    @classmethod
    def decode(cls, payload: bytes):
        if len(payload) < 8:
            raise ValueError("truncated LOG header")
        level, module, uptime, length = struct.unpack_from("<BBIH", payload)
        if level == LogLevel.OFF or length > 256 or len(payload) != 8 + length:
            raise ValueError("invalid LOG level or length")
        text = payload[8:].decode("utf-8")
        if "\x1b" in text or "\u009b" in text or text.endswith(("\r", "\n")):
            raise ValueError("LOG contains an escape sequence or trailing newline")
        return cls(LogLevel(level), LogModule(module), uptime, text)


@dataclass(frozen=True)
class Frame:
    type: int
    id: int
    payload: bytes = b""


def encode(frame: Frame) -> bytes:
    if len(frame.payload) > MAX_PAYLOAD:
        raise ValueError("payload exceeds 4096 bytes")
    prefix = _PREFIX.pack(MAGIC, frame.type, 0, len(frame.payload), frame.id)
    crc = zlib.crc32(frame.payload, zlib.crc32(prefix))
    return prefix + _CRC.pack(crc) + frame.payload


class FrameDecoder:
    def __init__(self):
        self.buffer = bytearray()
        self.crc_errors = 0

    def feed(self, data: bytes) -> list[Frame]:
        return [frame for frame in self.feed_events(data) if frame is not None]

    def feed_events(self, data: bytes) -> list[Frame | None]:
        """Return frames in wire order, with None at each bad length or CRC."""
        self.buffer.extend(data)
        frames = []
        cursor = 0
        while True:
            start = self.buffer.find(MAGIC, cursor)
            if start < 0:
                # Keep a possible partial magic across USB reads.
                cursor = max(cursor, len(self.buffer) - len(MAGIC) + 1)
                break
            cursor = start
            if len(self.buffer) - start < HEADER_SIZE:
                break
            _, kind, _, size, req_id = _PREFIX.unpack_from(self.buffer, start)
            if size > MAX_PAYLOAD:
                self.crc_errors += 1
                frames.append(None)
                cursor = start + 1
                continue
            end = start + HEADER_SIZE + size
            if end > len(self.buffer):
                break
            payload = bytes(self.buffer[start + HEADER_SIZE:end])
            crc, = _CRC.unpack_from(self.buffer, start + _PREFIX.size)
            prefix = self.buffer[start:start + _PREFIX.size]
            if zlib.crc32(payload, zlib.crc32(prefix)) != crc:
                self.crc_errors += 1
                frames.append(None)
                cursor = start + 1
                continue
            frames.append(Frame(kind, req_id, payload))
            cursor = end
        del self.buffer[:cursor]
        return frames


def _text(payload: bytes, offset: int, limit: int) -> tuple[str, int]:
    if offset >= len(payload):
        raise ValueError("missing UTF-8 length")
    length = payload[offset]
    end = offset + 1 + length
    if length > limit or end > len(payload):
        raise ValueError("invalid UTF-8 length")
    return payload[offset + 1:end].decode("utf-8"), end


@dataclass(frozen=True)
class ReceiveAsk:
    peer_mac: bytes
    expected_files: int
    expected_size: int
    sender_name: str
    primary_name: str

    @classmethod
    def decode(cls, payload: bytes):
        if len(payload) < 18:
            raise ValueError("truncated RECV_ASK")
        peer, files, size = struct.unpack_from("<6sHQ", payload)
        sender, offset = _text(payload, 16, 80)
        primary, end = _text(payload, offset, 255)
        if end != len(payload):
            raise ValueError("unexpected RECV_ASK trailing bytes")
        return cls(peer, files, size, sender, primary)


@dataclass(frozen=True)
class Capabilities:
    version: int
    active: bool
    max_payload: int
    max_file_size: int
    mac: bytes
    firmware: str
    name: str

    @classmethod
    def decode(cls, payload: bytes):
        if len(payload) < 20:
            raise ValueError("truncated HELLO_ACK")
        version, flags, max_payload, max_file, mac = struct.unpack_from("<BBHQ6s", payload)
        if version != PROTOCOL_VERSION:
            raise ProtocolVersionError(version)
        firmware, offset = _text(payload, 18, 32)
        name, end = _text(payload, offset, 64)
        if end != len(payload):
            raise ValueError("unexpected HELLO_ACK trailing bytes")
        return cls(version, bool(flags & 1), max_payload, max_file, mac, firmware, name)



def command_ack(payload: bytes) -> tuple[int, str]:
    if len(payload) < 2:
        raise ValueError("truncated CMD_ACK")
    detail, end = _text(payload, 1, 128)
    if end != len(payload):
        raise ValueError("unexpected CMD_ACK trailing bytes")
    return payload[0], detail


@dataclass(frozen=True)
class Stats:
    uptime_ms: int
    free_internal_heap: int
    min_internal_heap: int
    free_psram: int
    die_temp_c_x10: int
    awdl_channel: int
    awdl_synced: int
    peer_count: int
    active_transfer: int
    ucast_ok: int
    ucast_fail: int
    log_dropped: int
    usb_crc_errors: int

    @classmethod
    def decode(cls, payload: bytes):
        if len(payload) != 40:
            raise ValueError(f"expected 40 bytes of STATS, got {len(payload)}")
        if payload[22:24] != b"\0\0":
            raise ValueError("nonzero STATS reserved field")
        return cls(*struct.unpack("<IIIIhBBBB2xIIII", payload))

@dataclass(frozen=True)
class Peer:
    mac: bytes
    rssi: int
    flags: int
    name: str


def decode_peers(payload: bytes) -> tuple[Peer, ...]:
    if not payload or payload[0] > 16:
        raise ValueError("invalid PEER_LIST count")
    offset = 1
    peers = []
    for _ in range(payload[0]):
        if offset + 9 > len(payload):
            raise ValueError("truncated PEER_LIST entry")
        mac, rssi, flags = struct.unpack_from("<6sbB", payload, offset)
        name, offset = _text(payload, offset + 8, 80)
        peers.append(Peer(mac, rssi, flags, name))
    if offset != len(payload):
        raise ValueError("unexpected PEER_LIST trailing bytes")
    return tuple(peers)
