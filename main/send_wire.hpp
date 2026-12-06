#pragma once

#include <array>
#include <cstdint>
#include <optional>
#include <span>
#include <string_view>

namespace bridge::send_wire {

struct Start {
    std::array<uint8_t, 6> mac{};
    uint16_t port{};
    uint32_t file_size{};
    std::array<char, 256> filename{};
};

std::optional<Start> decode_start(std::span<const uint8_t> payload);
std::array<uint8_t, 16> credit(uint64_t allow_offset, uint64_t consumed_bytes);

// Encoders return the byte count or zero if the input or destination is invalid.
size_t ask(const Start& start, std::string_view sender_name, std::string_view sender_id,
           std::string_view uuid, std::span<uint8_t> out);
size_t cpio_prefix(const Start& start, std::span<uint8_t> out);
size_t cpio_suffix(const Start& start, std::span<uint8_t> out);

// One complete HTTP chunk containing a stored DVZip block. Blocks may contain
// 1..65536 CPIO bytes. An output buffer of plain.size() + 16 is sufficient.
size_t stored_chunk(std::span<const uint8_t> plain, std::span<uint8_t> out);

}  // namespace bridge::send_wire
