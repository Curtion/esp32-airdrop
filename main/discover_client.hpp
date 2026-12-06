#pragma once

#include <array>
#include <cstdint>

namespace bridge::discover_client {

struct Result {
    std::array<uint8_t, 6> mac{};
    std::array<char, 256> name{}; // Empty on lookup failure.
};

// Serialize these operations in task context. One result is pending until
// poll consumes it or cancel discards it. Port is in host byte order.
bool start(const std::array<uint8_t, 6>& mac, const std::array<uint8_t, 16>& address, uint16_t port);
bool poll(Result& result);
void cancel();

}  // namespace bridge::discover_client
