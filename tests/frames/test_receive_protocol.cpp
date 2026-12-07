#include "receive_protocol.hpp"

#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>
#include <algorithm>

using namespace bridge;

int main() {
    const std::array<uint8_t,16> peer{0xfe,0x80,0,0,0,0,0,0,0x5c,0xe3,0x91,0xff,0xfe,0xe4,0x4e,0x37};
    const std::array<uint8_t,24> expected{
        0x5e,0xe3,0x91,0xe4,0x4e,0x37,0x02,0x00,
        0,0,0,0,0,0,0,0, 0x01,0x02,0x03,0x04,0,0,0,0};
    assert(receive_begin(peer, 2, 0, 0x04030201) == expected);

    bplist::AskMetadata meta{2, 0x04030201, {'M'}, {'a','.','c'}};
    std::array<uint8_t, 353> ask{};
    const std::array<uint8_t, 22> wire{
        0x5e,0xe3,0x91,0xe4,0x4e,0x37,2,0,1,2,3,4,0,0,0,0,1,'M',3,'a','.','c'};
    assert(receive_ask(peer, meta, ask) == wire.size());
    assert(std::ranges::equal(wire, std::span(ask).first(wire.size())));
    meta.sender_name.fill('s');
    meta.primary_name.fill('p');
    meta.sender_name.back() = meta.primary_name.back() = 0;
    assert(receive_ask({}, meta, ask) == 353);
    assert(ask[0] == 0 && ask[16] == 80 && ask[97] == 255);
    meta = {};
    assert(receive_ask({}, meta, ask) == 18 && ask[16] == 0 && ask[17] == 0);
    const uint8_t decisions[]{0, 1, 2};
    const std::span<const uint8_t> replies(decisions);
    assert(ask_decision(replies.first(1)) == false);
    assert(ask_decision(replies.subspan(1, 1)) == true);
    assert(!ask_decision(replies.last(1)).has_value());
    assert(!ask_decision({}).has_value() && !ask_decision(replies).has_value());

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
    ArchiveDigest empty;
    std::array<uint8_t,8> ack{0,0,1,0,0,0,0,0};
    assert(empty.ack_status(ack) == Status::crc_error); // Never commit an empty archive.

    ack = {0,0,2,0,0x26,0x39,0xf4,0xcb};
    assert(archive.ack_status(ack) == Status::ok);
    ack[0] = 1;
    assert(!archive.ack_status(ack)); // Nonzero flags are invalid.
    ack[0] = 0;
    ack[4] = 0;
    assert(archive.ack_status(ack) == Status::crc_error);
    ack[1] = 9;
    assert(archive.ack_status(ack) == Status::storage_error);
}
