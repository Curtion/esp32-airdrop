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
}
