"""Stream-decode an AirDrop gzip/DVZip + portable ASCII (odc) CPIO archive."""

import ntpath
import os
import re
import shutil
import stat
import tempfile
import zlib
from contextlib import ExitStack, suppress
from pathlib import Path, PureWindowsPath


_CHUNK = 64 * 1024
_LIMIT = 1 << 30
_HEADER_RE = re.compile(rb"070707[0-7]{70}")


class ArchiveIntegrityError(ValueError):
    """The compressed stream failed its integrity check."""


def _always_active():
    pass


def _basename(name, is_directory):
    if is_directory and name in (".", "./"):
        return ""
    if is_directory:
        name = name.removesuffix("/")
    parts = name.removeprefix("./").split("/")
    for part in parts:
        if (not part or part.endswith((".", " ")) or len(part.encode("utf-8")) > 255
                or re.search(r'[\x00-\x1f\x7f\\:*?"<>|]', part)):
            raise ValueError("unsafe CPIO path component")
        reserved = (ntpath.isreserved(part) if hasattr(ntpath, "isreserved")
                    else PureWindowsPath(part).is_reserved())
        if reserved:
            raise ValueError("reserved CPIO path component")
    return parts[-1]


def _numbered_name(name, number):
    if not number:
        return name
    stem, extension = os.path.splitext(name)
    suffix = f" ({number})"
    budget = 255 - len(suffix)
    if len((stem[0] + extension).encode("utf-8")) > budget:
        stem, extension = name, ""
    prefix = stem.encode("utf-8")[:budget - len(extension.encode("utf-8"))]
    return prefix.decode("utf-8", errors="ignore") + suffix + extension


def _unlink_if_owned(path, identity):
    with suppress(FileNotFoundError):
        if os.path.samestat(identity, path.lstat()):
            path.unlink()


