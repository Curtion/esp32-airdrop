"""Decode actual firmware wire bytes using independent host implementations."""
import plistlib
from http.client import HTTPResponse
from io import BytesIO
import subprocess
import sys
import tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))
from tools.receive_archive import publish_archive


def check_ask(path, name, uti):
    request = plistlib.loads(path.read_bytes())
    assert request == {
        "TransferID": {"id": "a61fcec2-6f38-4a8f-be57-600101000008"},
        "TransferType": {"files": {}},
        "SenderID": "123456abcdef",
        "BundleID": "com.apple.finder",
        "SenderComputerName": "桥接器 🐕",
        "SenderModelName": "MacBookPro18,3",
        "Items": [],
        "Files": [{"FileName": name, "FileType": uti, "FileSize": 1,
                   "FileBomPath": "./" + name, "FileIsDirectory": False, "ConvertMediaFormats": False}],
        "ConvertMediaFormats": False,
    }


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as directory:
        root = Path(directory)
        subprocess.run([sys.argv[1], directory], check=True)
        check_ask(root / "unicode.plist", "中文 🐕.TXT", "public.plain-text")
        check_ask(root / "longest.plist", "a" * 255, "public.data")
        upload = (root / "upload.http").read_bytes()

        class Socket:
            def makefile(self, mode):
                return BytesIO(b"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n" + upload)

        body = HTTPResponse(Socket())
        body.begin()
        stored = body.read()
        # Each 4-byte DVZip header gives the following stored block length.
        pos = 0
        cpio = bytearray()
        while pos < len(stored):
            header = int.from_bytes(stored[pos:pos + 4], "big")
            size = header & 0x7fffffff
            assert header >> 31 and 1 <= size <= 65536
            cpio.extend(stored[pos + 4:pos + 4 + size])
            pos += size + 4
        assert pos == len(stored) and len(cpio) % 512 == 0
        assert cpio.startswith(b"070707") and b"TRAILER!!!\0" in cpio
        path = root / "upload.dvzip"
        path.write_bytes(stored)
        file, = publish_archive(path, root / "received")
        assert file.name == "中文 🐕.TXT" and file.read_bytes() == bytes(range(256)) * 256 + b"\0\1\2"
