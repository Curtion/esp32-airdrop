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

int main() {
    encodes_ping_with_little_endian_header_and_ieee_crc();
    recovers_a_split_ping_inside_corrupt_frames();
}
