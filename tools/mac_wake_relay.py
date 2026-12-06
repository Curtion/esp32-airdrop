"""Delay one paired bridge's access to this Mac's native AirDrop receiver."""

import argparse
from contextlib import contextmanager
import ipaddress
import json
import re
import select
import socket
import subprocess
import sys
import threading
import time

from mac_send_faults import listener, local_address


MFR = bytes.fromhex("4c000512400000000000000003000000000000000000")


@contextmanager
def observation():
    """Count only exact anonymous AirDrop manufacturer-data fields."""
    hex_data = MFR.hex()
    spaced = MFR.hex(" ")
    predicate = (f'process == "bluetoothd" AND (eventMessage CONTAINS[c] "{hex_data}" '
                 f'OR eventMessage CONTAINS[c] "{spaced}")')
    samples = set()

    def collect(stream):
        for line in stream:
            try:
                event = json.loads(line)
            except ValueError:
                continue
            message = event.get("eventMessage", "")
            fields = re.findall(r"MFR Data:\s*<?((?:[0-9a-f]{2}[ \t]*)+)(?![0-9a-f])", message, re.I)
            fields += re.findall(r"kCBAdvDataManufacturerData\s*=\s*\{length\s*=\s*22,\s*bytes\s*=\s*0x([0-9a-f]+)\}", message, re.I)
            if any(re.sub(r"\s", "", field).lower() == hex_data for field in fields):
                samples.add(event.get("timestamp") or time.monotonic_ns())

    with subprocess.Popen(["/usr/bin/log", "stream", "--style", "ndjson", "--level", "debug",
                           "--predicate", predicate], stdout=subprocess.PIPE, text=True) as process:
        worker = threading.Thread(target=collect, args=(process.stdout,), daemon=True)
        worker.start()
        try:
            yield samples, process
        finally:
            if process.poll() is None:
                process.terminate()
            process.wait(timeout=4)
            worker.join(timeout=2)


def forward(client, address):
    scope = socket.if_nametoindex("awdl0")
    with client:
        client.settimeout(8)
        if not client.recv(1, socket.MSG_PEEK):
            return  # The TCP reachability probe finishes without application bytes.
        with socket.socket(socket.AF_INET6, socket.SOCK_STREAM) as native:
            native.settimeout(8)
            native.setsockopt(socket.SOL_SOCKET, 0x1104, 1)
            native.setsockopt(socket.IPPROTO_IPV6, 125, scope)
            native.connect((address, 8770, 0, scope))
            peers = {client: native, native: client}
            while peers:
                ready = select.select(list(peers), [], [], 65)[0]
                if not ready:
                    raise TimeoutError("idle relay connection")
                for source in ready:
                    data = source.recv(32768)
                    if data:
                        peers[source].sendall(data)
                    else:
                        peers.pop(source).shutdown(socket.SHUT_WR)


def run(bridge, trigger):
    address = local_address()
    errors = []

    def relay(client):
        try:
            forward(client, address)
        except (BrokenPipeError, ConnectionResetError):
            # Either TLS endpoint may reset its TCP socket after the HTTP response.
            pass
        except OSError as exc:
            errors.append(exc)

    with listener(address) as entry, observation() as (samples, observer):
        time.sleep(3)
        if trigger == "advertisement" and (samples or observer.poll() is not None):
            raise RuntimeError("exact BLE observer unavailable or background already matches")
        print("PORT", entry.getsockname()[1], flush=True)
        if input().strip() != "WAKING":
            return
        baseline = len(samples)
        start = time.monotonic()
        if trigger == "timer":
            time.sleep(2.5)
        else:
            while len(samples) == baseline:
                if time.monotonic() - start > 22 or observer.poll() is not None:
                    raise TimeoutError("no matching post-WAKING advertisement observed")
                time.sleep(.05)
        entry.listen(6)
        print(f"LISTEN {trigger} {time.monotonic()-start:.3f}s samples={len(samples)-baseline}", flush=True)
        workers = []
        deadline = time.monotonic() + 110
        while time.monotonic() < deadline:
            ready = select.select([sys.stdin, entry], [], [], 1)[0]
            if sys.stdin in ready and sys.stdin.readline().strip() in ("STOP", ""):
                break
            if entry in ready:
                client, source = entry.accept()
                if ipaddress.ip_address(source[0]) != bridge or len(workers) >= 10:
                    client.close()
                    continue
                worker = threading.Thread(target=relay, args=(client,), daemon=True)
                workers.append(worker)
                worker.start()
        for worker in workers:
            worker.join(timeout=1)
        if errors:
            raise errors[0]
        print(f"RELAY_END connections={len(workers)} samples={len(samples)-baseline}", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("bridge", type=ipaddress.IPv6Address)
    parser.add_argument("trigger", choices=("advertisement", "timer"))
    options = parser.parse_args()
    run(options.bridge, options.trigger)
