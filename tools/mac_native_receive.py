"""Accept the exact native AirDrop test offer on the paired Mac and verify its Downloads file."""

import argparse
import hashlib
import json
import re
import select
import socket
import subprocess
import sys
import time
import zlib
from pathlib import Path

sys.path.insert(0, str(Path.home() / ".local/share/esp32-awdl-native"))
import native_airdrop_automation as gui
from native_airdrop_receiver import accept_button

FINDER = "com.apple.finder"
AIR_DROP = "/System/Library/CoreServices/Finder.app/Contents/Applications/AirDrop.app"


def windows():
    return gui.peek("window", "list", "--app", FINDER)["data"]["windows"]


def panels(items):
    return [w for w in items if w.get("is_on_screen") and w.get("window_id")
            and w.get("window_title") in ("AirDrop", "隔空投送")]


def checksum(path):
    digest = hashlib.sha256()
    size = crc = 0
    with path.open("rb") as stream:
        for data in iter(lambda: stream.read(1 << 16), b""):
            digest.update(data)
            crc = zlib.crc32(data, crc)
            size += len(data)
    return size, crc, digest.hexdigest()


def watch(args):
    name = args.name
    if (not re.fullmatch(r"bridge-[0-9a-f]{12}[^/\\\x00]*\.bin", name)
            or len(name.encode()) > 255):
        raise ValueError("invalid generated test basename")
    path = Path.home() / "Downloads" / name
    if path.exists() or path.is_symlink():
        raise FileExistsError(path)
    existing = windows()
    previous_ids = {item.get("window_id") for item in existing}
    created = None
    if not panels(existing):
        subprocess.run(["open", AIR_DROP], check=True, timeout=10)
    deadline = time.monotonic() + 20
    try:
        while True:
            visible = panels(windows())
            if len(visible) == 1:
                current = visible[0]["window_id"]
                if current not in previous_ids:
                    created = current
                break
            if len(visible) > 1 or time.monotonic() >= deadline:
                raise ValueError(f"expected a unique Finder AirDrop panel, found {len(visible)}")
            time.sleep(.25)
        print("MAC_READY", flush=True)
        deadline = time.monotonic() + 240
        accepted = False
        saw_offer = False
        allow_accept = not args.check_busy_address
        while time.monotonic() < deadline:
            if select.select([sys.stdin], [], [], 0)[0]:
                control = sys.stdin.readline().strip()
                if control in ("", "STOP"):
                    print("MAC_STOPPED", flush=True)
                    return
                if control == "ALLOW" and not allow_accept:
                    from mac_receive_gate import require_busy

                    for route in ("/Ask", "/Upload"):
                        require_busy(args.check_busy_address, socket.if_nametoindex("awdl0"), route)
                    allow_accept = True
                    print("MAC_BUSY_OK", flush=True)
            if allow_accept and not accepted:
                visible = windows()
                candidates = [w for w in visible if w.get("is_on_screen")
                              and w.get("window_id") and not w.get("window_title")]
                candidates += panels(visible)
                for candidate in candidates:
                    try:
                        snapshot = gui.peek("see", "--window-id", str(candidate["window_id"]),
                                            "--tree", "--no-screenshot", "--fresh")
                        button = accept_button(snapshot, args.sender, name)
                        if button is None:
                            continue
                        saw_offer = True
                        gui.peek("action", "AXPress", "--on", button, "--snapshot",
                                 snapshot["data"]["snapshot_id"], "--foreground")
                    except (RuntimeError, subprocess.TimeoutExpired):
                        continue
                    accepted = True
                    print("MAC_ACCEPTED", flush=True)
                    break
            if saw_offer and path.is_file() and not path.is_symlink() and path.stat().st_size == args.size:
                measured = checksum(path)
                if measured != (args.size, args.crc, args.sha):
                    raise ValueError(f"native destination content differs: {measured}")
                print("MAC_STORED " + json.dumps(dict(name=name, size=measured[0], crc32=measured[1],
                                                      sha256=measured[2])), flush=True)
                return
            time.sleep(.3)
        raise TimeoutError(f"native AirDrop reception timed out (accepted={accepted})")
    finally:
        if created is not None and any(w["window_id"] == created for w in panels(windows())):
            try:
                gui.peek("window", "close", "--app", FINDER, "--window-id", str(created))
            except RuntimeError:
                # AX can accept the close while its own verification times out.
                if any(w.get("window_id") == created for w in windows()):
                    raise


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("sender")
    parser.add_argument("name")
    parser.add_argument("size", type=int)
    parser.add_argument("crc", type=int)
    parser.add_argument("sha")
    parser.add_argument("--check-busy-address", help="bridge AWDL address for concurrent /Ask and /Upload checks")
    watch(parser.parse_args())
