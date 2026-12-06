#pragma once

#include <cstddef>
#include <cstdint>
#include <span>
#include <string_view>

namespace bridge::bplist {

// Extract a root dictionary's string as NUL-terminated UTF-8. A short output
// buffer receives a whole-code-point prefix. Malformed strings are rejected.
bool read_string(std::span<const uint8_t> plist, std::string_view key, std::span<char> out);

constexpr size_t max_ask_bytes = 64 * 1024;
struct AskMetadata {
    uint16_t expected_files{};
    uint64_t expected_size{};
};

// Unknown or incomplete /Ask metadata yields two zero fields.
AskMetadata read_ask(std::span<const uint8_t> plist);

}  // namespace bridge::bplist
