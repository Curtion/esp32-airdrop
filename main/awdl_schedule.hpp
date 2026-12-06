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

struct Timeline {
    int64_t origin_us{};
    uint16_t base_aw{};
    Clock at(int64_t now) const;
    size_t slot(int64_t now) const;
    bool multicast_slot(const Channels& advertised, int64_t now) const;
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
                        int64_t now, bool fill_idle);
SlotWindow radio_window(const Timeline& clock, const Channels& channels, const Peer* destination,
                        int64_t now, size_t max_depth);

}  // namespace bridge::awdl
