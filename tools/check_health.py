"""Health acceptance thresholds and idle-heap checks for the ESP32-C5 bridge."""

import time
from collections import deque

from .bridge_cli import describe_stats


def check_board_health(stats):
    if not (12 * 1024 <= stats.min_internal_heap <= stats.free_internal_heap and stats.free_psram > 0):
        raise ValueError(f"internal heap reserve or PSRAM exhausted: {describe_stats(stats)}")
    if not 100 <= stats.die_temp_c_x10 <= 800:
        raise ValueError(f"temperature outside the C5 sensor's 10..80 C range: {describe_stats(stats)}")


def check_transfer_health(before, after):
    check_board_health(before)
    check_board_health(after)
    if (before.active_transfer or after.active_transfer or after.uptime_ms <= before.uptime_ms
            or after.min_internal_heap > before.min_internal_heap
            or after.usb_crc_errors != before.usb_crc_errors or after.log_dropped != before.log_dropped):
        raise ValueError(f"transfer health changed: {describe_stats(before)} -> {describe_stats(after)}")


def settled_idle(bridge, label, *, reference=None):
    """Compare only idle samples from the same completed workload and radio state."""
    floor = 64 * 1024
    if reference is not None:
        floor = max(floor, reference.free_internal_heap - 8 * 1024)
    samples = deque(maxlen=3)
    deadline = time.monotonic() + 30
    while True:
        stats = bridge.get_stats()
        check_board_health(stats)
        matched = (reference is None or (stats.peer_count, stats.awdl_synced)
                   == (reference.peer_count, reference.awdl_synced))
        if not stats.active_transfer and matched:
            samples.append(stats.free_internal_heap)
            if len(samples) == 3 and min(samples) >= floor and max(samples) - min(samples) <= 1024:
                print(f"{label} stable internal heap={list(samples)} floor={floor} "
                      f"reference={reference.free_internal_heap if reference else 'warm-up'} "
                      f"{describe_stats(stats)}", flush=True)
                return stats
        else:
            samples.clear()
        if time.monotonic() >= deadline:
            raise ValueError(f"{label} idle heap did not settle: floor={floor} samples={list(samples)} "
                             f"reference={reference} latest={describe_stats(stats)}")
        time.sleep(1)
