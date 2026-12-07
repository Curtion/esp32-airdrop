#include "awdl_schedule.hpp"

#include <cstdlib>

using namespace bridge::awdl;

// Two neighbors announce the same root. Prefer the shorter path, then MAC
// order for equal paths. A neighbor synchronizing through us would form a loop.
int main() {
    const Mac local{2, 0, 0, 0, 0, 1};
    const Mac root{2, 0, 0, 0, 0, 9};
    std::array<Peer, 3> peers{};
    for (size_t i = 0; i < peers.size(); ++i) {
        auto& peer = peers[i];
        peer.mac = {2, 0, 0, 0, 0, static_cast<uint8_t>(i + 2)};
        peer.seen_us = peer.clock_us = peer.sequence_us = 900'000;
        peer.mif = true;
        peer.version = {0x32, 1};
        peer.election = Election{root, root, 12, 1, 90, 80, 0, true};
        peer.channels.fill(44);
    }
    if (select_sync(local, peers, 1'000'000) != &peers[2]) return EXIT_FAILURE;
    peers[2].election->sync_addr = local;
    peers[1].election->height = 2;
    if (select_sync(local, peers, 1'000'000) != &peers[0]) return EXIT_FAILURE;
    peers[1].election->master_counter++;
    if (select_sync(local, peers, 1'000'000) != &peers[1]) return EXIT_FAILURE;
    if (select_sync(local, peers, 15'000'000) != nullptr) return EXIT_FAILURE;

    Timeline clock{800'000, 0xfffc};
    if (clock.at(865'536).aw_counter != 0 || clock.slot(865'536) != 0) return EXIT_FAILURE;
    if (clock.at(865'536).next_aw_tu != 64) return EXIT_FAILURE;
    auto& master = peers[0];
    master.channels.fill(44);
    master.channels[15] = 149;
    master.channels[1] = 0;
    const auto filled = local_channels(clock, &master, nullptr, 865'536, true);
    if (filled[1] != 44 || filled[15] != 149) return EXIT_FAILURE;
    if (local_channels(clock, &master, nullptr, 865'536, false)[1] != 0) return EXIT_FAILURE;
    if (clock.can_send(filled, 865'536 + 2'999, 44)) return EXIT_FAILURE;
    if (!clock.can_send(filled, 865'536 + 3'000, 44)) return EXIT_FAILURE;
    if (clock.can_send(filled, 865'536 - 1, 149)) return EXIT_FAILURE;

    // OWL multicast rendezvous are slots 0 and 10 of the 16-EAW cycle.
    // The receiver may be absent during the unicast idle-slot fill channel.
    for (unsigned slot = 0; slot < 16; ++slot) {
        const auto middle = 865'536 + slot * eaw_us + eaw_us / 2;
        if (clock.multicast_slot(master.channels, middle) != (slot == 0 || slot == 10))
            return EXIT_FAILURE;
    }
    master.channels[0] = 0;
    if (clock.multicast_slot(master.channels, 865'536 + eaw_us / 2)) return EXIT_FAILURE;
    master.channels[10] = 0;
    // A custom sequence with neither rendezvous uses a real announced window.
    if (!clock.multicast_slot(master.channels, 865'536 + 2 * eaw_us + eaw_us / 2))
        return EXIT_FAILURE;
    if (discovery_channel(0) != 44 || discovery_channel(1'048'576) != 149 ||
        discovery_channel(2'097'152) != 6 || discovery_channel(3'145'728) != 44) return EXIT_FAILURE;

    // A local root seeks a rendezvous even without an elected clock source.
    Timeline own{800'000, 0};
    const auto now = own.origin_us + cycle_us + guard_us;
    if (local_channels(own, nullptr, nullptr, now, true)[own.slot(now)] != 149)
        return EXIT_FAILURE;
    Peer destination{};
    destination.clock = {now - guard_us, 4};
    destination.clock_us = destination.sequence_us = now;
    destination.channels[1] = 6;
    if (local_channels(own, nullptr, &destination, now, true)[own.slot(now)] != 6)
        return EXIT_FAILURE;

    // Non-social non-DFS channels (e.g. phone associated to ch 48 / 36 / 153 / 1..13) are followed,
    // while DFS channels (52-64, 100-144) and out-of-range channels remain excluded.
    Peer phone{};
    phone.clock = Timeline{1'000'000, 0};
    phone.clock_us = phone.sequence_us = phone.clock.origin_us;
    phone.channels = {48, 0, 149, 36, 40, 153, 52, 100, 6, 1, 149, 13, 157, 161, 165, 144};
    const auto idle_ch = local_channels(phone.clock, &phone, nullptr, phone.clock.origin_us, true);
    if (idle_ch[0] != 48 || idle_ch[1] != 44 || idle_ch[3] != 36 || idle_ch[4] != 40 ||
        idle_ch[5] != 153 || idle_ch[6] != 0 || idle_ch[7] != 0 || idle_ch[9] != 1 ||
        idle_ch[11] != 13 || idle_ch[12] != 157 || idle_ch[13] != 161 || idle_ch[14] != 165 ||
        idle_ch[15] != 0)
        return EXIT_FAILURE;
    if (!phone.clock.multicast_slot(phone.channels, phone.clock.origin_us + eaw_us / 2))
        return EXIT_FAILURE;
    // Active transfer schedule with ch 48 on slots 6,7,14,15 uses full 5 GHz pipeline depth.
    phone.channels = {149, 149, 149, 149, 149, 149, 48, 48, 6, 149, 149, 149, 149, 149, 48, 48};
    const auto active_ch = local_channels(phone.clock, &phone, &phone, phone.clock.origin_us, true);
    if (active_ch[6] != 48 || active_ch[7] != 48 || active_ch[14] != 48 || active_ch[15] != 48)
        return EXIT_FAILURE;
    const auto sl6 = radio_window(phone.clock, active_ch, &phone, phone.clock.origin_us + 6 * eaw_us + guard_us, 8);
    if (sl6.channel != 48 || !sl6.can_send || sl6.tx_limit != 8) return EXIT_FAILURE;
    // DFS channel in destination falls back to sync schedule instead of tuning to DFS.
    phone.channels[6] = 52;
    const Channels sync_44{44, 44, 44, 44, 44, 44, 44, 44, 6, 44, 149, 44, 44, 44, 44, 44};
    const auto dfs_slot = radio_window(phone.clock, sync_44, &phone, phone.clock.origin_us + 6 * eaw_us + guard_us, 8);
    if (dfs_slot.channel != 44 || !dfs_slot.can_send) return EXIT_FAILURE;

    // Country 2.4 GHz bounds and runtime channel disallowing filter schedules and discovery fallback.
    AllowedChannels us{};
    us.limit_2g(1, 11);
    if (!us.contains(11) || us.contains(12) || us.contains(13) || us.social_mask() != all_social_channels)
        return EXIT_FAILURE;
    AllowedChannels ch14_check{};
    ch14_check.limit_2g(1, 14);
    if (!ch14_check.contains(13) || ch14_check.contains(14)) return EXIT_FAILURE;
    AllowedChannels wrap_check{};
    wrap_check.limit_2g(250, 10);
    if (wrap_check.contains(1) || wrap_check.contains(6) || !wrap_check.contains(44)) return EXIT_FAILURE;
    phone.channels.fill(0);
    phone.channels[0] = 11;
    phone.channels[1] = 13;
    const auto us_ch = local_channels(phone.clock, &phone, nullptr, phone.clock.origin_us, false, us);
    if (us_ch[0] != 11 || us_ch[1] != 0) return EXIT_FAILURE;

    AllowedChannels no149{};
    no149.disallow(149);
    if (no149.contains(149) || no149.social_mask() != (social_channel_6 | social_channel_44))
        return EXIT_FAILURE;
    // When discovery_channel(now - origin) would pick 149, fallback degrades to 44.
    if (local_channels(own, nullptr, nullptr, now, true, no149)[own.slot(now)] != 44)
        return EXIT_FAILURE;
    // Disallowing 44 (and 6) degrades fallback cleanly to 6 then 0 and updates social_mask.
    no149.disallow(44);
    if (no149.contains(44) || no149.social_mask() != social_channel_6) return EXIT_FAILURE;
    if (local_channels(own, nullptr, nullptr, now, true, no149)[own.slot(now)] != 6)
        return EXIT_FAILURE;
    no149.disallow(6);
    if (no149.contains(6) || no149.social_mask() != 0) return EXIT_FAILURE;
    if (local_channels(own, nullptr, nullptr, now, true, no149)[own.slot(now)] != 0)
        return EXIT_FAILURE;
    phone.channels.fill(149);
    if (phone.clock.multicast_slot(phone.channels, phone.clock.origin_us + eaw_us / 2, no149))
        return EXIT_FAILURE;
    const auto blocked = radio_window(phone.clock, phone.channels, &phone, phone.clock.origin_us + guard_us, 8, no149);
    if (blocked.channel != 0 || blocked.can_send || blocked.tx_limit != 0) return EXIT_FAILURE;
}
