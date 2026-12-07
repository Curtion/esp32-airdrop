#pragma once

#include "frame.hpp"
#include "bplist.hpp"

#include <array>
#include <optional>
#include <cstdint>

namespace bridge {

constexpr size_t receive_ask_names_offset = 16;
// Each one-byte wire length replaces its name's local NUL terminator.
constexpr size_t max_receive_ask = receive_ask_names_offset +
    bplist::AskMetadata{}.sender_name.size() + bplist::AskMetadata{}.primary_name.size();
static_assert(bplist::AskMetadata{}.sender_name.size() == 80 + 1 &&
              bplist::AskMetadata{}.primary_name.size() == 255 + 1, "RECV_ASK v2 name field limits");

size_t receive_ask(const std::array<uint8_t, 16>& peer, const bplist::AskMetadata& meta,
                   std::span<uint8_t, max_receive_ask> payload);
std::optional<bool> ask_decision(std::span<const uint8_t> payload);

std::array<uint8_t, 24> receive_begin(const std::array<uint8_t, 16>& peer, uint16_t files,
                                      uint64_t content_length, uint64_t expected_size);

struct ArchiveDigest {
    void append(std::span<const uint8_t> bytes);
    void append_precomputed(size_t count, uint32_t chunk_crc);
    std::array<uint8_t, 12> summary() const;
    std::optional<Status> ack_status(std::span<const uint8_t> ack) const;
private:
    uint64_t count_{};
    uint32_t checksum_{};
};

}  // namespace bridge
