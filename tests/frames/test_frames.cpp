#include "frame.hpp"
#include <algorithm>
#include <array>
#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>

using namespace bridge;

constexpr std::array<uint8_t, 20> ping{
    0x00, 0x41, 0x44, 0xff, 0x05, 0x00, 0x04, 0x00,
    0x44, 0x33, 0x22, 0x11, 0x3e, 0x55, 0xcb, 0xce, 0x00, 0xab, 0xcd, 0xff,
};

void encodes_ping_with_little_endian_header_and_ieee_crc() {
    std::array<uint8_t, 20> output{};
    auto payload = std::span(ping).subspan(16);
    assert(encode_frame({Type::ping, 0x11223344, payload}, output) == ping.size());
    assert(output == ping);
}

void recovers_a_split_ping_inside_corrupt_frames() {
    // The invalid-length header overlaps the following bad-CRC frame's magic.
    // A valid ping is embedded in that frame's payload.
    std::array<uint8_t, 49> stream{0x45, 0x53, 0x50, 0, 0x41, 0x44, 0xff, 3, 0, 1, 0x10};
    auto outer = std::span(stream).subspan(13);
    std::copy_n(ping.begin(), 16, outer.begin());
    outer[6] = 20;
    std::copy(ping.begin(), ping.end(), outer.begin() + 16);

    FrameDecoder decoder;
    Frame frame{};
    unsigned rejected = 0;
    unsigned received = 0;
    for (const uint8_t &byte : stream) {
        std::span<const uint8_t> input(&byte, 1);
        DecodeResult result;
        while ((result = decoder.next(input, frame)) != DecodeResult::need_input) {
            if (result == DecodeResult::invalid) {
                ++rejected;
                continue;
            }
            assert(frame.type == Type::ping && frame.id == 0x11223344);
            assert(std::ranges::equal(frame.payload, std::span(ping).subspan(16)));
            ++received;
        }
    }
    assert(rejected == 2 && received == 1);
}

void verifies_slice4_crc_combine_and_direct_decode() {
    std::array<uint8_t, max_payload + 16> raw{};
    for (size_t i = 0; i < raw.size(); ++i) raw[i] = static_cast<uint8_t>((i * 73u + 19u) & 0xffu);
    const std::span<const uint8_t> full(raw.data(), max_payload);
    // Unaligned slices must produce the exact same IEEE CRC-32 as contiguous bytes.
    for (size_t offset = 0; offset < 4; ++offset) {
        for (size_t len : {size_t{0}, size_t{1}, size_t{3}, size_t{4}, size_t{15}, size_t{37}, size_t{257}}) {
            uint32_t expected = 0;
            for (size_t i = 0; i < len; ++i) {
                expected = crc32(expected, std::span<const uint8_t>(raw.data() + offset + i, 1));
            }
            assert(crc32(0, std::span<const uint8_t>(raw.data() + offset, len)) == expected);
        }
    }
    // crc32_combine covers both arbitrary lengths and the 4096-byte fast path.
    const uint32_t crc_full = crc32(0, full);
    for (size_t split : {size_t{0}, size_t{1}, size_t{13}, size_t{1023}, size_t{4080}, max_payload}) {
        const uint32_t c1 = crc32(0, full.first(split));
        const uint32_t c2 = crc32(0, full.subspan(split));
        assert(crc32_combine(c1, c2, full.size() - split) == crc_full);
    }
    const std::span<const uint8_t> prefix(raw.data() + 1, 13);
    const uint32_t combined_4096 = crc32_combine(crc32(0, prefix), crc_full, max_payload);
    assert(combined_4096 == crc32(crc32(0, prefix), full));

    // encode_header must match encode_frame identically and round-trip via direct-fill decode.
    std::array<uint8_t, max_frame> encoded{};
    assert(encode_frame({Type::recv_data, 0x80000007u, full}, encoded) == max_frame);
    std::array<uint8_t, header_size> hdr{};
    assert(encode_header(Type::recv_data, 0x80000007u, full.size(), crc_full, hdr));
    assert(std::ranges::equal(hdr, std::span(encoded).first(header_size)));

    FrameDecoder decoder;
    Frame frame{};
    size_t pos = 0;
    while (pos < encoded.size()) {
        auto dst = decoder.prepare_append();
        const size_t step = std::min<size_t>({dst.size(), size_t{500}, encoded.size() - pos});
        std::copy_n(encoded.data() + pos, step, dst.data());
        decoder.commit(step);
        pos += step;
        const auto res = decoder.next_buffered(frame);
        if (pos < encoded.size()) {
            assert(res == DecodeResult::need_input);
        } else {
            assert(res == DecodeResult::frame);
            assert(frame.type == Type::recv_data && frame.id == 0x80000007u);
            assert(frame.payload_crc == crc_full);
            assert(std::ranges::equal(frame.payload, full));
        }
    }
}

int main() {
    encodes_ping_with_little_endian_header_and_ieee_crc();
    recovers_a_split_ping_inside_corrupt_frames();
    verifies_slice4_crc_combine_and_direct_decode();
}
