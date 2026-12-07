"""Send one small, host-paced AirDrop archive on the paired Mac's awdl0."""

import argparse
import gzip
import http.client
import ipaddress
import socket
import ssl
import zlib

from mac_discover import connect
from mac_receive_gate import ask_before_upload, member, wait_for_host


def chunk(data):
    return f"{len(data):x}\r\n".encode("ascii") + data + b"\r\n"


def verify(address, mode):
    scope = socket.if_nametoindex("awdl0")
    contents = b"bridge receive fixture\n"
    ask_before_upload(address, scope, {"fixture.txt": contents})
    archive = gzip.compress(member("fixture.txt", contents) +
                            member("TRAILER!!!", mode=0), mtime=0)
    split = len(archive) // 2 if mode in ("omit-end-resume", "blocked") else len(archive)
    first = archive[:split]
    with connect(address, scope) as upload:
        if mode == "fixed":
            headers = (f"POST /Upload HTTP/1.1\r\nHost: [{address}]\r\n"
                       f"Content-Length: {len(archive)}\r\nConnection: close\r\n\r\n").encode("ascii")
            upload.sendall(headers + archive)
        else:
            headers = (f"POST /Upload HTTP/1.1\r\nHost: [{address}]\r\n"
                       "Transfer-Encoding: chunked\r\nConnection: close\r\n\r\n").encode("ascii")
            upload.sendall(headers + chunk(first) + (b"0\r\n\r\n" if mode == "normal" else b""))
        print("SENT", len(first), zlib.crc32(first), len(archive), zlib.crc32(archive), flush=True)

        if mode == "omit-end-resume":
            wait_for_host("RESUME")
            upload.sendall(chunk(archive[split:]) + b"0\r\n\r\n")

        phase = input().rstrip("\r")
        if phase == "CHECK_PENDING":
            upload.settimeout(.4)
            try:
                data = upload.recv(1)
            except socket.timeout:
                pass
            else:
                raise ValueError(f"/Upload responded or closed before final RECV_ACK: {data!r}")
            print("PENDING", flush=True)
            wait_for_host("RESULT")
        elif phase != "RESULT":
            raise ValueError(f"unexpected host phase {phase!r}")
        upload.settimeout(6)
        try:
            with http.client.HTTPResponse(upload) as response:
                response.begin()
                print(f"HTTP {response.status}", flush=True)
        except (http.client.RemoteDisconnected, ConnectionResetError, ssl.SSLEOFError):
            print("CLOSED", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("address", type=ipaddress.IPv6Address)
    parser.add_argument("mode", choices=("normal", "fixed", "omit-end-complete", "omit-end-resume", "blocked"))
    args = parser.parse_args()
    if not args.address.is_link_local:
        parser.error("expected a link-local bridge IPv6 address")
    verify(args.address, args.mode)
