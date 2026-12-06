"""Report only mDNS browse questions from the tested bridge on the Mac's awdl0."""
import ipaddress
import socket
import struct
import sys
import time


def observe(address):
    scope = socket.if_nametoindex("awdl0")
    with socket.socket(socket.AF_INET6, socket.SOCK_DGRAM) as sock:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEPORT, 1)
        sock.setsockopt(socket.SOL_SOCKET, 0x1104, 1)  # Darwin SO_RECV_ANYIF
        sock.setsockopt(socket.IPPROTO_IPV6, 125, scope)  # Darwin IPV6_BOUND_IF
        sock.bind(("::", 5353))
        group = socket.inet_pton(socket.AF_INET6, "ff02::fb") + struct.pack("@I", scope)
        sock.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_JOIN_GROUP, group)
        sock.settimeout(.5)
        print("LISTENING", flush=True)
        end = time.monotonic() + 7
        found = set()
        while time.monotonic() < end:
            try:
                data, sender = sock.recvfrom(2048)
            except socket.timeout:
                continue
            if (ipaddress.IPv6Address(sender[0]) != address or len(data) < 12 or
                    data[2] & 0x80 or data[4:6] == b"\0\0"):
                continue
            for service in (b"_airdrop", b"_appsvcprepair"):
                if bytes([len(service)]) + service in data.lower():
                    found.add(service.decode("ascii"))
        print("FOUND " + " ".join(sorted(found)), flush=True)


if __name__ == "__main__":
    observe(ipaddress.IPv6Address(sys.argv[1]))
