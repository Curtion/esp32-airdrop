"""Offer a bounded AirDrop test receiver on this Mac's AWDL interface."""

import argparse
from contextlib import closing
import http.client
import ipaddress
import plistlib
import re
import socket
import ssl
import subprocess
import tempfile
from pathlib import Path


def local_address():
    interface = subprocess.check_output(["ifconfig", "awdl0"], text=True)
    address, = re.findall(r"inet6 (fe80::[0-9a-fA-F:]+)%awdl0", interface)
    return address


def listener(address):
    scope = socket.if_nametoindex("awdl0")
    sock = socket.socket(socket.AF_INET6, socket.SOCK_STREAM)
    try:
        sock.setsockopt(socket.SOL_SOCKET, 0x1104, 1)  # SO_RECV_ANYIF
        sock.setsockopt(socket.IPPROTO_IPV6, 125, scope)  # IPV6_BOUND_IF
        sock.bind((address, 0, 0, scope))
        sock.settimeout(25)
        return sock
    except BaseException:
        sock.close()
        raise


def tls_server(directory):
    cert, key = directory / "cert.pem", directory / "key.pem"
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-subj", "/CN=bridge-test", "-out", str(cert), "-keyout", str(key)],
                   check=True, stderr=subprocess.DEVNULL)
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.minimum_version = context.maximum_version = ssl.TLSVersion.TLSv1_2
    context.load_cert_chain(str(cert), str(key))
    return context


def response(conn, status):
    body = plistlib.dumps({"ReceiverComputerName": "Bridge Fixture"}, fmt=plistlib.FMT_BINARY)
    conn.sendall((f"HTTP/1.1 {status}\r\nContent-Length: {len(body)}\r\n"
                  "Content-Type: application/octet-stream\r\nConnection: keep-alive\r\n\r\n").encode() + body)


def read_aborted_upload(stream):
    data = bytearray()
    while True:
        try:
            line = stream.readline(128)
        except (ConnectionResetError, ssl.SSLEOFError):
            line = b""
        if not line:
            break
        count = int(line.strip(), 16)
        if not 0 < count <= 65536 + 4 or len(data) + count > 1 << 19:
            raise ValueError("unexpected upload terminator or out-of-budget HTTP chunk")
        block = stream.read(count)
        data += block
        if len(block) < count:
            break
        if stream.read(2) != b"\r\n":
            break
    if not data or b"TRAILER!!!\x00" in data:
        raise ValueError("expected an unfinished DVZip/CPIO upload")
    print(f"UNFINISHED {len(data)}", flush=True)


def wait_closed(stream, phase):
    try:
        if stream.read(1):
            raise ValueError(f"sender continued after unanswered {phase}")
    except (ConnectionResetError, ssl.SSLEOFError):
        pass
    print(f"{phase}_CLOSED", flush=True)


def serve(args):
    with tempfile.TemporaryDirectory(prefix="bridge-peer-") as work, closing(listener(local_address())) as sock:
        if args.case in ("abort-waking", "abort-waking-immediate", "wake-timeout"):
            # Reserve this Mac's temporary port without listening, for the entire wake attempt.
            print("PORT", sock.getsockname()[1], flush=True)
            if input().strip() != "RELEASE":
                raise ValueError("expected port release after WAKING ended")
            print("PORT_RELEASED", flush=True)
            return
        context = tls_server(Path(work))
        sock.listen(2)
        print("PORT", sock.getsockname()[1], flush=True)
        discover_connection = None
        for number in range(8):
            raw, source = sock.accept()
            with raw:
                if ipaddress.ip_address(source[0]) != args.bridge:
                    continue
                raw.settimeout(110)
                try:
                    conn = context.wrap_socket(raw, server_side=True)
                except (ssl.SSLEOFError, ConnectionResetError):
                    continue  # A TCP-only reachability check can precede TLS.
                with conn, conn.makefile("rb") as stream:
                    for _ in range(3):
                        request = stream.readline(1024).split()
                        if not request:
                            break
                        if len(request) != 3 or request[0] != b"POST":
                            raise ValueError("unexpected test receiver request")
                        headers = http.client.parse_headers(stream)
                        if headers.get("Expect", "").lower() == "100-continue":
                            conn.sendall(b"HTTP/1.1 100 Continue\r\n\r\n")
                        route = request[1]
                        if route == b"/Upload":
                            if (args.case not in ("bad-crc", "abort-transferring", "credit-stall")
                                    or headers.get("Transfer-Encoding", "").lower() != "chunked"):
                                raise ValueError("unexpected Upload")
                            read_aborted_upload(stream)
                            return
                        length = int(headers.get("Content-Length", "-1"))
                        if not 0 <= length <= 65536:
                            raise ValueError("unexpected plist size")
                        plist = plistlib.loads(stream.read(length))
                        if route == b"/Discover":
                            if args.case == "abort-connecting":
                                print("DISCOVER_PENDING", flush=True)
                                wait_closed(stream, "DISCOVER")
                                return
                            discover_connection = number
                            if args.case == "reject":
                                conn.sendall(b"HTTP/1.1 100 Continue\r\n\r\n")
                            response(conn, "200 OK")
                        elif route == b"/Ask":
                            files = plist.get("Files") or []
                            if (discover_connection is None or number == discover_connection or len(files) != 1
                                    or files[0].get("FileName") != args.name or files[0].get("FileSize") != args.size):
                                raise ValueError("unexpected AirDrop Ask or reused Discover connection")
                            if args.case == "reject":
                                conn.sendall(b"HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n")
                                print("REJECTED", flush=True)
                                return
                            if args.case == "bad-crc":
                                # An accepted Ask may require a new socket for Upload.
                                conn.sendall(b"HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
                                break
                            if args.case in ("ask-timeout", "abort-waiting-accept"):
                                if args.case == "abort-waiting-accept":
                                    print("ASK_PENDING", flush=True)
                                wait_closed(stream, "ASK")
                                return
                            response(conn, "200 OK")
                        else:
                            raise ValueError("unexpected route")
        raise ValueError("no matching send completed")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("bridge", type=ipaddress.IPv6Address)
    parser.add_argument("case", choices=("reject", "ask-timeout", "bad-crc", "abort-waking",
                                         "abort-waking-immediate", "wake-timeout", "abort-connecting",
                                         "abort-waiting-accept", "abort-transferring", "credit-stall"))
    parser.add_argument("name")
    parser.add_argument("size", type=int)
    serve(parser.parse_args())
