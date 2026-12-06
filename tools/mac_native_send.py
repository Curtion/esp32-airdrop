"""Send freshly generated test files using the paired Mac's native AirDrop picker."""

import hashlib
import json
import os
import plistlib
import subprocess
import sys
import tempfile
import time
import zlib
from pathlib import Path

# This is the installed GUI-only lab helper documented in docs/testing-env.md.
sys.path.insert(0, str(Path.home() / ".local/share/esp32-awdl-native"))
import native_airdrop_automation as gui

SWIFT = """
import AppKit
import Foundation

let args = Array(CommandLine.arguments.dropFirst())
let result = URL(fileURLWithPath: args[0])
let files = args.dropFirst().map { URL(fileURLWithPath: $0) }

final class Delegate: NSObject, NSApplicationDelegate, NSSharingServiceDelegate {
    var service: NSSharingService?
    func finish(_ status: String) {
        try? Data(status.utf8).write(to: result, options: .atomic)
        NSApplication.shared.terminate(nil)
    }
    func applicationDidFinishLaunching(_ notification: Notification) {
        DispatchQueue.main.async { [self] in
            guard let sharing = NSSharingService(named: .sendViaAirDrop),
                  sharing.canPerform(withItems: files) else { finish("unavailable"); return }
            service = sharing
            sharing.delegate = self
            DispatchQueue.main.asyncAfter(deadline: .now() + 305) { self.finish("timeout") }
            NSApplication.shared.activate(ignoringOtherApps: true)
            sharing.perform(withItems: files)
        }
    }
    func sharingService(_ sharingService: NSSharingService, didShareItems items: [Any]) {
        finish("sent")
    }
    func sharingService(_ sharingService: NSSharingService, didFailToShareItems items: [Any], error: Error) {
        finish(error.localizedDescription)
    }
}
let app = NSApplication.shared
let delegate = Delegate()
app.setActivationPolicy(.regular)
app.delegate = delegate
app.run()
"""


def make_app(work, bundle_id):
    bundle = work / "Bridge AirDrop Test.app"
    executable = bundle / "Contents/MacOS/bridge-send"
    executable.parent.mkdir(parents=True)
    src = work / "test.swift"
    src.write_text(SWIFT, encoding="utf-8")
    subprocess.run(["swiftc", str(src), "-o", str(executable)], check=True, timeout=90)
    info = dict(CFBundleIdentifier=bundle_id, CFBundleExecutable=executable.name,
                CFBundleName="Bridge AirDrop Test", CFBundlePackageType="APPL", CFBundleVersion="1",
                CFBundleShortVersionString="1.0", NSHighResolutionCapable=True)
    (bundle / "Contents/Info.plist").write_bytes(plistlib.dumps(info))
    subprocess.run(["codesign", "--force", "--sign", "-", str(bundle)], check=True, timeout=20)
    return bundle


def picker(bundle_id, target, result):
    end = time.monotonic() + 300
    clicked = False
    while time.monotonic() < end:
        if result.exists():
            status = result.read_text(encoding="utf-8")
            if clicked and status == "sent":
                print("NATIVE_SENT", flush=True)
                return
            raise RuntimeError(f"native AirDrop completed with {status!r}, selected={clicked}")
        try:
            snap = gui.peek("see", "--app", bundle_id, "--tree", "--no-screenshot", "--fresh")
            if not clicked and gui.recipient(snap, target):
                gui.click_recipient(snap, target)
                clicked = True
                print("NATIVE_SELECTED", flush=True)
            elif clicked:
                button = gui.completion_button(snap, target)
                if button:
                    gui.peek("action", "AXPress", "--on", button,
                             "--snapshot", snap["data"]["snapshot_id"], "--foreground")
        except (RuntimeError, subprocess.TimeoutExpired):
            pass  # The window can disappear between an AX snapshot and its action.
        time.sleep(.5)
    raise TimeoutError(f"native AirDrop did not complete (selected={clicked})")


def send(target, sizes):
    tag = os.urandom(5).hex()
    bundle_id = "local.bridge.airdrop.test-" + tag
    with tempfile.TemporaryDirectory(prefix="bridge-send-") as directory:
        work = Path(directory)
        files, manifest = [], []
        for idx, size in enumerate(sizes):
            path = work / f"bridge-{tag} 测试 {idx + 1}.bin"
            data = os.urandom(size)
            path.write_bytes(data)
            files.append(path)
            manifest.append(dict(name=path.name, size=size, crc32=zlib.crc32(data),
                                 sha256=hashlib.sha256(data).hexdigest()))
        print("NATIVE_INPUT " + json.dumps(manifest), flush=True)
        bundle = make_app(work, bundle_id)
        result = work / "result"
        subprocess.run(["open", "-n", "-a", str(bundle), "--args", str(result), *map(str, files)], check=True)
        try:
            picker(bundle_id, target, result)
        finally:
            running = gui.peek("app", "list")["data"]["apps"]
            if any(app.get("bundle_id") == bundle_id for app in running):
                gui.peek("app", "quit", "--app", bundle_id)


if __name__ == "__main__":
    send(sys.argv[1], [int(value) for value in sys.argv[2:]])
