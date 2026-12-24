import queue
import struct
import threading
import unittest
from types import SimpleNamespace
from unittest.mock import patch

from tools.bridge_protocol import Frame, FrameDecoder, encode


PING = bytes.fromhex("004144ff0500040001000000b6908b2978563412")
HEALTH = bytes.fromhex("78563412 00100000 00080000 00004000 85ff 2c01 0702 0000"
                       " 03000000 04000000 05000000 06000000")


class WireProtocolTests(unittest.TestCase):
    def test_receive_ask_decodes_bounded_utf8_and_exact_little_endian_fields(self):
        from tools.bridge_protocol import ReceiveAsk

        prefix = bytes.fromhex("021122334455 0200 7856341201000000")
        names = bytes.fromhex("03 e6a1a5 05 612e747874")
        self.assertEqual(ReceiveAsk.decode(prefix + names),
                         ReceiveAsk(bytes.fromhex("021122334455"), 2, 0x112345678, "桥", "a.txt"))
        longest = prefix + b"\x50" + b"s" * 80 + b"\xff" + b"f" * 255
        self.assertEqual(ReceiveAsk.decode(longest).primary_name, "f" * 255)
        self.assertEqual(ReceiveAsk.decode(prefix + b"\0\0").sender_name, "")
        for invalid in (prefix[:-1], prefix, prefix + b"\0", prefix + b"\0\x01\xff",
                        prefix + b"\x51" + b"s" * 81 + b"\0", prefix + names[:-1], prefix + names + b"x"):
            with self.subTest(payload=invalid), self.assertRaises(ValueError):
                ReceiveAsk.decode(invalid)

    def test_log_event_requires_a_bounded_plain_utf8_message(self):
        from tools.bridge_protocol import Log, LogLevel, LogModule

        wire = bytes.fromhex("0305 78563412 0300 e6a1a5")
        self.assertEqual(Log.decode(wire), Log(LogLevel.INFO, LogModule.USB, 0x12345678, "桥"))
        prefix = wire[:6]
        for malformed in (wire[:-1], wire + b"x", b"\0" + wire[1:], b"\x05" + wire[1:],
                          b"\x03\x06" + wire[2:], prefix + b"\x01\x01" + b"x" * 257,
                          prefix + b"\x01\x00\xff", prefix + b"\x02\x00x\n",
                          prefix + b"\x05\x00\x1b[31m"):
            with self.subTest(malformed=malformed), self.assertRaises(ValueError):
                Log.decode(malformed)

    def test_health_snapshot_decodes_signed_temperature_and_all_40_bytes(self):
        from tools.bridge_protocol import Stats

        self.assertEqual(Stats.decode(HEALTH),
                         Stats(0x12345678, 4096, 2048, 4194304, -123, 44, 1, 7, 2, 3, 4, 5, 6))
        with self.assertRaises(ValueError):
            Stats.decode(HEALTH[:-1])
        with self.assertRaises(ValueError):
            Stats.decode(HEALTH + b"\0")

    def test_ping_wire_vector_spans_reads_after_rom_text(self):
        frame = Frame(5, 1, bytes.fromhex("78563412"))
        self.assertEqual(encode(frame), PING)
        parser = FrameDecoder()
        self.assertEqual(parser.feed(b"ESP-ROM\r\n" + PING[:2]), [])
        self.assertEqual(parser.feed(PING[2:15]), [])
        self.assertEqual(parser.feed(PING[15:] + PING), [frame, frame])


    def test_invalid_length_and_bad_crc_recover_embedded_frame(self):
        invalid_length = bytes.fromhex("004144ff0100ffff0000000000000000")
        bad_crc = bytes.fromhex("004144ff090014000000000000000000")
        parser = FrameDecoder()
        result = parser.feed(invalid_length + bad_crc + PING)
        self.assertEqual(result, [Frame(5, 1, bytes.fromhex("78563412"))])
        self.assertEqual(parser.crc_errors, 2)


    def test_hello_ack_reads_little_endian_limits_mac_and_utf8_lengths(self):
        from tools.bridge_protocol import Capabilities
        fields = bytes.fromhex("03010010000000400000000012bda3dc62a6")
        payload = fields + b"\x050.1.0\x06" + "桥接".encode()
        caps = Capabilities.decode(payload)
        self.assertEqual(caps.version, 3)
        for version in (1, 2, 4):
            with self.assertRaisesRegex(ValueError, f"version {version}.*expected 3.*Update both.*host.*firmware"):
                Capabilities.decode(bytes([version]) + payload[1:])
        self.assertEqual((caps.active, caps.max_payload, caps.max_file_size),
                         (True, 4096, 1 << 30))
        self.assertEqual((caps.mac.hex(":"), caps.firmware, caps.name),
                         ("12:bd:a3:dc:62:a6", "0.1.0", "桥接"))
        with self.assertRaises(ValueError):
            Capabilities.decode(payload[:-1])



