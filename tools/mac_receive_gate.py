"""Drive one two-file AirDrop upload from awdl0 with host-controlled phase barriers."""

import argparse
import gzip
import http.client
import ipaddress
import plistlib
import socket

from mac_discover import connect, post


def member(name, content=b"", mode=0o100644):
    path = name.encode("ascii") + b"\0"
    header = (f"070707000000000001{mode:06o}000000000000000001000000"
              f"00000000000{len(path):06o}{len(content):011o}")
    return header.encode("ascii") + path + content


def wait_for_host(phase):
    received = input().rstrip("\r")
    if received != phase:
        raise ValueError(f"expected host phase {phase}, received {received!r}")


def require_busy(address, scope, path):
    with connect(address, scope) as tls:
        # Withhold the entity to also check that 503 precedes any 100 Continue.
        headers = (f"POST {path} HTTP/1.1\r\nHost: [{address}]\r\n"
                   "Content-Length: 123\r\nExpect: 100-continue\r\n\r\n")
        tls.sendall(headers.encode("ascii"))
        with tls.makefile("rb") as stream:
            line = stream.readline(1024)
        if line.split()[1:2] != [b"503"]:
            raise ValueError(f"concurrent {path} did not return HTTP 503: {line!r}")


def ask_before_upload(address, scope, files):
    ask = {"SenderComputerName": "Mac fixture", "Files": [
        {"FileName": name, "FileSize": len(data)} for name, data in files.items()
    ]}
    with connect(address, scope) as tls:
        status, _ = post(tls, address, "/Ask", plistlib.dumps(ask, fmt=plistlib.FMT_BINARY))
        if status != 200:
            raise ValueError(f"/Ask returned HTTP {status}")


def verify(address):
    scope = socket.if_nametoindex("awdl0")
    files = {"one.txt": b"123", "two.txt": b"4567"}
    cpio = b"".join(member(name, data) for name, data in files.items())
    archive = gzip.compress(cpio + member("TRAILER!!!", mode=0), mtime=0)
    ask_before_upload(address, scope, files)
    with connect(address, scope, 30) as upload:
        header = (f"POST /Upload HTTP/1.1\r\nHost: [{address}]\r\n"
                  f"Content-Length: {len(archive)}\r\nConnection: close\r\n\r\n")
        upload.sendall(header.encode("ascii") + archive[:20])
        print(f"UPLOAD_LENGTH {len(archive)}", flush=True)
        wait_for_host("BEGIN_RECEIVED")
        for path in ("/Ask", "/Upload"):
            require_busy(address, scope, path)
        upload.sendall(archive[20:])
        wait_for_host("END_RECEIVED")

        # The host has all bytes but still holds RECV_END, so no ACK can be in flight.
        upload.settimeout(1.25)
        try:
            data = upload.recv(1)
        except socket.timeout:
            pass
        else:
            raise ValueError(f"/Upload replied or closed before the final USB ACK: {data!r}")
        upload.settimeout(30)
        print("WAITING_FOR_ACK", flush=True)
        with http.client.HTTPResponse(upload) as response:
            response.begin()
            if response.status != 200:
                raise ValueError(f"/Upload returned HTTP {response.status} after the final ACK")
        print("HTTP_200", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("address", type=ipaddress.IPv6Address)
    address = parser.parse_args().address
    if not address.is_link_local:
        parser.error("expected a link-local bridge IPv6 address")
    verify(address)


if __name__ == "__main__":
    main()
