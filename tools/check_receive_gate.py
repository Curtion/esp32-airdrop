"""Check concurrent AirDrop admission and the final receive ACK against a paired Mac."""

import argparse
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import time

from .bridge_protocol import ReceiveAsk, Type
from .bridge_receive import Receiver
from .bridge_session import BridgeConnection, open_port
from .check_peers import observe_queries
from .check_receive import check_busy
from .mac_fixture import interactive_mac_fixture, link_local, ssh_to_mac


def receive_until(bridge, receiver, expected, mac, timeout=35):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline and mac.poll() is None:
        try:
            frame = bridge.next_event(.25)
        except TimeoutError:
            continue
        if frame.type == expected:
            return frame
        if frame.type == Type.TRANSFER_ABORT or (receiver.transfer_id and frame.type == Type.READY):
            raise ValueError(f"receive interrupted before {expected.name}")
        if frame.type in (Type.RECV_ASK, Type.RECV_BEGIN, Type.RECV_END):
            raise ValueError(f"unexpected receive frame 0x{frame.type:02x} before {expected.name}")
        receiver.handle(frame)
    raise TimeoutError(f"did not receive {expected.name} while the paired Mac was active")


def expect_mac(mac, phase):
    message = mac.stdout.readline().strip()
    if message != phase:
        raise ValueError(f"expected {phase} from the paired Mac, received {message!r}")


def verify(bridge, ssh, output):
    address = link_local(bridge.open_session().mac)
    with (Receiver(bridge, output) as receiver,
          interactive_mac_fixture(ssh, "mac_receive_gate.py", address, imports=("mac_discover.py",),
                                  timeout=75) as mac):
        ask = receive_until(bridge, receiver, Type.RECV_ASK, mac)
        meta = ReceiveAsk.decode(ask.payload)
        received = (meta.sender_name, meta.primary_name, meta.expected_files, meta.expected_size)
        if received != ("Mac fixture", "one.txt", 2, 7):
            raise ValueError(f"unexpected RECV_ASK metadata: {meta}")
        check_busy(bridge)
        bridge.reply_receive_ask(ask.id, accept=True)
        length_line = mac.stdout.readline().split()
        if len(length_line) != 2 or length_line[0] != "UPLOAD_LENGTH":
            raise ValueError(f"expected archive length from the paired Mac, received {length_line}")
        wire_length = int(length_line[1])
        begin = receive_until(bridge, receiver, Type.RECV_BEGIN, mac)
        if len(begin.payload) != 24 or begin.id != ask.id:
            raise ValueError("invalid RECV_BEGIN header or transfer ID")
        peer, count, length, original = struct.unpack("<6sHQQ", begin.payload)
        if peer == bytes(6) or peer != meta.peer_mac or (count, length, original) != (2, wire_length, 7):
            raise ValueError(f"unexpected RECV_BEGIN {peer.hex(':')}, {count=}, {length=}, {original=}")
        receiver.handle(begin)
        check_busy(bridge)
        print("BEGIN_RECEIVED", file=mac.stdin, flush=True)

        end = receive_until(bridge, receiver, Type.RECV_END, mac)
        if end.id != begin.id or len(end.payload) != 12:
            raise ValueError("invalid RECV_END header or transfer ID")
        print("END_RECEIVED", file=mac.stdin, flush=True)
        expect_mac(mac, "WAITING_FOR_ACK")
        # The streaming decoder stages files in a private directory before END.
        # Only the two final file paths must remain unpublished at this barrier.
        if receiver.published or any(not entry.is_dir() for entry in output.iterdir()):
            raise ValueError("file published before final validation")

        observe_queries(ssh, address, lambda: None, set())
        observe_queries(ssh, address, lambda: receiver.handle(end), {"_airdrop", "_appsvcprepair"})
        expected = {"one.txt": b"123", "two.txt": b"4567"}
        if {path.name: path.read_bytes() for path in receiver.published} != expected:
            raise ValueError("published filenames or bytes differ from the two source files")
        if set(output.iterdir()) != set(receiver.published):
            raise ValueError("unexpected files remain in the output directory")
        expect_mac(mac, "HTTP_200")
        if mac.wait(timeout=5):
            raise ValueError("paired Mac fixture failed after the final ACK")
    print("PASS receive sizes, BUSY, concurrent /Ask and /Upload HTTP 503, "
          "two-file publication and HTTP 200 after final ACK", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", help="trusted USB bridge port")
    parser.add_argument("--mac", required=True, help="paired Mac SSH destination")
    parser.add_argument("--host-key-alias", help="existing known_hosts identity for the paired Mac")
    args = parser.parse_args()
    try:
        with tempfile.TemporaryDirectory(prefix="bridge-receive-gate-") as temporary:
            with BridgeConnection(open_port(args.port)) as bridge:
                verify(bridge, ssh_to_mac(args.mac, args.host_key_alias), Path(temporary))
        return 0
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as exc:
        print(f"FAIL {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
