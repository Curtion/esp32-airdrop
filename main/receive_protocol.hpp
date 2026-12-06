#pragma once

#include "frame.hpp"

#include <array>
#include <optional>
#include <cstdint>

namespace bridge {

std::array<uint8_t, 24> receive_begin(const std::array<uint8_t, 16>& peer, uint16_t files,
                                      uint64_t content_length, uint64_t expected_size);

struct ArchiveDigest {
    void append(std::span<const uint8_t> bytes);
    void append_precomputed(size_t count, uint32_t chunk_crc);
    std::array<uint8_t, 12> summary() const;
    std::optional<Status> ack_status(Type request, std::span<const uint8_t> ack) const;
private:
    uint64_t count_{};
    uint32_t checksum_{};
};

}  // namespace bridge
