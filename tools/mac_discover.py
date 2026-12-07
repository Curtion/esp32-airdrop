"""Check a bridge's TLS 1.2 AirDrop service from the paired Mac's awdl0."""

import argparse
import http.client
import ipaddress
import json
import plistlib
import socket
import ssl
from contextlib import contextmanager


@contextmanager
def connect(address, scope, timeout=12):
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    # The bridge uses a build-local self-signed identity.
    context.check_hostname = False
    context.verify_mode = ssl.CERT_NONE
    context.minimum_version = ssl.TLSVersion.TLSv1_2
    context.maximum_version = ssl.TLSVersion.TLSv1_2
    with socket.socket(socket.AF_INET6, socket.SOCK_STREAM) as raw:
        raw.setsockopt(socket.SOL_SOCKET, 0x1104, 1)  # SO_RECV_ANYIF on macOS
        raw.setsockopt(socket.IPPROTO_IPV6, 125, scope)  # IPV6_BOUND_IF on macOS
        raw.settimeout(timeout)
        raw.connect((str(address), 8770, 0, scope))
        with context.wrap_socket(raw) as tls:
            yield tls


def post(tls, address, path, body):
    request = (f"POST {path} HTTP/1.1\r\nHost: [{address}]:8770\r\n"
               f"Content-Type: application/octet-stream\r\nContent-Length: {len(body)}\r\n"
               "User-Agent: AirDrop/1.0\r\nConnection: keep-alive\r\n\r\n")
    tls.sendall(request.encode("ascii") + body)
    with http.client.HTTPResponse(tls) as response:
        response.begin()
        return response.status, response.read(65537)


def check_plist(status, data, name):
    if status != 200 or not data.startswith(b"bplist00") or len(data) > 65536:
        raise ValueError(f"invalid /Discover response: HTTP {status}, {len(data)} bytes")
    plist = plistlib.loads(data)
    if plist.get("ReceiverComputerName") != name:
        raise ValueError("TLS receiver name differs from USB HELLO_ACK")
    media = plist.get("ReceiverMediaCapabilities")
    if not isinstance(media, bytes) or not isinstance(json.loads(media), dict):
        raise ValueError("ReceiverMediaCapabilities is not JSON in a plist data field")



def discover(tls, address, name):
    body = plistlib.dumps({"DeviceSupportFlags": 111611}, fmt=plistlib.FMT_BINARY)
    status, data = post(tls, address, "/Discover", body)
    check_plist(status, data, name)


def check_pipelined_discover(tls, address, name):
    body = plistlib.dumps({"DeviceSupportFlags": 111611}, fmt=plistlib.FMT_BINARY)
    headers = f"POST /Discover HTTP/1.1\r\nHost: [{address}]\r\n"
    tls.sendall((headers + "Transfer-Encoding: chunked\r\n\r\n").encode("ascii"))
    for part in (body[:9], body[9:]):
        tls.sendall(("%x\r\n" % len(part)).encode("ascii") + part + b"\r\n")
    # Deliver a trailer, the next header and the next entity in one TLS write.
    next_request = headers + f"Content-Length: {len(body)}\r\n\r\n"
    tls.sendall(b"0\r\nX-Test: end\r\n\r\n" + next_request.encode("ascii") + body)
    # A single buffered stream preserves bytes prefetched from response two.
    with tls.makefile("rb") as stream:
        for _ in range(2):
            status = int(stream.readline(1024).split()[1])
            fields = http.client.parse_headers(stream)
            size = int(fields["Content-Length"])
            if not 0 < size <= 65536:
                raise ValueError("invalid /Discover content length")
            check_plist(status, stream.read(size), name)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("address", type=ipaddress.IPv6Address)
    parser.add_argument("name")
    parser.add_argument("--inactive", action="store_true")
    args = parser.parse_args()
    address = args.address
    if not address.is_link_local:
        parser.error("Expected a link-local bridge address")
    scope = socket.if_nametoindex("awdl0")
    with connect(address, scope) as first:
        discover(first, address, args.name)
        with connect(address, scope) as second:
            discover(second, address, args.name)
            check_pipelined_discover(first, address, args.name)
            if first.getpeercert(binary_form=True) != second.getpeercert(binary_form=True):
                raise ValueError("TLS workers presented different identities")
    print("PASS two simultaneous TLS connections, keep-alive and native /Discover plist", flush=True)
    if args.inactive:
        for path in ("/Ask", "/Upload"):
            with connect(address, scope) as tls:
                # A sender waiting for 100 Continue has not sent its entity.
                headers = (f"POST {path} HTTP/1.1\r\nHost: [{address}]\r\n"
                           "Expect: 100-continue\r\nContent-Length: 256\r\n\r\n")
                tls.sendall(headers.encode("ascii"))
                with tls.makefile("rb") as stream:
                    status = int(stream.readline(1024).split()[1])
                if status != 503:
                    raise ValueError(f"inactive {path}: HTTP {status}, expected 503")
            print(f"PASS inactive {path} returned 503", flush=True)


if __name__ == "__main__":
    main()
