#include "awdl_wire.hpp"

#include <algorithm>
#include <array>
#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>
#include <vector>

using namespace bridge::awdl;

namespace {

constexpr Mac local{0x02, 1, 2, 3, 4, 5};
constexpr Mac apple{0x06, 6, 7, 8, 9, 10};
using Bytes = std::vector<uint8_t>;

// A MIF with a version TLV. The vendor body has two little-endian timestamps.
const Bytes mif{
    0xd0, 0, 0, 0,   0xff, 0xff, 0xff, 0xff, 0xff, 0xff,   0x06, 6, 7, 8, 9, 10,
    0, 0x25, 0, 0xff, 0x94, 0x73, 0xe0, 0x45,
    0x7f, 0, 0x17, 0xf2, 8, 0x10, 3, 0, 0x11, 0x22, 0x33, 0x44, 0x11, 0x22, 0x33, 0x44,
    21, 2, 0, 0x34, 1,
};

void receives_vendor_mif_and_skips_unrelated_actions() {
    auto action = decode_action(mif, local);
    assert(action && action->kind == ActionKind::mif && action->source == apple);
    assert(action->version && action->version->version == 0x34 && action->version->devclass == 1);
    assert(!action->clock && !action->channels && !action->election);
    assert(!decode_action(mif, apple));
    for (size_t offset : {0, 1, 16, 24, 25, 28, 29, 30}) {
        auto foreign = mif;
        foreign[offset] ^= 1;
        assert(!decode_action(foreign, local));
    }
    auto truncated = mif;
    truncated.pop_back();
    assert(!decode_action(truncated, local));
}

void tlv(Bytes &frame, uint8_t type, const Bytes &value) {
    frame.insert(frame.end(), {type, uint8_t(value.size()), uint8_t(value.size() >> 8)});
    frame.insert(frame.end(), value.begin(), value.end());
}

void reads_clock_and_prefers_explicit_schedule_and_v2_election() {
    Bytes frame = mif;
    Bytes sync(33);
    sync[1] = 51;
    sync[5] = 16;
    sync[27] = 4;
    sync[29] = 0x72;
    sync[30] = 0x9c;
    sync.insert(sync.end(), {15, 0, 0, 3, 255, 255});
    sync.insert(sync.end(), 16, 149);
    tlv(frame, 4, sync);
    Bytes v1{0, 0, 0, 2, 0, 0x06, 3, 3, 3, 3, 3, 3, 0, 0, 0, 2, 0, 0, 0};
    tlv(frame, 5, v1);
    tlv(frame, 18, {15, 3, 0, 3, 255, 255});   // Incomplete explicit sequence.
    auto fallback = decode_action(frame, local);
    assert(fallback && fallback->channels && (*fallback->channels)[15] == 149);
    assert(fallback->clock && fallback->clock->next_aw_tu == 51 && fallback->clock->aw_counter == 0x9c72);
    assert(fallback->election && !fallback->election->v2 && fallback->election->height == 2);
    assert(fallback->election->sync_addr == apple && fallback->election->master_metric == 3);
    Bytes v2{
        0x06, 4, 4, 4, 4, 4, 0x06, 6, 7, 8, 9, 10,
        0x78, 0x56, 0x34, 0x12, 1, 0, 0, 0, 63, 0, 0, 0, 47, 0, 0, 0,
        0, 0, 0, 0, 0, 0, 0, 0, 0x11, 0xab, 0, 0,
    };
    tlv(frame, 24, v2);
    tlv(frame, 5, v1);
    constexpr Channels expected{6, 0, 44, 149, 0, 0, 44, 6, 6, 0, 44, 149, 0, 0, 44, 6};
    for (uint8_t encoding : {0, 1, 3}) {
        Bytes explicit_schedule{15, encoding, 0, 3, 255, 255};
        for (auto channel : expected) {
            if (encoding == 1) explicit_schedule.push_back(0);
            explicit_schedule.push_back(channel);
            if (encoding == 3) explicit_schedule.push_back(0);
        }
        auto psf = frame;
        psf[30] = 0;
        tlv(psf, 18, explicit_schedule);
        tlv(psf, 4, sync);
        auto selected = decode_action(psf, local);
        assert(selected && selected->kind == ActionKind::psf && selected->channels == expected);
        assert(selected->election && selected->election->v2 && selected->election->sync_addr == apple);
        assert(selected->election->height == 1 && selected->election->master_counter == 0x12345678);
        assert(selected->election->self_counter == 0xab11 && selected->election->self_metric == 47);
    }
    sync[1] = 65;
    Bytes bad_clock = mif;
    tlv(bad_clock, 4, sync);
    auto partial = decode_action(bad_clock, local);
    assert(partial && !partial->clock && partial->channels);
}

std::span<const uint8_t> find_tlv(std::span<const uint8_t> frame, uint8_t type) {
    auto tlvs = frame.subspan(40);
    while (tlvs.size() >= 3) {
        const size_t len = tlvs[1] + 256u * tlvs[2];
        assert(len <= tlvs.size() - 3);
        if (tlvs[0] == type) return tlvs.subspan(3, len);
        tlvs = tlvs.subspan(3 + len);
    }
    return {};
}

void broadcasts_psf_and_mif_with_coherent_clock_election_and_channel_map() {
    Advertisement ad{
        ActionKind::psf, local, {37, 7},
        {149, 0, 44, 0, 0, 6, 0, 0, 149, 0, 44, 0, 0, 6, 0, 0},
        {apple, apple, 0x33445566, 1, 63, 42, 0x1100, true},
        0x12345678, 0x0abc, 149, {'C', 'N'}
    };
    std::array<uint8_t, 512> output;
    for (auto kind : {ActionKind::psf, ActionKind::mif}) {
        ad.kind = kind;
        output.fill(0xa5);
        auto length = encode_action(ad, output);
        assert(length > 40 && length <= output.size());
        auto frame = std::span(output).first(length);
        assert(frame[0] == 0xd0 && frame[1] == 0 && frame[22] == 0xc0 && frame[23] == 0xab);
        assert(std::ranges::equal(frame.subspan(4, 6), Bytes(6, 255)));
        assert(frame[30] == uint8_t(kind) && frame[31] == 0);
        assert(std::ranges::equal(frame.subspan(32, 8), Bytes{0x78,0x56,0x34,0x12,0x78,0x56,0x34,0x12}));
        auto sync = find_tlv(frame, 4);
        assert(sync.size() == 73 && sync[0] == 44 && sync[1] == 37 && sync[3] == 149);
        assert(sync[5] == 16 && sync[7] == 110 && sync[27] == 4 && sync[29] == 7);
        auto schedule = find_tlv(frame, 18);
        assert(schedule.size() >= 38 && std::ranges::equal(sync.subspan(33, 38), schedule.first(38)));
        assert(std::ranges::equal(schedule.first(12), Bytes{15,3,0,3,255,255,149,125,0,0,44,115}));
        auto v1 = find_tlv(frame, 5);
        assert(v1.size() >= 19 && v1[3] == 1 && v1[11] == 63 && v1[15] == 42);
        assert(find_tlv(frame, 6).size() == 9 && find_tlv(frame, 7).size() == 8);
        auto name = find_tlv(frame, 16);
        assert(std::ranges::equal(name, Bytes{3,12,'e','s','p','3','2','-','0','3','0','4','0','5',0xc0,0x0c}));
        auto state = find_tlv(frame, 12);
        assert(state.size() == 15 && state[2] == 'C' && state[3] == 'N' && state[5] == 7);
        assert(std::ranges::equal(state.subspan(7, 6), local));
        auto parsed = decode_action(frame, apple);
        assert(parsed && parsed->source == local && parsed->channels == ad.channels && parsed->clock);
        assert(parsed->election && parsed->election->v2 && parsed->election->master_counter == 0x33445566);
        assert(parsed->version && parsed->version->version == 0x34);
        assert(encode_action(ad, frame.first(length - 1)) == 0);
    }

    // Real non-social schedules (e.g. phone associated to ch 48 / 36 / 153 / 1..13) encode
    // with their IEEE 802.11 20 MHz global operating classes while keeping social mask 0x07.
    ad.channels = {1, 11, 13, 36, 40, 44, 48, 0, 6, 149, 153, 157, 161, 165, 48, 48};
    ad.channel = 48;
    const auto non_social_len = encode_action(ad, output);
    assert(non_social_len > 40);
    auto non_social = std::span(output).first(non_social_len);
    auto sched = find_tlv(non_social, 18);
    const Bytes expected_pairs{
        1, 81, 11, 81, 13, 81, 36, 115, 40, 115, 44, 115, 48, 115, 0, 0,
        6, 81, 149, 125, 153, 125, 157, 125, 161, 125, 165, 125, 48, 115, 48, 115,
    };
    assert(sched.size() >= 38 && std::ranges::equal(sched.subspan(6, 32), expected_pairs));
    auto parsed = decode_action(non_social, apple);
    assert(parsed && parsed->channels == ad.channels);
    // Social channel map reflects Advertisement::social_mask even when 44 is replaced by 48,
    // and drops ch 149 bit when caller omits it (e.g. regulatory restriction).
    ad.channels = {149, 149, 149, 149, 149, 149, 48, 48, 6, 149, 149, 149, 149, 149, 48, 48};
    const auto active48_len = encode_action(ad, output);
    assert(active48_len > 40);
    assert(find_tlv(std::span(output).first(active48_len), 12)[5] == all_social_channels);
    ad.social_mask = social_channel_6 | social_channel_44;
    const auto no149_len = encode_action(ad, output);
    assert(no149_len > 40);
    assert(find_tlv(std::span(output).first(no149_len), 12)[5] == (social_channel_6 | social_channel_44));
    ad.social_mask = all_social_channels;
    // DFS channels (52-64, 100-144) and out-of-range channels are rejected in both schedule and ad.channel.
    for (uint8_t forbidden : {uint8_t{14}, uint8_t{37}, uint8_t{52}, uint8_t{64},
                              uint8_t{100}, uint8_t{144}, uint8_t{169}, uint8_t{255}}) {
        ad.channel = 48;
        ad.channels.fill(149);
        ad.channels[6] = forbidden;
        assert(encode_action(ad, output) == 0);
        ad.channels.fill(149);
        ad.channel = forbidden;
        assert(encode_action(ad, output) == 0);
    }
    ad.channel = 0;
    ad.channels.fill(149);
    assert(encode_action(ad, output) == 0);
}

// Independent 802.11 non-QoS AWDL fixture, carrying a 48-byte IPv6 echo request.
const Bytes plain_data{
    0x08, 0, 0, 0,  0x02, 1, 2, 3, 4, 5,  0x06, 6, 7, 8, 9, 10,
    0, 0x25, 0, 0xff, 0x94, 0x73, 0x30, 0x12,
    0xaa, 0xaa, 3, 0, 0x17, 0xf2, 8, 0, 3, 4, 0xcd, 0xab, 0, 0, 0x86, 0xdd,
    0x60, 0, 0, 0, 0, 8, 58, 64,
    0xfe, 0x80, 0, 0, 0, 0, 0, 0, 4, 6, 7, 0xff, 0xfe, 8, 9, 10,
    0xfe, 0x80, 0, 0, 0, 0, 0, 0, 0, 1, 2, 0xff, 0xfe, 3, 4, 5,
    128, 0, 0, 0, 0x12, 0x34, 0, 1
};

void encapsulates_ipv6_for_public_raw_non_qos_tx() {
    std::array<uint8_t, 1500> out;
    out.fill(0xa5);
    auto ipv6 = std::span(plain_data).subspan(40);
    assert(encode_data(local, apple, ipv6, 0xf123, 0xabcd, out) == plain_data.size());
    assert(std::ranges::equal(std::span(out).first(plain_data.size()), plain_data));
    assert(encode_data(local, apple, ipv6, 0, 0, std::span(out).first(plain_data.size()-1)) == 0);
    assert(encode_data(local, apple, ipv6.first(47), 0, 0, out) == 0);
    // In-place encoding when the IPv6 payload already sits at out + 40.
    std::array<uint8_t, 1500> inplace{};
    std::copy(ipv6.begin(), ipv6.end(), inplace.begin() + 40);
    assert(encode_data(local, apple, std::span(inplace).subspan(40, ipv6.size()), 0xf123, 0xabcd, inplace) == plain_data.size());
    assert(std::ranges::equal(std::span(inplace).first(plain_data.size()), plain_data));
    Bytes mtu(1461);
    mtu[0] = 0x60;
    mtu[4] = 0x05;
    mtu[5] = 0x8c;  // 1460 including IPv6 header (40 + 1420)
    assert(encode_data(local, apple, std::span(mtu).first(1460), 0, 0, out) == 1500);
    ++mtu[5];
    assert(encode_data(local, apple, mtu, 0, 0, out) == 0);
}

struct Reception {
    Mac dst, src;
    Bytes ipv6;
};

auto receive(const Bytes &frame) {
    std::vector<Reception> packets;
    auto sink = [](void *ctx, const Mac &dst, const Mac &src, std::span<const uint8_t> ip) {
        static_cast<std::vector<Reception> *>(ctx)->push_back({dst, src, Bytes(ip.begin(), ip.end())});
    };
    auto delivered = decode_data(frame, local, sink, &packets);
    assert(delivered == packets.size());
    return packets;
}

void delivers_plain_and_qos_ipv6_without_link_padding() {
    const Bytes expected(plain_data.begin() + 40, plain_data.end());
    for (bool qos : {false, true}) {
        auto frame = plain_data;
        if (qos) {
            frame[0] = 0x88;
            frame.insert(frame.begin() + 24, {3, 0});   // TID 3
        }
        frame.insert(frame.end(), 5, 0);
        auto packets = receive(frame);
        assert(packets.size() == 1 && packets[0].ipv6 == expected);
        assert(packets[0].src == apple && packets[0].dst == local);
        if (qos) {
            frame[1] |= 0x80;
            frame.insert(frame.begin() + 26, {0,0,0,0});  // HT Control
            assert(receive(frame).size() == 1);
        }
    }
    auto multicast = plain_data;
    multicast[4] = 0x33;
    assert(receive(multicast).size() == 1);
    for (size_t len = 0; len < plain_data.size(); ++len)
        assert(receive(Bytes(plain_data.begin(), plain_data.begin() + len)).empty());
    for (size_t offset : {0, 1, 5, 10, 16, 22, 24, 25, 26, 27, 30, 32, 33, 38, 39}) {
        auto invalid = plain_data;
        invalid[offset] ^= 1;
        assert(receive(invalid).empty());
    }
    for (uint8_t flag : {2,4,0x40,0x80}) {
        auto invalid = plain_data;
        invalid[1] |= flag;
        assert(receive(invalid).empty());
    }
    auto invalid = plain_data;
    invalid[45] = 9;
    assert(receive(invalid).empty());
    invalid = plain_data;
    invalid[40] = 0x40;
    assert(receive(invalid).empty());
}

void deaggregates_aligned_subframes_and_validates_each_ipv6_envelope() {
    Bytes header(plain_data.begin(), plain_data.begin() + 24);
    header[0] = 0x88;
    header.insert(header.end(), {0x83, 0});
    Bytes sub(plain_data.begin() + 4, plain_data.begin() + 16);
    sub.insert(sub.end(), {0, 64});
    sub.insert(sub.end(), plain_data.begin() + 24, plain_data.end());
    auto frame = header;
    frame.insert(frame.end(), sub.begin(), sub.end());
    frame.insert(frame.end(), {0, 0});  // 78-byte first subframe + 2 alignment octets
    const size_t second = frame.size();
    frame.insert(frame.end(), sub.begin(), sub.end());  // last has no alignment octets
    frame[second] = 0x33;
    frame.back() = 2;
    auto packets = receive(frame);
    assert(packets.size() == 2 && packets[0].dst == local && packets[1].dst[0] == 0x33);
    assert(packets[0].ipv6.back() == 1 && packets[1].ipv6.back() == 2);
    for (size_t offset : {1, 6, 14, 22, 28, 34}) {
        auto mixed = frame;
        mixed[26 + offset] ^= 1;   // foreign address, non-IPv6 encapsulation or length
        auto accepted = receive(mixed);
        assert(accepted.size() == 1 && accepted[0].ipv6.back() == 2);
    }
    // A truncated aggregate cannot be accepted based on a plausible leading subframe.
    frame.pop_back();
    assert(receive(frame).empty());
}

}  // namespace

int main() {
    receives_vendor_mif_and_skips_unrelated_actions();
    reads_clock_and_prefers_explicit_schedule_and_v2_election();
    broadcasts_psf_and_mif_with_coherent_clock_election_and_channel_map();
    encapsulates_ipv6_for_public_raw_non_qos_tx();
    delivers_plain_and_qos_ipv6_without_link_padding();
    deaggregates_aligned_subframes_and_validates_each_ipv6_envelope();
}
