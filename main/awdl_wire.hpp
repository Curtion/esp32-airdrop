#pragma once

#include <array>
#include <cstddef>
#include <cstdint>
#include <optional>
#include <span>

namespace bridge::awdl {

using Mac = std::array<uint8_t, 6>;
using Channels = std::array<uint8_t, 16>;

enum class ActionKind : uint8_t { psf = 0, mif = 3 };

struct Clock {
    uint16_t next_aw_tu;
    uint16_t aw_counter;
};

struct Election {
    Mac master_addr, sync_addr;
    uint32_t master_counter, height, master_metric, self_metric, self_counter;
    bool v2;
};

struct Version {
    uint8_t version, devclass;
};

struct Action {
    ActionKind kind;
    Mac source;
    std::optional<Clock> clock;
    std::optional<Channels> channels;
    std::optional<Election> election;
    std::optional<Version> version;
};

struct Advertisement {
    ActionKind kind;
    Mac source;
    Clock clock;
    Channels channels;
    Election election;
    uint32_t timestamp_us;
    uint16_t sequence;
    uint8_t channel;
    std::array<char, 2> country{'U', 'S'};
};

// Non-DFS 20 MHz IEEE 802.11 global operating class for channels safe for raw AWDL TX.
// Excludes DFS bands (52-64, 100-144) because ESP32-C5 lacks active radar clearance.
constexpr uint8_t channel_opclass(uint8_t channel) {
    if (channel >= 1 && channel <= 13) return 81;
    if (channel == 36 || channel == 40 || channel == 44 || channel == 48) return 115;
    if (channel == 149 || channel == 153 || channel == 157 || channel == 161 || channel == 165) return 125;
    return 0;
}

// Frame spans start at the 802.11 frame control field and exclude the FCS.
std::optional<Action> decode_action(std::span<const uint8_t> frame, const Mac &local);
size_t encode_action(const Advertisement &advertisement, std::span<uint8_t> out);
size_t encode_data(const Mac &destination, const Mac &source, std::span<const uint8_t> ipv6,
                   uint16_t sequence, uint16_t data_sequence, std::span<uint8_t> out);

// Invokes sink once per accepted IPv6 packet. The view is valid during the call.
using ReceiveIPv6 = void (*)(void *, const Mac &, const Mac &, std::span<const uint8_t>);
size_t decode_data(std::span<const uint8_t> frame, const Mac &local, ReceiveIPv6 sink, void *context);

}  // namespace bridge::awdl
