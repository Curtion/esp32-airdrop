#include "frame.hpp"
#include <algorithm>
#include <cstring>
#ifdef ESP_PLATFORM
#include "esp_rom_crc.h"
#endif

namespace bridge {
namespace {

constexpr std::array<uint8_t, 4> magic{0x00, 0x41, 0x44, 0xff};

#ifndef ESP_PLATFORM
constexpr auto crc_table = [] {
    std::array<uint32_t, 256> table{};
    for (uint32_t index = 0; index < table.size(); ++index) {
        uint32_t value = index;
        for (int bit = 0; bit < 8; ++bit) {
            value = (value >> 1) ^ ((value & 1) ? 0xedb88320u : 0u);
        }
        table[index] = value;
    }
    return table;
}();

uint32_t update_crc(uint32_t state, std::span<const uint8_t> bytes) {
    for (auto byte : bytes) {
        state = (state >> 8) ^ crc_table[(state ^ byte) & 0xff];
    }
    return state;
}

#endif

uint32_t frame_crc(std::span<const uint8_t> header, std::span<const uint8_t> payload) {
    return crc32(crc32(0, header.first(12)), payload);
}

void put32(uint8_t *out, uint32_t value) {
    for (size_t i = 0; i < 4; ++i) {
        out[i] = static_cast<uint8_t>(value >> (8 * i));
    }
}

}  // namespace

uint32_t crc32(uint32_t previous, std::span<const uint8_t> bytes) {
#ifdef ESP_PLATFORM
    return esp_rom_crc32_le(previous, bytes.data(), bytes.size());
#else
    return ~update_crc(~previous, bytes);
#endif
}

size_t encode_frame(Frame frame, std::span<uint8_t> out) {
    const auto length = frame.payload.size();
    if (length > max_payload || out.size() < header_size + length) {
        return 0;
    }
    std::copy(magic.begin(), magic.end(), out.begin());
    out[4] = static_cast<uint8_t>(frame.type);
    out[5] = 0;
    out[6] = static_cast<uint8_t>(length);
    out[7] = static_cast<uint8_t>(length >> 8);
    put32(out.data() + 8, frame.id);
    put32(out.data() + 12, frame_crc(out, frame.payload));
    std::copy(frame.payload.begin(), frame.payload.end(), out.begin() + header_size);
    return header_size + length;
}

DecodeResult FrameDecoder::next(std::span<const uint8_t> &input, Frame &frame) {
    for (;;) {
        const uint8_t *header = buffer_.data() + begin_;
        const size_t available = end_ - begin_;
        if (available >= magic.size() && std::memcmp(header, magic.data(), magic.size()) != 0) {
            ++begin_;
            continue;
        }
        if (available >= header_size) {
            const size_t length = header[6] | (header[7] << 8);
            if (length > max_payload) {
                ++begin_;
                return DecodeResult::invalid;
            }
            if (available >= header_size + length) {
                std::span<const uint8_t> payload(header + header_size, length);
                auto get32 = [](const uint8_t *bytes) {
                    uint32_t value = 0;
                    for (size_t i = 0; i < 4; ++i) {
                        value |= static_cast<uint32_t>(bytes[i]) << (8 * i);
                    }
                    return value;
                };
                if (frame_crc({header, header_size}, payload) != get32(header + 12)) {
                    ++begin_;
                    return DecodeResult::invalid;
                }
                frame = {static_cast<Type>(header[4]), get32(header + 8), payload};
                begin_ += header_size + length;
                return DecodeResult::frame;
            }
        }
        if (input.empty()) {
            return DecodeResult::need_input;
        }
        if (end_ == buffer_.size() || available == 0) {
            if (available > 0) {
                std::memmove(buffer_.data(), header, available);
            }
            begin_ = 0;
            end_ = available;
        }
        const size_t count = std::min(input.size(), buffer_.size() - end_);
        std::memcpy(buffer_.data() + end_, input.data(), count);
        end_ += count;
        input = input.subspan(count);
    }
}

}  // namespace bridge
