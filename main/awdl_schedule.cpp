#include "awdl_schedule.hpp"

namespace bridge::awdl {
namespace {

bool fresh(int64_t now, int64_t stamp, int64_t age) {
    return stamp > 0 && now >= stamp && now - stamp < age;
}

}  // namespace

Clock Timeline::at(int64_t now) const {
    const auto tus = (now - origin_us) / tu_us;
    return {static_cast<uint16_t>(64 - tus % 64), static_cast<uint16_t>(base_aw + tus / 16)};
}

size_t Timeline::slot(int64_t now) const {
    return at(now).aw_counter / 4 % 16;
}

bool Timeline::multicast_slot(const Channels& advertised, int64_t now, AllowedChannels allowed) const {
    const auto i = slot(now);
    if (!allowed.contains(advertised[i])) return false;
    return i == 0 || i == 10 || (!allowed.contains(advertised[0]) && !allowed.contains(advertised[10]));
}

bool Timeline::can_send(const Channels& channels, int64_t now, uint8_t channel) const {
    if (now < origin_us || channel == 0) return false;
    const size_t index = slot(now);
    const int64_t phase = (now - origin_us) % eaw_us;
    const int64_t tail_guard = channel <= 14 ? tail_guard_2g_us : tail_guard_5g_us;
    return channels[index] == channel &&
           (channels[(index + 15) % 16] == channel || phase >= guard_us) &&
           (channels[(index + 1) % 16] == channel || phase < eaw_us - tail_guard);
}

size_t Timeline::tx_limit(const Channels& channels, int64_t now, uint8_t channel, size_t max_depth) const {
    if (!max_depth || !can_send(channels, now, channel)) return 0;
    if (channel <= 14) return 1;
    const size_t index = slot(now);
    const int64_t phase = (now - origin_us) % eaw_us;
    if (channels[(index + 1) % 16] != channel && phase >= eaw_us - (tail_guard_5g_us + drain_margin_5g_us)) {
        return 1;
    }
    return max_depth;
}

void Peer::observe(const Action& action, int64_t rx_us, int8_t signal) {
    mac = action.source;
    seen_us = rx_us;
    rssi = signal;
    mif |= action.kind == ActionKind::mif;
    if (action.version) version = *action.version;
    if (action.election && (action.election->v2 || !election || !election->v2)) {
        election = action.election;
    }
    if (action.clock && action.clock->next_aw_tu <= 64) {
        clock_us = rx_us;
        clock.origin_us = rx_us - (64 - action.clock->next_aw_tu) * tu_us;
        clock.base_aw = action.clock->aw_counter & 0xfffc;
    }
    if (action.channels) {
        sequence_us = rx_us;
        channels = *action.channels;
    }
}

bool Peer::fresh_schedule(int64_t now) const {
    return fresh(now, clock_us, 10 * cycle_us) && fresh(now, sequence_us, 10 * cycle_us);
}

const Peer* select_sync(const Mac& local, std::span<const Peer> peers, int64_t now) {
    const Peer* best = nullptr;
    uint32_t counter = 0, metric = local_metric, height = 0;
    Mac address = local;
    for (const auto& peer : peers) {
        if (!fresh(now, peer.seen_us, peer_lifetime_us) || !peer.fresh_schedule(now) ||
            !peer.election || !peer.mif || !peer.version.version || !peer.version.devclass) continue;
        const auto& e = *peer.election;
        if (e.master_addr == local || e.sync_addr == local || e.height >= 10 ||
            e.master_addr == Mac{} || (e.master_addr[0] & 1)) continue;
        if (e.master_counter != counter ? e.master_counter < counter :
            e.master_metric != metric ? e.master_metric < metric :
            e.height != height ? e.height > height : peer.mac <= address) continue;
        best = &peer;
        counter = e.master_counter;
        metric = e.master_metric;
        height = e.height;
        address = peer.mac;
    }
    return best;
}

uint8_t discovery_channel(int64_t elapsed_us) {
    constexpr std::array<uint8_t, 3> channels{44, 149, 6};
    return channels[(elapsed_us / cycle_us) % channels.size()];
}

Channels local_channels(const Timeline& clock, const Peer* sync, const Peer* destination,
                        int64_t now, bool fill_idle, AllowedChannels allowed) {
    uint8_t fallback = sync ? uint8_t{44} : discovery_channel(now - clock.origin_us);
    if (!allowed.contains(fallback)) {
        fallback = allowed.contains(44) ? uint8_t{44} : (allowed.contains(6) ? uint8_t{6} : uint8_t{0});
    }
    Channels channels;
    if (sync) channels = sync->channels;
    else channels.fill(fallback);
    if (destination && destination->fresh_schedule(now)) {
        const size_t shift = (destination->clock.slot(now) + 16 - clock.slot(now)) % 16;
        for (size_t i = 0; i < channels.size(); ++i) {
            const auto ch = destination->channels[(i + shift) % 16];
            if (allowed.contains(ch)) channels[i] = ch;
        }
    }
    for (auto& ch : channels) {
        if (ch == 0 && fill_idle) ch = fallback;
        if (!allowed.contains(ch)) ch = 0;
    }
    return channels;
}

SlotWindow radio_window(const Timeline& clock, const Channels& channels, const Peer* destination,
                        int64_t now, size_t max_depth, AllowedChannels allowed) {
    if (destination && destination->fresh_schedule(now)) {
        const uint8_t ch = destination->channels[destination->clock.slot(now)];
        if (allowed.contains(ch)) {
            return {ch, destination->clock.can_send(destination->channels, now, ch),
                    destination->clock.tx_limit(destination->channels, now, ch, max_depth)};
        }
    }
    const uint8_t ch = channels[clock.slot(now)];
    if (!allowed.contains(ch)) return {0, false, 0};
    return {ch, clock.can_send(channels, now, ch), clock.tx_limit(channels, now, ch, max_depth)};
}

}  // namespace bridge::awdl
