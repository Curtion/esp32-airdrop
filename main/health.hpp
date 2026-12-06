#pragma once

#include <array>
#include <cstdint>

namespace bridge::health {

struct RadioStats {
    uint8_t channel;
    bool synced;
    uint32_t ucast_ok;
    uint32_t ucast_fail;
};

enum class TransferActivity : uint8_t { idle, receiving, sending };

// Register once at startup. The USB task calls the reader only on GET_STATS.
void set_radio_stats_reader(RadioStats (*reader)());
void set_peer_count(uint8_t count);
// Discovery publishes this gauge when the transfer owner changes activity.
void set_active_transfer(TransferActivity activity);

void init();
std::array<uint8_t, 40> snapshot(uint32_t uptime_ms, uint32_t log_dropped,
                                 uint32_t usb_crc_errors);

}  // namespace bridge::health