class ArchiveStream:
    """Incrementally decompress and stage an incoming AirDrop archive."""

    def __init__(self, output_dir, *, exact=False, check_active=_always_active):
        self.output_dir = Path(output_dir)
        self.exact = exact
        self.check_active = check_active
        self.complete = False
        self._wire_total = 0
        self._decoded_total = 0
        self._format = None  # "gzip" or "dvzip"
        self._magic = bytearray()
        self._decoder = None
        self._envelope_done = False
        # DVZip block framing
        self._hdr_buf = bytearray()
        self._block_left = 0
        self._stored = False
        self._zhead = bytearray()
        # CPIO odc state
        self._cpio_state = "header"
        self._cpio_buf = bytearray()
        self._cpio_need = 76
        self._cpio_done = False
        self._count = 0
        self._names = []
        self._stage = None
        self._file = None
        self._file_left = 0
        self._pending_kind = 0
        self._pending_links = 0
        self._pending_size = 0

    def close(self):
        if self._file is not None:
            try:
                self._file.close()
            finally:
                self._file = None
        if self._stage is not None:
            stage = self._stage
            self._stage = None
            shutil.rmtree(stage, ignore_errors=True)

    def _ensure_stage(self):
        if self._stage is None:
            self.output_dir.mkdir(parents=True, exist_ok=True)
            self._stage = Path(tempfile.mkdtemp(prefix=".airdrop-", dir=self.output_dir))

    def _finish_staged_file(self):
        file = self._file
        self._file = None
        try:
            file.flush()
            os.fsync(file.fileno())
        finally:
            file.close()

    def _feed_cpio(self, data):
        if not data:
            return
        self._decoded_total += len(data)
        if self._decoded_total > _LIMIT:
            raise ValueError("decoded archive exceeds 1 GiB")
        view = memoryview(data)
        pos = 0
        total = len(view)
        while pos < total:
            self.check_active()
            if self._cpio_state == "padding":
                if bytes(view[pos:]).strip(b"\0"):
                    raise ValueError("invalid CPIO padding")
                return
            if self._cpio_state == "data":
                take = min(total - pos, self._file_left)
                self._file.write(view[pos:pos + take])
                pos += take
                self._file_left -= take
                if self._file_left == 0:
                    self._finish_staged_file()
                    self._cpio_state = "header"
                    self._cpio_need = 76
                continue
            need = self._cpio_need - len(self._cpio_buf)
            take = min(total - pos, need)
            self._cpio_buf.extend(view[pos:pos + take])
            pos += take
            if len(self._cpio_buf) < self._cpio_need:
                return
            chunk = bytes(self._cpio_buf)
            self._cpio_buf.clear()
            if self._cpio_state == "header":
                if not _HEADER_RE.fullmatch(chunk):
                    raise ValueError("invalid odc CPIO header")
                self._pending_kind = stat.S_IFMT(int(chunk[18:24], 8))
                self._pending_links = int(chunk[36:42], 8)
                namesize = int(chunk[59:65], 8)
                self._pending_size = int(chunk[65:76], 8)
                if namesize < 2:
                    raise ValueError("invalid CPIO name")
                self._cpio_state = "name"
                self._cpio_need = namesize
            else:  # name
                if chunk[-1:] != b"\0" or b"\0" in chunk[:-1]:
                    raise ValueError("invalid CPIO name")
                name = chunk[:-1].decode("utf-8")
                if name == "TRAILER!!!":
                    if not self._count or self._pending_size:
                        raise ValueError("invalid CPIO trailer")
                    self._cpio_done = True
                    self._cpio_state = "padding"
                    continue
                if self._pending_kind == stat.S_IFDIR and not self._pending_size:
                    _basename(name, True)
                    self._cpio_state = "header"
                    self._cpio_need = 76
                    continue
                if self._pending_kind != stat.S_IFREG or self._pending_links != 1:
                    raise ValueError("unsupported CPIO member")
                self._count += 1
                if self._count > 0xffff or self._pending_size > _LIMIT:
                    raise ValueError("CPIO member exceeds transfer limits")
                clean = _basename(name, False)
                self._ensure_stage()
                self._file = (self._stage / str(self._count)).open("xb")
                self._names.append(clean)
                if self._pending_size == 0:
                    self._finish_staged_file()
                    self._cpio_state = "header"
                    self._cpio_need = 76
                else:
                    self._file_left = self._pending_size
                    self._cpio_state = "data"

    def _feed_zlib(self, compressed):
        try:
            while compressed:
                self.check_active()
                plain = self._decoder.decompress(compressed, _CHUNK)
                if self._decoder.unused_data:
                    raise ValueError("data follows compressed stream")
                compressed = self._decoder.unconsumed_tail
                if plain:
                    self._feed_cpio(plain)
        except zlib.error as exc:
            raise ArchiveIntegrityError(f"invalid compressed stream: {exc}") from exc

    def _feed_gzip(self, data):
        if self._envelope_done:
            if data:
                raise ValueError("data follows compressed stream")
            return
        self._feed_zlib(data)
        if self._decoder.eof:
            self._envelope_done = True
            if not self._cpio_done:
                raise ValueError("truncated archive")
            if not self.exact:
                self.complete = True

    def _feed_dvzip(self, data):
        view = memoryview(data)
        pos = 0
        total = len(view)
        while pos < total:
            self.check_active()
            if self._block_left == 0:
                need = 4 - len(self._hdr_buf)
                take = min(total - pos, need)
                self._hdr_buf.extend(view[pos:pos + take])
                pos += take
                if len(self._hdr_buf) < 4:
                    return
                header = int.from_bytes(self._hdr_buf, "big")
                self._hdr_buf.clear()
                size = header & 0x7fffffff
                consumed_wire = self._wire_total - (total - pos)
                if not 0 < size <= _LIMIT - consumed_wire:
                    raise ValueError("invalid DVZip block length")
                self._stored = bool(header & 0x80000000)
                self._block_left = size
                self._zhead.clear()
                self._decoder = None if self._stored else zlib.decompressobj(zlib.MAX_WBITS)
                continue
            take = min(total - pos, self._block_left)
            part = bytes(view[pos:pos + take])
            pos += take
            self._block_left -= take
            if self._stored:
                self._feed_cpio(part)
            else:
                if len(self._zhead) < 2:
                    self._zhead.extend(part[:2 - len(self._zhead)])
                    if len(self._zhead) == 2 and self._zhead[1] & 0x20:
                        raise ArchiveIntegrityError("zlib preset dictionary unsupported")
                self._feed_zlib(part)
            if self._block_left == 0:
                if not self._stored and not self._decoder.eof:
                    raise ValueError("truncated deflate stream in complete DVZip block")
                self._decoder = None
                if self._cpio_done and not self.exact:
                    if pos < total:
                        raise ValueError("data follows compressed stream")
                    self.complete = True
                    return

    def feed(self, data):
        if not data:
            return
        if self.complete:
            raise ValueError("data follows compressed stream")
        self._wire_total += len(data)
        if self._wire_total > _LIMIT:
            raise ValueError("archive exceeds 1 GiB")
        if self._format is None:
            need = 2 - len(self._magic)
            self._magic.extend(data[:need])
            rest = data[need:]
            if len(self._magic) < 2:
                return
            combined = bytes(self._magic) + rest
            self._magic.clear()
            if combined[:2] == b"\x1f\x8b":
                self._format = "gzip"
                self._decoder = zlib.decompressobj(31)
                self._feed_gzip(combined)
            else:
                self._format = "dvzip"
                self._feed_dvzip(combined)
            return
        if self._format == "gzip":
            self._feed_gzip(data)
        else:
            self._feed_dvzip(data)

    def finish_input(self):
        if self.complete:
            return
        if self._format is None:
            raise ValueError("truncated archive")
        if self._format == "gzip":
            if not self._envelope_done or not self._cpio_done:
                raise ValueError("truncated archive")
        else:
            if self._block_left or self._hdr_buf or not self._cpio_done:
                raise ValueError("truncated archive")
        self.complete = True

    def publish(self, confirm=None) -> list[Path]:
        if not self.complete or self._stage is None:
            raise ValueError("archive is not complete")
        published = []
        with ExitStack() as rollback:
            next_number = {}
            for index, name in enumerate(self._names, 1):
                source = self._stage / str(index)
                identity = source.stat()
                number = next_number.get(name, 0)
                while True:
                    self.check_active()
                    target = self.output_dir / _numbered_name(name, number)
                    try:
                        if os.name == "nt":
                            os.rename(source, target)  # Windows rename is exclusive.
                        else:
                            os.link(source, target)
                    except FileExistsError:
                        number += 1
                        continue
                    rollback.callback(_unlink_if_owned, target, identity)
                    published.append(target)
                    next_number[name] = number + 1
                    break
            self.check_active()
            stage = self._stage
            self._stage = None
            shutil.rmtree(stage)
            if confirm is not None:
                confirm(len(published))
            rollback.pop_all()
        return published


def publish_archive(path, output_dir, *, check_active=_always_active, confirm=None) -> list[Path]:
    """Publish validated files exclusively from a file path. Roll back if confirmation fails."""
    stream = ArchiveStream(output_dir, exact=True, check_active=check_active)
    try:
        with Path(path).open("rb") as source:
            while block := source.read(_CHUNK):
                stream.feed(block)
        stream.finish_input()
        return stream.publish(confirm=confirm)
    finally:
        stream.close()
