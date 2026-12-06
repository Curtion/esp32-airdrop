"""Validate an AirDrop gzip/DVZip stream and its portable ASCII (odc) CPIO members."""

import io
import ntpath
import os
import re
import stat
import tempfile
import zlib
from contextlib import ExitStack, nullcontext, suppress
from pathlib import Path, PureWindowsPath


_CHUNK = 64 * 1024
_LIMIT = 1 << 30


class IncompleteArchive(ValueError):
    """The staged prefix can still be completed by appending wire data."""


class ArchiveIntegrityError(ValueError):
    """The compressed stream failed its integrity check."""


def _always_active():
    pass


def _inflate(chunks, window):
    decoder = zlib.decompressobj(window)
    try:
        for compressed in chunks:
            if decoder.eof:
                raise ValueError("data follows compressed stream")
            while compressed:
                plain = decoder.decompress(compressed, _CHUNK)
                if decoder.unused_data:
                    raise ValueError("data follows compressed stream")
                compressed = decoder.unconsumed_tail
                if plain:
                    yield plain
        if not decoder.eof:
            if window == 31:  # A gzip stream has no declared wire length.
                raise IncompleteArchive("truncated gzip stream")
            raise ValueError("truncated deflate stream in complete DVZip block")
    except zlib.error as exc:
        raise ArchiveIntegrityError(f"invalid compressed stream: {exc}") from exc


class _DecodedStream(io.RawIOBase):
    """Adapt bounded decompressor chunks to the CPIO reader's exact-size reads."""

    def __init__(self, chunks):
        self.chunks = iter(chunks)
        self.pending = memoryview(b"")
        self.total = 0

    def readable(self):
        return True

    def readinto(self, buffer):
        if not self.pending:
            self.pending = memoryview(next(self.chunks, b""))
            self.total += len(self.pending)
            if self.total > _LIMIT:
                raise ValueError("decoded archive exceeds 1 GiB")
        count = min(len(self.pending), len(buffer))
        buffer[:count] = self.pending[:count]
        self.pending = self.pending[count:]
        return count


def _exact(stream, size, short=IncompleteArchive):
    data = stream.read(size)
    if len(data) != size:
        raise short("truncated archive")
    return data


def _block_chunks(source, size, check_active, short=IncompleteArchive):
    while size:
        check_active()
        data = _exact(source, min(size, _CHUNK), short)
        size -= len(data)
        yield data


def _decoded_chunks(source, check_active, gzip):
    remaining = os.fstat(source.fileno()).st_size
    if remaining > _LIMIT:
        raise ValueError("archive exceeds 1 GiB")
    if gzip:
        yield from _inflate(_block_chunks(source, remaining, check_active), 31)
    else:
        while remaining:
            header = int.from_bytes(_exact(source, 4), "big")
            size = header & 0x7fffffff
            if not 0 < size <= _LIMIT - source.tell():
                raise ValueError("invalid DVZip block length")
            if size > remaining - 4:
                raise IncompleteArchive("truncated DVZip block")
            block = _block_chunks(source, size, check_active)
            if header & 0x80000000:
                yield from block
            else:
                yield from _inflate(block, zlib.MAX_WBITS)
            remaining -= 4 + size
    if source.read(1):
        raise ValueError("archive changed while reading")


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


def _members(path, stage, check_active):
    with Path(path).open("rb") as source:
        gzip = source.peek(2)[:2] == b"\x1f\x8b"
        chunks = _decoded_chunks(source, check_active, gzip)
        # Only DVZip may append another block after the current compressed data ends.
        short_member = ValueError if gzip else IncompleteArchive
        count = 0
        with io.BufferedReader(_DecodedStream(chunks)) as stream:
            while True:
                check_active()
                header = _exact(stream, 76, short_member)
                if not re.fullmatch(b"070707[0-7]{70}", header):
                    raise ValueError("invalid odc CPIO header")
                kind = stat.S_IFMT(int(header[18:24], 8))
                links = int(header[36:42], 8)
                namesize = int(header[59:65], 8)
                size = int(header[65:76], 8)
                name = _exact(stream, namesize, short_member)
                if namesize < 2 or name[-1:] != b"\0" or b"\0" in name[:-1]:
                    raise ValueError("invalid CPIO name")
                name = name[:-1].decode("utf-8")
                if name == "TRAILER!!!":
                    if not count or size:
                        raise ValueError("invalid CPIO trailer")
                    for padding in iter(lambda: stream.read(_CHUNK), b""):
                        check_active()
                        if padding.strip(b"\0"):
                            raise ValueError("invalid CPIO padding")
                    return
                if kind == stat.S_IFDIR and not size:
                    _basename(name, True)
                    continue
                if kind != stat.S_IFREG or links != 1:
                    raise ValueError("unsupported CPIO member")
                count += 1
                if count > 0xffff or size > _LIMIT:
                    raise ValueError("CPIO member exceeds transfer limits")
                name = _basename(name, False)
                with ((stage / str(count)).open("xb") if stage else nullcontext()) as file:
                    for data in _block_chunks(stream, size, check_active, short_member):
                        if file is not None:
                            file.write(data)
                    if file is not None:
                        file.flush()
                        os.fsync(file.fileno())
                yield name


def validate_archive(path, *, check_active=_always_active) -> int:
    """Fully validate the staged wire archive and return its regular file count."""
    return sum(1 for _ in _members(path, None, check_active))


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


def publish_archive(path, output_dir, *, check_active=_always_active, confirm=None) -> list[Path]:
    """Publish validated files exclusively. Roll them back if final confirmation fails."""
    output_dir = Path(output_dir)
    output_dir.mkdir(parents=True, exist_ok=True)
    published = []
    with ExitStack() as rollback:
        with tempfile.TemporaryDirectory(prefix=".airdrop-", dir=output_dir) as temporary:
            stage = Path(temporary)
            names = list(_members(path, stage, check_active))
            next_number = {}
            for index, name in enumerate(names, 1):
                source = stage / str(index)
                identity = source.stat()
                number = next_number.get(name, 0)
                while True:
                    check_active()
                    target = output_dir / _numbered_name(name, number)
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
            check_active()
        if confirm is not None:
            confirm(len(published))
        rollback.pop_all()
    return published