class MemoryCdc:
    """In-memory peer at the OS serial boundary, with deterministic v3 replies."""

    version = 3

    def __init__(self):
        self.responses = queue.Queue()
        self.ping_received = threading.Event()
        self.active = False
        self.closed = False

    def read(self, _size):
        try:
            return self.responses.get(timeout=.02)
        except queue.Empty:
            return b""

    def write(self, data):
        kind, flags, size, req_id = struct.unpack_from("<BBHI", data, 4)
        payload = bytes(data[16:])
        if flags != 0 or len(payload) != size:
            raise ValueError("invalid host frame")
        if kind == 2:
            if payload[0] != self.version:
                self.responses.put(encode(Frame(7, req_id, b"\x02\0")))
                return len(data)
            if payload[1] == 1:
                self.active = True
            fields = bytes([self.version, int(self.active)]) + bytes.fromhex("0010000000400000000012bda3dc62a6")
            response = encode(Frame(3, req_id, fields + b"\x031.0\x02C5"))
            if payload[1] == 1:
                response += encode(Frame(17, 0, b"\0"))
            self.responses.put(response)
        elif kind == 4:
            self.active = False
        elif kind == 5:
            if self.active:
                self.responses.put(encode(Frame(6, req_id, payload)))
            else:
                self.responses.put(encode(Frame(7, req_id, b"\x04\0")))
            self.ping_received.set()
        elif kind == 8:
            if not self.active:
                status = 4
            elif len(payload) != 1 or payload[0] > 4:
                status = 3
            else:
                status = 0
                self.log_level = payload[0]
            self.responses.put(encode(Frame(7, req_id, bytes([status, 0]))))
        elif kind == 10 and not payload:
            self.responses.put(encode(Frame(11, req_id, HEALTH)))
        return len(data)

    def close(self):
        self.closed = True


class SessionTests(unittest.TestCase):
    def test_version_rejection_after_open_prompts_for_both_updates(self):
        from tools.bridge_protocol import ProtocolVersionError, Status, Type
        from tools.bridge_session import BridgeConnection

        class RejectPing(MemoryCdc):
            def write(self, data):
                if data[4] != Type.PING:
                    return super().write(data)
                req_id = struct.unpack_from("<I", data, 8)[0]
                self.responses.put(encode(Frame(Type.CMD_ACK, req_id, bytes([Status.UNSUPPORTED_VERSION, 0]))))
                return len(data)

        with BridgeConnection(RejectPing()) as bridge:
            bridge.open_session(keepalive=False)
            with self.assertRaisesRegex(ProtocolVersionError, "Update both.*host.*firmware"):
                bridge.ping(1)

    def test_a_legacy_ready_reports_the_required_protocol_version(self):
        from tools.bridge_session import BridgeConnection

        port = MemoryCdc()
        with BridgeConnection(port) as bridge:
            port.responses.put(encode(Frame(1, 0, b"\x02\x01")))
            with self.assertRaisesRegex(ValueError, "version 2.*expected 3.*Update both.*host.*firmware"):
                bridge.next_event()

    def test_change_log_level_and_read_health_over_the_session(self):
        from tools.bridge_session import BridgeConnection, CommandError
        from tools.bridge_protocol import LogLevel

        port = MemoryCdc()
        with BridgeConnection(port) as bridge:
            with self.assertRaises(CommandError) as rejected:
                bridge.set_log_level(LogLevel.DEBUG)
            self.assertEqual(rejected.exception.status, 4)
            bridge.open_session()
            for level in LogLevel:
                bridge.set_log_level(level)
                self.assertEqual(port.log_level, level.value)
            self.assertEqual(bridge.get_stats().free_psram, 4194304)

    def test_probe_open_and_goodbye_follow_wire_session(self):
        from tools.bridge_session import BridgeConnection, CommandError

        port = MemoryCdc()
        with BridgeConnection(port) as bridge:
            self.assertFalse(bridge.probe().active)
            self.assertTrue(bridge.open_session().active)
            self.assertEqual(bridge.next_event(timeout=.3), Frame(17, 0, b"\0"))
            self.assertTrue(bridge.probe().active)
            self.assertEqual(bridge.ping(0xAABBCCDD), 0xAABBCCDD)
            bridge.goodbye()
            with self.assertRaises(CommandError) as failure:
                bridge.ping()
            self.assertEqual(failure.exception.status, 4)
        self.assertTrue(port.closed)


    def test_idle_foreground_keeps_session_alive_and_reports_lost_session(self):
        from tools.bridge_session import BridgeConnection, CommandError

        port = MemoryCdc()
        with BridgeConnection(port, heartbeat_interval=.03) as bridge:
            bridge.open_session()
            bridge.next_event()
            self.assertTrue(port.ping_received.wait(.5))
            port.active = False
            with self.assertRaises(CommandError) as loss:
                bridge.next_event(timeout=.5)
            self.assertEqual(loss.exception.status, 4)



