#pragma once

#include "awdl_wire.hpp"

namespace bridge::awdl {

constexpr int64_t tu_us = 1024;
constexpr int64_t eaw_us = 64 * tu_us;
constexpr int64_t cycle_us = 16 * eaw_us;
constexpr int64_t guard_us = 3000;
constexpr int64_t tail_guard_5g_us = 12'000;
constexpr int64_t tail_guard_2g_us = 22'000;
constexpr int64_t drain_margin_5g_us = 6'000;
constexpr int64_t peer_lifetime_us = 8'000'000;
constexpr uint32_t local_metric = 80;

struct AllowedChannels {
    uint16_t band_2g{0x1fff};  // bits 0..12 -> channels 1..13
    uint16_t band_5g{0x01ff};  // bits 0..3 -> 36,40,44,48; bits 4..8 -> 149,153,157,161,165

    constexpr bool contains(uint8_t ch) const {
        if (ch >= 1 && ch <= 13) return (band_2g & (1u << (ch - 1))) != 0;
        if (ch >= 36 && ch <= 48 && (ch - 36) % 4 == 0) return (band_5g & (1u << ((ch - 36) / 4))) != 0;
        if (ch >= 149 && ch <= 165 && (ch - 149) % 4 == 0) return (band_5g & (1u << (4 + (ch - 149) / 4))) != 0;
        return false;
    }

    constexpr void disallow(uint8_t ch) {
        if (ch >= 1 && ch <= 13) band_2g &= static_cast<uint16_t>(~(1u << (ch - 1)));
        else if (ch >= 36 && ch <= 48 && (ch - 36) % 4 == 0)
            band_5g &= static_cast<uint16_t>(~(1u << ((ch - 36) / 4)));
        else if (ch >= 149 && ch <= 165 && (ch - 149) % 4 == 0)
            band_5g &= static_cast<uint16_t>(~(1u << (4 + (ch - 149) / 4)));
    }

    constexpr void limit_2g(uint8_t first, uint8_t count) {
        uint16_t mask = 0;
        for (uint8_t i = 0; i < count; ++i) {
            const uint8_t ch = static_cast<uint8_t>(first + i);
            if (ch >= 1 && ch <= 13) mask |= static_cast<uint16_t>(1u << (ch - 1));
        }
        band_2g &= mask;
    }
};

struct Timeline {
    int64_t origin_us{};
    uint16_t base_aw{};
    Clock at(int64_t now) const;
    size_t slot(int64_t now) const;
    bool multicast_slot(const Channels& advertised, int64_t now, AllowedChannels allowed = {}) const;
    bool can_send(const Channels& channels, int64_t now, uint8_t channel) const;
    size_t tx_limit(const Channels& channels, int64_t now, uint8_t channel, size_t max_depth) const;
};

struct SlotWindow {
    uint8_t channel{};
    bool can_send{};
    size_t tx_limit{};
};

struct Peer {
    Mac mac{};
    int64_t seen_us{}, clock_us{}, sequence_us{};
    int8_t rssi{};
    bool mif{};
    Version version{};
    std::optional<Election> election;
    Timeline clock{};
    Channels channels{};

    void observe(const Action& action, int64_t rx_us, int8_t signal);
    bool fresh_schedule(int64_t now) const;
};

const Peer* select_sync(const Mac& local, std::span<const Peer> peers, int64_t now);
uint8_t discovery_channel(int64_t elapsed_us);
Channels local_channels(const Timeline& clock, const Peer* sync, const Peer* destination,
                        int64_t now, bool fill_idle, AllowedChannels allowed = {});
SlotWindow radio_window(const Timeline& clock, const Channels& channels, const Peer* destination,
                        int64_t now, size_t max_depth, AllowedChannels allowed = {});

}  // namespace bridge::awdl
