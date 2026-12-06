"""Windows-side helpers for bridge acceptance against a paired Mac."""
from contextlib import contextmanager
import ipaddress
import json
from pathlib import Path
import shlex
import subprocess
import threading


def link_local(mac):
    eui64 = bytes([mac[0] ^ 2]) + mac[1:3] + b"\xff\xfe" + mac[3:]
    return ipaddress.IPv6Address(b"\xfe\x80" + bytes(6) + eui64)


def ssh_to_mac(destination, host_key_alias):
    command = ["ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
               "-o", "StrictHostKeyChecking=yes"]
    if host_key_alias:
        command += ["-o", f"HostKeyAlias={host_key_alias}"]
    return [*command, "--", destination]


def run_on_mac(destination, host_key_alias, script, *args, timeout):
    command = ssh_to_mac(destination, host_key_alias)
    remote = shlex.join(["python3", "-", *map(str, args)])
    source = Path(__file__).with_name(script).read_bytes()
    subprocess.run([*command, remote], input=source, timeout=timeout, check=True)


# Send the fixture and its imports first, keeping stdin open for phase barriers.
_INTERACTIVE = """
import json, runpy, sys, tempfile
from pathlib import Path
with tempfile.TemporaryDirectory(prefix='bridge-fixture-') as directory:
    for name, source in json.loads(input()).items():
        Path(directory, name).write_text(source, encoding='utf-8')
    sys.path.insert(0, directory)
    entry = sys.argv.pop(1)
    runpy.run_path(str(Path(directory, entry)), run_name='__main__')
"""


@contextmanager
def interactive_mac_fixture(ssh, entry, *args, imports=(), timeout):
    """Run a local Python fixture on the paired Mac with a bounded two-way pipe."""
    sources = {name: Path(__file__).with_name(name).read_text(encoding="utf-8")
               for name in (entry, *imports)}
    remote = shlex.join(["python3", "-u", "-c", _INTERACTIVE, entry, *map(str, args)])
    with subprocess.Popen([*ssh, remote], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                          encoding="utf-8") as process:
        watchdog = threading.Timer(timeout, process.kill)
        watchdog.start()
        try:
            print(json.dumps(sources), file=process.stdin, flush=True)
            yield process
        finally:
            watchdog.cancel()
            if process.poll() is None:
                process.kill()