class DiscoveryTests(unittest.TestCase):
    def test_probing_an_old_bridge_reports_the_version_mismatch(self):
        from tools.bridge_session import TRUSTED_SERIAL, probe_bridges

        class LegacyCdc(MemoryCdc):
            version = 2

            def open(self):
                pass

        port = SimpleNamespace(device="COM9", vid=0x303a, pid=0x1001, serial_number=TRUSTED_SERIAL)
        with patch("serial.tools.list_ports.comports", return_value=[port]), \
             patch("serial.Serial", return_value=LegacyCdc()), \
             self.assertRaisesRegex(ValueError, "unsupported protocol version.*expected 3.*Update both.*host.*firmware"):
            probe_bridges()

    def test_only_allowed_usb_serials_are_opened_in_parallel_with_lines_deasserted(self):
        from tools.bridge_session import TRUSTED_SERIAL, probe_bridges

        def descriptor(device, usb_serial, vid=0x303a, pid=0x1001):
            return SimpleNamespace(device=device, vid=vid, pid=pid, serial_number=usb_serial)

        ports = [descriptor("COM9", TRUSTED_SERIAL), descriptor("COM10", "OTHER"),
                 descriptor("COM3", TRUSTED_SERIAL), descriptor("COM11", TRUSTED_SERIAL, 1)]
        opened = []
        both_open = threading.Barrier(2)

        class Cdc(MemoryCdc):
            def open(self):
                opened.append((self.port, self.dtr, self.rts))
                if self.port not in {"COM9", "COM10"}:
                    raise AssertionError("opened an untrusted port")
                if len(allowed) == 2:
                    both_open.wait(timeout=1)

        with patch("serial.tools.list_ports.comports", return_value=ports), \
             patch("serial.Serial", side_effect=Cdc):
            allowed = [TRUSTED_SERIAL]
            self.assertEqual(set(probe_bridges()), {"COM9"})
            allowed.append("OTHER")
            self.assertEqual(set(probe_bridges(serial_numbers=allowed)), {"COM9", "COM10"})
        self.assertCountEqual(opened, [("COM9", False, False), ("COM9", False, False),
                                       ("COM10", False, False)])



