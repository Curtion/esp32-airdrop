"""Interactive v2 bridge client. Run python -m tools.bridge_cli [probe | shell]."""

import argparse
import sys
import threading
from pathlib import Path

from .bridge_protocol import Log, LogLevel, Type, decode_peers
from .bridge_receive import Receiver
from .bridge_send import Sender
from .bridge_session import CommandError, TRUSTED_SERIAL, connect, probe_bridges

COMMANDS = ("Commands: info, ping, log OFF|ERROR|WARN|INFO|DEBUG, stats, peers, refresh [names], "
            "accept ID, reject ID, send MAC FILE, cancel, quit")


def describe(caps):
    return (f"{caps.name}  firmware={caps.firmware}  v{caps.version}  "
            f"awdl={caps.mac.hex(':')}  session={'active' if caps.active else 'idle'}  "
            f"max_payload={caps.max_payload}  max_file_size={caps.max_file_size}")


def describe_stats(stats):
    temp = ("unavailable" if stats.die_temp_c_x10 == -32768
            else f"{stats.die_temp_c_x10 / 10:.1f} C")
    return (f"uptime_ms={stats.uptime_ms}  die_temp={temp}\n"
            f"free_internal_heap={stats.free_internal_heap}  min_internal_heap={stats.min_internal_heap}"
            f"  free_psram={stats.free_psram} (bytes)\n"
            f"awdl_channel={stats.awdl_channel}  awdl_synced={stats.awdl_synced}"
            f"  peer_count={stats.peer_count}  active_transfer={stats.active_transfer}\n"
            f"ucast_ok={stats.ucast_ok}  ucast_fail={stats.ucast_fail}"
            f"  log_dropped={stats.log_dropped}  usb_crc_errors={stats.usb_crc_errors}")


def describe_peers(peers):
    if not peers:
        return "No visible Apple devices"
    lines = []
    for peer in peers:
        name = "".join(c if c.isprintable() else "?" for c in peer.name) or "(unnamed)"
        services = [label for mask, label in ((1, "LEGACY_AIRDROP"), (2, "PREPAIR"))
                    if peer.flags & mask]
        lines.append(f"{peer.mac.hex(':')}  {peer.rssi} dBm  {'+'.join(services)}  {name}")
    return "\n".join(lines)


def describe_log(log):
    return f"[{log.uptime_ms} ms] {log.level.name} {log.module.name}  {log.text}"


def display_events(bridge, stop, receiver, sender=None):
    while not stop.is_set():
        try:
            frame = bridge.next_event(timeout=.1)
            receiver.handle(frame)
            if sender is not None:
                sender.handle(frame)
        except TimeoutError:
            continue
        except (OSError, CommandError, ValueError) as exc:
            receiver.close()
            if sender is not None:
                sender.close()
            print(f"USB events: {exc}", file=sys.stderr, flush=True)
            return
        if frame.type == Type.PEER_LIST:
            try:
                print(describe_peers(decode_peers(frame.payload)), flush=True)
            except ValueError as exc:
                print(f"Invalid PEER_LIST: {exc}", file=sys.stderr, flush=True)
        elif frame.type == Type.LOG:
            try:
                print(describe_log(Log.decode(frame.payload)), flush=True)
            except ValueError as exc:
                print(f"Invalid LOG: {exc}", file=sys.stderr, flush=True)


def read_commands(bridge, sender):
    print(COMMANDS)
    while True:
        try:
            line = input("bridge> ").strip()
        except (EOFError, KeyboardInterrupt):
            print()
            return
        parts = line.split(maxsplit=2)
        if len(parts) == 3 and parts[0].lower() == "send":
            mac, path = parts[1:]
            if len(path) >= 2 and path[0] == path[-1] and path[0] in ("'", '"'):
                path = path[1:-1]
            try:
                ident = sender.start(path, bytes.fromhex(mac.replace(":", "")))
                print(f"Sending {path}  id={ident:#x}")
            except (OSError, ValueError, CommandError) as exc:
                print(exc, file=sys.stderr)
            continue
        words = line.lower().split()
        if words in (["quit"], ["exit"]):
            return
        if len(words) == 2 and words[0] in ("accept", "reject"):
            try:
                bridge.reply_receive_ask(int(words[1], 0), accept=words[0] == "accept")
            except (ValueError, ConnectionAbortedError) as exc:
                print(exc, file=sys.stderr)
        elif words == ["cancel"]:
            sender.cancel()
        elif words == ["info"]:
            print(describe(bridge.probe()))
        elif words == ["ping"]:
            print(f"PONG {bridge.ping()}")
        elif words == ["peers"]:
            print(describe_peers(bridge.peers))
        elif words in (["refresh"], ["refresh", "names"]):
            try:
                bridge.refresh_peers(force_names=len(words) == 2)
            except CommandError as exc:
                print(exc, file=sys.stderr)
        elif words == ["stats"]:
            print(describe_stats(bridge.get_stats()))
        elif len(words) == 2 and words[0] == "log" and words[1].upper() in LogLevel.__members__:
            level = LogLevel[words[1].upper()]
            bridge.set_log_level(level)
            print(f"USB log level {level.name}")
        elif words:
            print(COMMANDS)


def shell(port, serial_numbers, output, *, auto_accept=False):
    with connect(port, serial_numbers=serial_numbers) as bridge:
        print(describe(bridge.open_session()))
        print(f"Receiving files into {output.absolute()}")
        def report(message):
            print(message, flush=True)

        with Receiver(bridge, output, report, auto_accept=auto_accept) as receiver, Sender(bridge, report) as sender:
            stop = threading.Event()
            events = threading.Thread(target=display_events, args=(bridge, stop, receiver, sender), name="bridge-events")
            events.start()
            try:
                read_commands(bridge, sender)
            finally:
                stop.set()
                try:
                    sender.close()
                    bridge.goodbye()
                finally:
                    events.join()


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", nargs="?", default="shell", choices=["probe", "shell"])
    parser.add_argument("--port", help="restrict the operation to this trusted port")
    parser.add_argument("--output", type=Path, default=Path("received"),
                        help="directory for received files (default: ./received)")
    parser.add_argument("--serial", action="append", help="trusted USB serial number (repeatable)")
    parser.add_argument("--auto-accept", action="store_true", help="automatically accept incoming receive requests")
    args = parser.parse_args(argv)
    serial_numbers = args.serial or [TRUSTED_SERIAL]
    try:
        if args.action == "shell":
            shell(args.port, serial_numbers, args.output, auto_accept=args.auto_accept)
        else:
            if args.port:
                with connect(args.port, serial_numbers=serial_numbers) as bridge:
                    print(f"{args.port}  {describe(bridge.probe())}")
            else:
                results = probe_bridges(serial_numbers=serial_numbers)
                if not results:
                    print("No trusted bridge answered HELLO(PROBE).", file=sys.stderr)
                    return 1
                for port, caps in sorted(results.items()):
                    print(f"{port}  {describe(caps)}")
        return 0
    except (OSError, ValueError, CommandError) as exc:
        print(str(exc), file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
