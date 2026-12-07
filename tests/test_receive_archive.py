import gzip
import os
import struct
import tempfile
import unittest
import zlib
from pathlib import Path
from unittest.mock import patch

from tools.receive_archive import ArchiveStream, publish_archive


def member(name, data=b"", mode=0o100644, links=1):
    name = name.encode("utf-8") if isinstance(name, str) else name
    # Portable ASCII (odc) header: 7 short fields, mtime, namesize, filesize.
    fields = (0, 1, mode, 501, 20, links, 0)
    header = ("070707" + "".join(f"{value:06o}" for value in fields)
              + f"{0:011o}{len(name) + 1:06o}{len(data):011o}").encode("ascii")
    return header + name + b"\0" + data


TRAILER = member("TRAILER!!!", mode=0)


def dvzip(data, *, stored=False):
    payload = data if stored else zlib.compress(data)
    return struct.pack(">I", len(payload) | (0x80000000 if stored else 0)) + payload


class ReceiveArchiveTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.wire = self.root / "received.archive"
        self.out = self.root / "output"

    def test_streaming_dvzip_and_gzip_commit_without_eof(self):
        raw = (member(".", mode=0o40755) + member("./旅行", mode=0o40755, links=2)
               + member("./旅行/照片.jpg", b"photo") + member("empty.txt") + TRAILER)
        for label, wire in [
            ("gzip", gzip.compress(raw + b"\0" * (-len(raw) % 512))),
            ("dvzip", dvzip(raw[:50], stored=True) + dvzip(raw[50:])),
        ]:
            with self.subTest(label=label):
                out = self.root / f"stream-{label}"
                stream = ArchiveStream(out, exact=False)
                try:
                    for pos in range(0, len(wire), 13):
                        self.assertFalse(stream.complete)
                        stream.feed(wire[pos:pos + 13])
                    self.assertTrue(stream.complete)
                    paths = stream.publish()
                    self.assertEqual([p.name for p in paths], ["照片.jpg", "empty.txt"])
                    self.assertEqual([p.read_bytes() for p in paths], [b"photo", b""])
                finally:
                    stream.close()

    def test_mixed_dvzip_blocks_can_split_a_header_name_or_body(self):
        data = bytes(range(256)) * 1024
        raw = member("./目录/📷.bin", data) + TRAILER
        self.wire.write_bytes(dvzip(raw[:3], stored=True) + dvzip(raw[3:80])
                              + dvzip(raw[80:130000], stored=True) + dvzip(raw[130000:]))
        paths = publish_archive(self.wire, self.out)
        self.assertEqual([p.name for p in paths], ["📷.bin"])
        self.assertEqual(paths[0].read_bytes(), data)

    def test_publish_keeps_originals_and_numbers_duplicate_basenames(self):
        self.out.mkdir()
        first = self.out / "照片.jpg"
        first.write_bytes(b"original")
        (self.out / "照片 (1).jpg").mkdir()
        raw = member("./相册/照片.jpg", b"one") + member("照片.jpg", b"two") + TRAILER
        self.wire.write_bytes(dvzip(raw))
        paths = publish_archive(self.wire, self.out)
        self.assertEqual(paths, [self.out / "照片 (2).jpg", self.out / "照片 (3).jpg"])
        self.assertEqual([p.read_bytes() for p in [first, *paths]], [b"original", b"one", b"two"])

    def test_publish_rejects_unsafe_components_even_in_ignored_directories(self):
        self.out.mkdir()
        for name, mode in [
            ("../note", 0o100644), ("/absolute", 0o100644), ("././note", 0o100644),
            ("folder//note", 0o100644), ("C:relative", 0o100644), ("a\\b", 0o100644),
            ("CON.csv", 0o100644), ("COM¹.log", 0o100644), ("file:stream", 0o100644),
            ("a/name.", 0o100644), ("a\x7fb", 0o100644), ("text?/", 0o40755),
            ("bad /file", 0o100644), ("文" * 86, 0o100644), (b"bad\xff", 0o100644),
        ]:
            with self.subTest(name=name):
                raw = member("first", b"keep staged") + member(name, mode=mode) + TRAILER
                self.wire.write_bytes(gzip.compress(raw))
                with self.assertRaises(ValueError):
                    publish_archive(self.wire, self.out)
                self.assertEqual(list(self.out.iterdir()), [])

    def test_session_abort_rolls_back_files_already_published_in_this_batch(self):
        self.out.mkdir()
        original = self.out / "one"
        original.write_bytes(b"original")
        self.wire.write_bytes(dvzip(member("one", b"new") + member("two") + TRAILER))

        def session_alive():
            if (self.out / "one (1)").exists():
                raise OSError("session closed")

        with self.assertRaisesRegex(OSError, "session closed"):
            publish_archive(self.wire, self.out, check_active=session_alive)
        self.assertEqual(list(self.out.iterdir()), [original])
        self.assertEqual(original.read_bytes(), b"original")

    def test_collision_suffix_fits_the_output_filesystem_component_limit(self):
        self.out.mkdir()
        for name, numbered in [
            ("字" * 83 + ".txt", "字" * 82 + " (1).txt"),
            ("x." + "y" * 253, "x." + "y" * 249 + " (1)"),
            (".hidden", ".hidden (1)"),
        ]:
            with self.subTest(name=name):
                (self.out / name).write_bytes(b"original")
                self.wire.write_bytes(dvzip(member(name, b"next") + TRAILER, stored=True))
                self.assertEqual(publish_archive(self.wire, self.out), [self.out / numbered])
                self.assertEqual((self.out / name).read_bytes(), b"original")

    def test_rollback_keeps_a_concurrent_replacement_of_a_published_file(self):
        self.out.mkdir()
        self.wire.write_bytes(dvzip(member("one", b"from transfer") + member("two") + TRAILER))
        replacement = self.root / "replacement"
        replacement.write_bytes(b"owned by another process")

        def disconnected_after_replacement():
            if (self.out / "one").exists():
                replacement.replace(self.out / "one")
                raise OSError("session closed")

        with self.assertRaisesRegex(OSError, "session closed"):
            publish_archive(self.wire, self.out, check_active=disconnected_after_replacement)
        self.assertEqual((self.out / "one").read_bytes(), b"owned by another process")
        self.assertEqual(list(self.out.iterdir()), [self.out / "one"])

    def assert_rejected(self, wire):
        self.out.mkdir(exist_ok=True)
        self.wire.write_bytes(wire)
        with self.assertRaises(ValueError):
            publish_archive(self.wire, self.out)
        self.assertEqual(list(self.out.iterdir()), [])

    def test_compression_integrity_including_bytes_after_the_cpio_trailer(self):
        raw = member("first", b"bytes") + TRAILER
        gzip_wire = gzip.compress(raw)
        block = dvzip(raw)
        for wire in [
            b"", gzip_wire[:-1], gzip_wire[:-8] + bytes(8), gzip_wire + gzip_wire,
            gzip_wire + b"x", block[:-1], block + b"x", block + bytes(4),
            (len(block) - 3).to_bytes(4, "big") + block[4:] + b"x",
            dvzip(raw, stored=True) + b"\x80\0\0\x02z", dvzip(raw[:-1]),
        ]:
            with self.subTest(wire=wire[:12]):
                self.assert_rejected(wire)

    def test_cpio_trailer_member_types_and_header_lengths_are_validated(self):
        first = member("first", b"bytes")
        normal = member("another", b"contents")
        for invalid in [
            TRAILER, first, first + TRAILER + b"oops", first + member("TRAILER!!!", b"x"),
            first + member("link", b"target", mode=0o120777) + TRAILER,
            first + member("hardlink", links=2) + TRAILER,
            first + member("dir", b"x", mode=0o40755) + TRAILER,
            first + member("fifo", mode=0o10644) + TRAILER,
            first + normal[:59] + b"000008" + normal[65:] + TRAILER,
            first + normal[:65] + b"77777777777" + normal[76:] + TRAILER,
            first + member("na\0me") + TRAILER,
        ]:
            with self.subTest(cpio=invalid[len(first):len(first) + 90]):
                self.assert_rejected(gzip.compress(invalid))

    def test_storage_error_leaves_no_published_file_or_staging_directory(self):
        self.out.mkdir()
        self.wire.write_bytes(gzip.compress(member("one") + member("two") + TRAILER))
        with patch.object(os, "fsync", side_effect=[None, OSError("disk full")]):
            with self.assertRaisesRegex(OSError, "disk full"):
                publish_archive(self.wire, self.out)
        self.assertEqual(list(self.out.iterdir()), [])