class CliTests(unittest.TestCase):
    def test_shell_and_probe_tell_users_to_update_both_ends_without_retrying_v2(self):
        import contextlib
        import io
        from tools.bridge_cli import main

        descriptor = SimpleNamespace(device="COM9", vid=0x303a, pid=0x1001,
                                     serial_number="10:BD:A3:DC:62:FC")
        for command in ("probe", "shell"):
            port = MemoryCdc()
            port.version = 2
            port.open = lambda: None
            error = io.StringIO()
            with self.subTest(command=command), patch("serial.tools.list_ports.comports", return_value=[descriptor]), \
                 patch("serial.Serial", return_value=port), patch.object(port, "write", wraps=port.write) as write, \
                 patch("builtins.input", side_effect=AssertionError("unexpected interactive shell")), \
                 contextlib.redirect_stderr(error):
                self.assertEqual(main([command, "--port", "COM9"]), 1)
                self.assertRegex(error.getvalue(), "expected 3.*Update both.*host.*firmware")
                write.assert_called_once()
                self.assertEqual(write.call_args.args[0][16], 3)
                self.assertFalse(port.active)
                self.assertTrue(port.closed)

    def test_shell_reports_the_ask_and_sends_the_selected_decision(self):
        import contextlib
        import io
        from tools.bridge_cli import main

        descriptor = SimpleNamespace(device="COM9", vid=0x303a, pid=0x1001,
                                     serial_number="10:BD:A3:DC:62:FC")
        ask = Frame(0x25, 0x80000003, bytes.fromhex("021122334455 0200 0700000000000000") +
                    b"\x03Mac\x07one.txt")
        for command, options, expected in (("reject", [], 0), ("accept", [], 1),
                                           (None, ["--auto-accept"], 1)):
            with self.subTest(command=command, options=options):
                displayed = threading.Event()
                replied = threading.Event()
                replies = []

                class Port(MemoryCdc):
                    def open(self):
                        pass

                    def write(self, data):
                        if data[4] == 0x26:
                            replies.extend(FrameDecoder().feed(data))
                            replied.set()
                        return super().write(data)

                class Output(io.StringIO):
                    def write(self, value):
                        if "one.txt" in value:
                            displayed.set()
                        return super().write(value)

                port = Port()

                def commands():
                    port.responses.put(encode(ask))
                    self.assertTrue(displayed.wait(1), "pending request was not displayed")
                    if command:
                        self.assertFalse(replied.is_set())
                        yield "ping"
                        yield f"{command} 0x80000003"
                    self.assertTrue(replied.wait(1))
                    yield "quit"

                output = Output()
                with patch("serial.tools.list_ports.comports", return_value=[descriptor]), \
                     patch("serial.Serial", return_value=port), \
                     patch("builtins.input", side_effect=commands()), contextlib.redirect_stdout(output):
                    self.assertEqual(main(["shell", "--port", "COM9", *options]), 0)
                self.assertEqual(replies, [Frame(0x26, ask.id, bytes([expected]))])
                self.assertIn("Mac", output.getvalue())

    def test_shell_displays_live_log_while_waiting_for_input_and_formats_health(self):
        import contextlib
        import io
        from tools.bridge_cli import main

        port = MemoryCdc()
        port.open = lambda: None
        descriptor = SimpleNamespace(device="COM9", vid=0x303a, pid=0x1001,
                                     serial_number="10:BD:A3:DC:62:FC")
        displayed = threading.Event()

        class Output(io.StringIO):
            def write(self, text):
                if "桥" in text:
                    displayed.set()
                return super().write(text)

        def commands():
            yield "log DEBUG"
            self.assertEqual(port.log_level, 4)
            port.responses.put(encode(Frame(9, 0, bytes.fromhex("0405 78563412 0300 e6a1a5"))))
            self.assertTrue(displayed.wait(1), "LOG was not printed while input was pending")
            yield "stats"
            yield "quit"

        output = Output()
        with patch("serial.tools.list_ports.comports", return_value=[descriptor]), \
             patch("serial.Serial", return_value=port), \
             patch("builtins.input", side_effect=commands()), contextlib.redirect_stdout(output):
            self.assertEqual(main(["shell", "--port", "COM9"]), 0)
        for field in ("DEBUG", "USB", "305419896", "桥", "-12.3", "free_psram=4194304",
                      "usb_crc_errors=6", "log_dropped=5"):
            self.assertIn(field, output.getvalue())

    def test_shell_prints_capabilities_echo_and_releases_session_on_quit(self):
        import contextlib
        import io
        from tools.bridge_cli import main

        port = MemoryCdc()
        descriptor = SimpleNamespace(device="COM9", vid=0x303a, pid=0x1001,
                                     serial_number="10:BD:A3:DC:62:FC")
        port.open = lambda: None
        output = io.StringIO()
        with patch("serial.tools.list_ports.comports", return_value=[descriptor]), \
             patch("serial.Serial", return_value=port), \
             patch("builtins.input", side_effect=["ping", "quit"]), \
             contextlib.redirect_stdout(output):
            self.assertEqual(main(["shell", "--port", "COM9"]), 0)
        self.assertIn("C5", output.getvalue())
        self.assertIn("PONG", output.getvalue())
        self.assertFalse(port.active)
        self.assertTrue(port.closed)

class PeerSessionTests(unittest.TestCase):
    def test_refresh_waits_for_ack_and_delivers_the_latest_full_snapshot(self):
        from tools.bridge_session import BridgeConnection
        from tools.bridge_protocol import Type

        class DiscoveryCdc(MemoryCdc):
            requests = []

            def write(self, data):
                if data[4] != 0x10:
                    return super().write(data)
                self.requests.append(data[16:])
                req_id = struct.unpack_from("<I", data, 8)[0]
                self.responses.put(encode(Frame(7, req_id, bytes([0, 0]))) +
                                   encode(Frame(17, 0, bytes.fromhex("01 021122334455 d8 02 03 e6a1a5"))))
                return len(data)

        with BridgeConnection(DiscoveryCdc()) as bridge:
            bridge.open_session()
            self.assertEqual(bridge.next_event().type, Type.PEER_LIST)
            for force in (False, True):
                bridge.refresh_peers(force_names=force)
                self.assertEqual(bridge.next_event().type, Type.PEER_LIST)
                peer, = bridge.peers
                self.assertEqual((peer.name, peer.rssi, peer.flags), ("桥", -40, 2))
        self.assertEqual(DiscoveryCdc.requests, [b"\x00", b"\x01"])
