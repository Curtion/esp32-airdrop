import unittest
from dataclasses import replace
from unittest.mock import Mock, patch

from tools.bridge_protocol import Stats
from tools.check_health import check_board_health, settled_idle


IDLE = Stats(60000, 81792, 15872, 8_000_000, 512, 44, 1, 1, 0, 1, 0, 0, 0)


class BoardHealthTests(unittest.TestCase):
    def test_rejects_missing_temperature_and_exhausted_internal_reserve(self):
        check_board_health(IDLE)
        for change in (dict(die_temp_c_x10=-32768), dict(die_temp_c_x10=801),
                       dict(min_internal_heap=8192)):
            with self.subTest(change=change), self.assertRaises(ValueError):
                check_board_health(replace(IDLE, **change))

    @patch("tools.check_health.time.sleep")
    def test_waits_for_stable_idle_after_teardown_against_warmed_baseline(self, _sleep):
        bridge = Mock()
        bridge.get_stats.side_effect = [replace(IDLE, free_internal_heap=n)
                                        for n in (68000, 68000, 68000, 78000, 78512, 78032)]
        snapshot = settled_idle(bridge, "repeat", reference=IDLE)
        self.assertEqual(snapshot.free_internal_heap, 78032)
        self.assertEqual(bridge.get_stats.call_count, 6)
