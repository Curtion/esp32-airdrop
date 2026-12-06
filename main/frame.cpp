#include "frame.hpp"
#include <algorithm>
#include <cstring>
#ifdef ESP_PLATFORM
#include "esp_attr.h"
#define BRIDGE_IRAM IRAM_ATTR
#define BRIDGE_DRAM DRAM_ATTR
#else
#define BRIDGE_IRAM
#define BRIDGE_DRAM
#endif

namespace bridge {
namespace {

constexpr std::array<uint8_t, 4> magic{0x00, 0x41, 0x44, 0xff};

// Slice-by-4 IEEE 802.3 CRC-32 tables kept in DRAM for 1-cycle SRAM lookups on ESP32-C5.
BRIDGE_DRAM constexpr auto crc_tables = [] {
    std::array<std::array<uint32_t, 256>, 4> tables{};
    for (uint32_t index = 0; index < 256; ++index) {
        uint32_t value = index;
        for (int bit = 0; bit < 8; ++bit) {
            value = (value >> 1) ^ ((value & 1) ? 0xedb88320u : 0u);
        }
        tables[0][index] = value;
    }
    for (size_t t = 1; t < 4; ++t) {
        for (size_t index = 0; index < 256; ++index) {
            const uint32_t prev = tables[t - 1][index];
            tables[t][index] = (prev >> 8) ^ tables[0][prev & 0xffu];
        }
    }
    return tables;
}();

uint32_t frame_crc(std::span<const uint8_t> header, std::span<const uint8_t> payload) {
    return crc32(crc32(0, header.first(12)), payload);
}

void put32(uint8_t *out, uint32_t value) {
    for (size_t i = 0; i < 4; ++i) {
        out[i] = static_cast<uint8_t>(value >> (8 * i));
    }
}

}  // namespace

uint32_t BRIDGE_IRAM crc32(uint32_t previous, std::span<const uint8_t> bytes) {
    uint32_t state = ~previous;
    const uint8_t *p = bytes.data();
    size_t len = bytes.size();
#if defined(__BYTE_ORDER__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
    while (len && (reinterpret_cast<uintptr_t>(p) & 3u)) {
        state = (state >> 8) ^ crc_tables[0][(state ^ *p++) & 0xffu];
        --len;
    }
    while (len >= 4) {
        uint32_t word;
        std::memcpy(&word, p, sizeof(word));
        state ^= word;
        state = crc_tables[3][state & 0xffu] ^
                crc_tables[2][(state >> 8) & 0xffu] ^
                crc_tables[1][(state >> 16) & 0xffu] ^
                crc_tables[0][state >> 24];
        p += 4;
        len -= 4;
    }
#endif
    while (len--) {
        state = (state >> 8) ^ crc_tables[0][(state ^ *p++) & 0xffu];
    }
    return ~state;
}

namespace {

constexpr uint32_t gf2_matrix_times(const std::array<uint32_t, 32> &mat, uint32_t vec) {
    uint32_t sum = 0;
    for (size_t i = 0; vec != 0; ++i, vec >>= 1) {
        if (vec & 1u) sum ^= mat[i];
    }
    return sum;
}

constexpr void gf2_matrix_square(std::array<uint32_t, 32> &square, const std::array<uint32_t, 32> &mat) {
    for (size_t n = 0; n < 32; ++n) {
        square[n] = gf2_matrix_times(mat, mat[n]);
    }
}

constexpr std::array<uint32_t, 32> make_shift_matrix(size_t len) {
    std::array<uint32_t, 32> odd{}, even{};
    odd[0] = 0xedb88320u;
    for (size_t n = 1; n < 32; ++n) odd[n] = 1u << (n - 1);
    gf2_matrix_square(even, odd);
    gf2_matrix_square(odd, even);
    // Start at 1 byte (8 bits) and square for each bit of len.
    std::array<uint32_t, 32> result{};
    for (size_t n = 0; n < 32; ++n) result[n] = 1u << n;
    while (len) {
        gf2_matrix_square(even, odd);
        if (len & 1u) {
            std::array<uint32_t, 32> next{};
            for (size_t n = 0; n < 32; ++n) next[n] = gf2_matrix_times(even, result[n]);
            result = next;
        }
        len >>= 1;
        if (!len) break;
        gf2_matrix_square(odd, even);
        if (len & 1u) {
            std::array<uint32_t, 32> next{};
            for (size_t n = 0; n < 32; ++n) next[n] = gf2_matrix_times(odd, result[n]);
            result = next;
        }
        len >>= 1;
    }
    return result;
}

BRIDGE_DRAM constexpr auto shift_4096 = make_shift_matrix(max_payload);

}  // namespace

uint32_t crc32_combine(uint32_t crc1, uint32_t crc2, size_t len2) {
    if (len2 == 0) return crc1;
    if (len2 == max_payload) return gf2_matrix_times(shift_4096, crc1) ^ crc2;
    std::array<uint32_t, 32> odd{}, even{};
    odd[0] = 0xedb88320u;
    for (size_t n = 1; n < 32; ++n) odd[n] = 1u << (n - 1);
    gf2_matrix_square(even, odd);
    gf2_matrix_square(odd, even);
    while (len2) {
        gf2_matrix_square(even, odd);
        if (len2 & 1u) crc1 = gf2_matrix_times(even, crc1);
        len2 >>= 1;
        if (!len2) break;
        gf2_matrix_square(odd, even);
        if (len2 & 1u) crc1 = gf2_matrix_times(odd, crc1);
        len2 >>= 1;
    }
    return crc1 ^ crc2;
}

bool encode_header(Type type, uint32_t id, size_t payload_length, uint32_t payload_crc,
                   std::array<uint8_t, header_size> &header) {
    if (payload_length > max_payload) return false;
    std::memcpy(header.data(), magic.data(), magic.size());
    header[4] = static_cast<uint8_t>(type);
    header[5] = 0;
    header[6] = static_cast<uint8_t>(payload_length);
    header[7] = static_cast<uint8_t>(payload_length >> 8);
    put32(header.data() + 8, id);
    const uint32_t hdr_crc = crc32(0, std::span<const uint8_t>(header.data(), 12));
    put32(header.data() + 12, crc32_combine(hdr_crc, payload_crc, payload_length));
    return true;
}

size_t encode_frame(Frame frame, std::span<uint8_t> out) {
    const auto length = frame.payload.size();
    if (length > max_payload || out.size() < header_size + length) {
        return 0;
    }
    std::memcpy(out.data(), magic.data(), magic.size());
    out[4] = static_cast<uint8_t>(frame.type);
    out[5] = 0;
    out[6] = static_cast<uint8_t>(length);
    out[7] = static_cast<uint8_t>(length >> 8);
    put32(out.data() + 8, frame.id);
    put32(out.data() + 12, frame_crc(out, frame.payload));
    if (length) {
        std::memcpy(out.data() + header_size, frame.payload.data(), length);
    }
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
                const uint32_t hdr_crc = crc32(0, {header, 12});
                const uint32_t pay_crc = crc32(0, payload);
                if (crc32_combine(hdr_crc, pay_crc, length) != get32(header + 12)) {
                    ++begin_;
                    return DecodeResult::invalid;
                }
                frame = {static_cast<Type>(header[4]), get32(header + 8), payload, pay_crc};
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

std::span<uint8_t> FrameDecoder::prepare_append() {
    const size_t available = end_ - begin_;
    if (available == 0) {
        begin_ = 0;
        end_ = 0;
    } else if (begin_ > 0 && buffer_.size() - end_ < 2048) {
        std::memmove(buffer_.data(), buffer_.data() + begin_, available);
        begin_ = 0;
        end_ = available;
    }
    return std::span<uint8_t>(buffer_.data() + end_, buffer_.size() - end_);
}

void FrameDecoder::commit(size_t count) {
    end_ += std::min(count, buffer_.size() - end_);
}

DecodeResult FrameDecoder::next_buffered(Frame &frame) {
    std::span<const uint8_t> empty{};
    return next(empty, frame);
}

}  // namespace bridge
