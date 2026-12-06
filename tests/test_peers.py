import unittest

from tools.bridge_protocol import Peer, decode_peers


class PeerListTests(unittest.TestCase):
    def test_snapshot_preserves_mac_signed_signal_flags_and_utf8_name(self):
        payload = bytes.fromhex("02 123456789abc c9 03 06 e6a1a5e68ea5 5e1122334455 b0 01 00")
        self.assertEqual(decode_peers(payload), (
            Peer(bytes.fromhex("123456789abc"), -55, 3, "桥接"),
            Peer(bytes.fromhex("5e1122334455"), -80, 1, ""),
        ))
        self.assertEqual(decode_peers(bytes([0])), ())
        for invalid in (b"", bytes([17]), payload[:-1], payload+b"x",
                        bytes.fromhex("01 123456789abc c9 03 01 ff")):
            with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                decode_peers(invalid)


    def test_cli_labels_both_airdrop_services_and_displays_unicode_names(self):
        from tools.bridge_cli import describe_peers
        from tools.bridge_protocol import Peer

        view = describe_peers((Peer(bytes.fromhex("021122334455"), -42, 3, "我的 Mac"),))
        for text in ("02:11:22:33:44:55", "-42 dBm", "LEGACY_AIRDROP", "PREPAIR", "我的 Mac"):
            self.assertIn(text, view)
