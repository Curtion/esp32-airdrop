#pragma once

#include <array>
#include <cstddef>
#include <cstdint>
#include <span>
#include <string_view>

namespace bridge::mdns::wire {

// The DNS-SD instance is the lowercase AWDL MAC. /Discover supplies the display name.
struct Service {
    Service(const std::array<uint8_t, 6>& mac, const std::array<uint8_t, 16>& address);
    std::array<char, 33> instance{};
    std::array<char, 19> hostname{};
    std::array<uint8_t, 16> address;
};

// Returns zero if the complete packet does not fit.
size_t announce(const Service& service, std::span<uint8_t> output);

size_t browse(std::span<uint8_t> output);
size_t resolve(std::string_view instance_label, uint8_t service_flag, std::span<uint8_t> output);

struct Reply {
    size_t size{};
    bool unicast{};
};

enum class Kind { ptr, srv, txt };
struct Observation {
    Kind kind;
    uint8_t flags; // 1 = legacy, 2 = prepair
    std::string_view instance; // raw DNS-SD instance label, valid during callback
    uint32_t ttl;
    uint16_t port{};
    std::string_view name{};
    bool airdrop{};
};

using RecordSink = void (*)(void*, const Observation&);
bool read_response(std::span<const uint8_t> packet, RecordSink sink, void* context);

// direct means the packet was addressed to our link-local IPv6 address.
Reply answer(const Service& service, std::span<const uint8_t> query, uint16_t source_port,
             bool direct, std::span<uint8_t> output);

}  // namespace bridge::mdns::wire
