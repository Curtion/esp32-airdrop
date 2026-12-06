"""Run over SSH on the paired Mac, using its awdl0 for every echo request."""

import ipaddress
import os
import socket
import struct
import subprocess
import sys
import time


def probe(address, duration=25):
    scope = socket.if_nametoindex("awdl0")
    # Darwin exposes these options in its system headers, but not in Python 3.9.
    recv_anyif = 0x1104
    ipv6_bound_if = 125
    browse = subprocess.Popen(
        ["dns-sd", "-includeAWDL", "-B", "_airdrop._tcp", "local."],
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    )
    try:
        with socket.socket(socket.AF_INET6, socket.SOCK_DGRAM, socket.IPPROTO_ICMPV6) as sock:
            sock.setsockopt(socket.SOL_SOCKET, recv_anyif, 1)
            sock.setsockopt(socket.IPPROTO_IPV6, ipv6_bound_if, scope)
            deadline = time.monotonic() + duration
            sequence = replies = 0
            while time.monotonic() < deadline and replies < 3:
                sequence += 1
                token = os.urandom(24)
                request = struct.pack("!BBHHH", 128, 0, 0, 0, sequence) + token
                sock.sendto(request, (str(address), 0, 0, scope))
                attempt = time.monotonic() + 1
                while time.monotonic() < attempt:
                    sock.settimeout(max(0.001, attempt - time.monotonic()))
                    try:
                        data, sender = sock.recvfrom(512)
                    except socket.timeout:
                        break
                    if (ipaddress.IPv6Address(sender[0]) == address and
                            data[:2] == b"\x81\x00" and data[8:] == token):
                        replies += 1
                        break
                time.sleep(0.25)
            print(f"IPv6 echo replies from {address}%awdl0: {replies}/{sequence}", flush=True)
            return replies
    finally:
        browse.terminate()
        try:
            browse.wait(timeout=3)
        except subprocess.TimeoutExpired:
            browse.kill()
            browse.wait()


if __name__ == "__main__":
    address = ipaddress.IPv6Address(sys.argv[1])
    if sys.platform != "darwin" or not address.is_link_local:
        sys.exit("Expected a link-local IPv6 address on macOS")
    sys.exit(0 if probe(address) else 1)
