#include "receive_protocol.hpp"

#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>

using namespace bridge;

int main() {
    const std::array<uint8_t,16> peer{0xfe,0x80,0,0,0,0,0,0,0x5c,0xe3,0x91,0xff,0xfe,0xe4,0x4e,0x37};
    const std::array<uint8_t,24> expected{
        0x5e,0xe3,0x91,0xe4,0x4e,0x37,0x02,0x00,
        0,0,0,0,0,0,0,0, 0x01,0x02,0x03,0x04,0,0,0,0};
    assert(receive_begin(peer, 2, 0, 0x04030201) == expected);

    ArchiveDigest archive;
    const uint8_t part1[]{'1','2','3','4'};
    const uint8_t part2[]{'5','6','7','8','9'};
    archive.append(part1);
    archive.append(part2);
    const std::array<uint8_t,12> end{9,0,0,0,0,0,0,0,0x26,0x39,0xf4,0xcb};
    assert(archive.summary() == end);
    ArchiveDigest precomputed;
    precomputed.append_precomputed(sizeof(part1), crc32(0, part1));
    precomputed.append_precomputed(sizeof(part2), crc32(0, part2));
    assert(precomputed.summary() == end);
    std::array<uint8_t,8> ack{0,0,2,0,0x26,0x39,0xf4,0xcb};
    assert(archive.ack_status(Type::recv_end, ack) == Status::ok);
    ack[0] = 1;
    assert(!archive.ack_status(Type::recv_end, ack)); // A probe ACK never commits the archive.
    ack[0] = 0;
    ack[4] = 0;
    assert(archive.ack_status(Type::recv_end, ack) == Status::crc_error);
    ack[1] = 9;
    assert(archive.ack_status(Type::recv_end, ack) == Status::storage_error);

    // A probe acknowledges the current data prefix. A final ACK cannot answer it.
    ack = {1,8,0,0,0x26,0x39,0xf4,0xcb};
    assert(archive.ack_status(Type::recv_probe, ack) == Status::incomplete);
    ack[4] = 0;
    assert(archive.ack_status(Type::recv_probe, ack) == Status::crc_error);
    ack = {1,0,2,0,0x26,0x39,0xf4,0xcb};
    assert(archive.ack_status(Type::recv_probe, ack) == Status::ok);
    assert(!archive.ack_status(Type::recv_end, ack));
    ack[0] = 0;
    assert(!archive.ack_status(Type::recv_probe, ack));
}
