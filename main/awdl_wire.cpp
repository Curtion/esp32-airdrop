#include "awdl_wire.hpp"

#include <algorithm>

namespace bridge::awdl {
namespace {

using View = std::span<const uint8_t>;
using Buffer = std::span<uint8_t>;
constexpr Mac bssid{0x00, 0x25, 0x00, 0xff, 0x94, 0x73};
constexpr Mac broadcast{255, 255, 255, 255, 255, 255};
constexpr std::array<uint8_t, 6> vendor_action{0x7f, 0x00, 0x17, 0xf2, 8, 0x10};
constexpr std::array<uint8_t, 8> llc{0xaa, 0xaa, 3, 0, 0x17, 0xf2, 8, 0};
enum Tlv : uint8_t {
    synchronization = 4, election_v1 = 5, service = 6, ht_capabilities = 7, data_path = 12,
    arpa = 16, channel_sequence = 18, version = 21, election_v2 = 24,
};

uint16_t le16(View bytes, size_t at) {
    return uint16_t(bytes[at]) | uint16_t(bytes[at + 1] << 8);
}

uint16_t be16(View bytes, size_t at) {
    return uint16_t(bytes[at] << 8) | bytes[at + 1];
}

View ipv6_packet(View bytes) {
    if (bytes.size() < 40 || (bytes[0] >> 4) != 6) return {};
    const size_t length = 40u + be16(bytes, 4);
    if (length > 1500 || length > bytes.size()) return {};
    return bytes.first(length);
}

uint32_t le32(View bytes, size_t at) {
    return uint32_t(le16(bytes, at)) | (uint32_t(le16(bytes, at + 2)) << 16);
}

void set_le16(Buffer bytes, size_t at, uint16_t value) {
    bytes[at] = uint8_t(value);
    bytes[at + 1] = uint8_t(value >> 8);
}

void set_le32(Buffer bytes, size_t at, uint32_t value) {
    set_le16(bytes, at, uint16_t(value));
    set_le16(bytes, at + 2, uint16_t(value >> 16));
}

void put(Buffer out, size_t at, View bytes) {
    std::copy(bytes.begin(), bytes.end(), out.begin() + at);
}

void write_header(Buffer out, uint8_t control, const Mac &dst, const Mac &src, uint16_t sequence) {
    out[0] = control;
    out[1] = out[2] = out[3] = 0;
    put(out, 4, dst);
    put(out, 10, src);
    put(out, 16, bssid);
    set_le16(out, 22, uint16_t(sequence << 4));
}

Mac address(View bytes, size_t at) {
    Mac mac;
    std::copy_n(bytes.begin() + at, mac.size(), mac.begin());
    return mac;
}

bool addressed_to(const Mac &mac, const Mac &local) {
    return (mac[0] & 1) || mac == local;
}

bool valid_source(const Mac &mac, const Mac &local) {
    return !(mac[0] & 1) && mac != Mac{} && mac != local;
}

bool accepted_header(View frame, const Mac &local) {
    // No DS, protected or fragmented MPDUs on this direct link.
    return frame.size() >= 24 && !(frame[1] & 0x47) && !(frame[22] & 0x0f) &&
           address(frame, 16) == bssid && addressed_to(address(frame, 4), local) &&
           valid_source(address(frame, 10), local);
}

std::optional<Channels> read_channels(View value) {
    if (value.size() < 6 || value[0] != 15 || value[2] != 0 || value[3] != 3 ||
        le16(value, 4) != 0xffff) return {};
    const uint8_t encoding = value[1];
    if (encoding != 0 && encoding != 1 && encoding != 3) return {};
    const size_t stride = encoding == 0 ? 1 : 2;
    Channels channels;
    if (value.size() < 6 + channels.size() * stride) return {};
    // Simple, legacy and operating-class encodings store the channel byte differently.
    for (size_t i = 0; i < channels.size(); ++i)
        channels[i] = value[6 + i * stride + (encoding == 1)];
    return channels;
}

bool append_tlv(Buffer &remaining, Tlv type, View value) {
    if (remaining.size() < 3 + value.size()) return false;
    remaining[0] = type;
    set_le16(remaining, 1, uint16_t(value.size()));
    put(remaining, 3, value);
    remaining = remaining.subspan(3 + value.size());
    return true;
}

View decode_msdu(View body) {
    if (body.size() < 16 || !std::equal(llc.begin(), llc.end(), body.begin()) ||
        le16(body, 8) != 0x0403 || be16(body, 14) != 0x86dd) return {};
    return ipv6_packet(body.subspan(16));
}

struct Subframe {
    View bytes;
    size_t consumed;
};

std::optional<Subframe> next_subframe(View body) {
    if (body.size() < 14) return {};
    const size_t length = 14u + be16(body, 12);
    if (length == 14 || length > body.size()) return {};
    const size_t consumed = length == body.size() ? length : (length + 3u) & ~size_t(3);
    if (consumed > body.size()) return {};
    return Subframe{body.first(length), consumed};
}

size_t decode_aggregate(View body, const Mac &local, ReceiveIPv6 sink, void *context) {
    // Check the entire aggregate's framing before handing any packet to the netif.
    for (View remaining = body; !remaining.empty();) {
        const auto sub = next_subframe(remaining);
        if (!sub) return 0;
        remaining = remaining.subspan(sub->consumed);
    }
    size_t delivered = 0;
    while (!body.empty()) {
        const auto sub = *next_subframe(body);
        const Mac dst = address(sub.bytes, 0);
        const Mac src = address(sub.bytes, 6);
        const auto ipv6 = decode_msdu(sub.bytes.subspan(14));
        if (!ipv6.empty() && addressed_to(dst, local) && valid_source(src, local)) {
            sink(context, dst, src, ipv6);
            ++delivered;
        }
        body = body.subspan(sub.consumed);
    }
    return delivered;
}

}  // namespace

std::optional<Action> decode_action(View frame, const Mac &local) {
    if (frame.size() < 40 || frame[0] != 0xd0 || (frame[1] & 0x80) ||
        !accepted_header(frame, local) ||
        !std::equal(vendor_action.begin(), vendor_action.end(), frame.begin() + 24)) return {};
    const auto kind = static_cast<ActionKind>(frame[30]);
    if (kind != ActionKind::psf && kind != ActionKind::mif) return {};
    Action result{};
    result.kind = kind;
    result.source = address(frame, 10);
    std::optional<Channels> inline_channels;
    auto tlvs = frame.subspan(40);
    while (!tlvs.empty()) {
        if (tlvs.size() < 3) return {};
        const size_t length = le16(tlvs, 1);
        if (length > tlvs.size() - 3) return {};
        const auto value = tlvs.subspan(3, length);
        switch (tlvs[0]) {
            case synchronization:
                if (value.size() >= 31 && le16(value, 1) <= 64 && le16(value, 5) == 16 &&
                    value[27] == 4) result.clock = Clock{le16(value, 1), le16(value, 29)};
                if (value.size() >= 33) inline_channels = read_channels(value.subspan(33));
                break;
            case channel_sequence:
                if (auto channels = read_channels(value)) result.channels = channels;
                break;
            case election_v1:
                if (value.size() >= 19 && !(result.election && result.election->v2))
                    result.election = Election{address(value, 5), result.source, 0, value[3],
                                               le32(value, 11), le32(value, 15), 0, false};
                break;
            case election_v2:
                if (value.size() >= 40)
                    result.election = Election{address(value, 0), address(value, 6), le32(value, 12),
                                               le32(value, 16), le32(value, 20), le32(value, 24),
                                               le32(value, 36), true};
                break;
            case version:
                if (value.size() >= 2) result.version = Version{value[0], value[1]};
                break;
        }
        tlvs = tlvs.subspan(3 + length);
    }
    if (!result.channels) result.channels = inline_channels;
    return result;
}

size_t encode_action(const Advertisement &ad, Buffer out) {
    if (out.size() < 40 || (ad.kind != ActionKind::psf && ad.kind != ActionKind::mif)) return 0;
    write_header(out, 0xd0, broadcast, ad.source, ad.sequence);
    put(out, 24, vendor_action);
    out[30] = uint8_t(ad.kind);
    out[31] = 0;
    set_le32(out, 32, ad.timestamp_us);
    set_le32(out, 36, ad.timestamp_us);

    // Operating-class encoding with one entry per four basic availability windows.
    std::array<uint8_t, 41> schedule{15, 3, 0, 3, 0xff, 0xff};
    for (size_t i = 0; i < ad.channels.size(); ++i) {
        const uint8_t ch = ad.channels[i];
        const uint8_t opclass = ch == 0 ? uint8_t{0} : channel_opclass(ch);
        if (ch != 0 && opclass == 0) return 0;
        schedule[6 + 2 * i] = ch;
        schedule[7 + 2 * i] = opclass;
    }
    // Advertise supported social channels (ch 6 | 44 | 149; ch 149 absent in JP)
    // independently of whether non-social infra channels occupy the active slots.
    const uint8_t channel_mask = ad.country == std::array{'J', 'P'} ? uint8_t{0x03} : uint8_t{0x07};

    std::array<uint8_t, 73> sync{};
    const uint16_t next_aw = uint16_t(ad.clock.aw_counter + 1);
    sync[0] = ad.channels[(next_aw / 4) % ad.channels.size()];
    set_le16(sync, 1, ad.clock.next_aw_tu);
    sync[3] = ad.channel;
    set_le16(sync, 5, 16);         // AW period (TU)
    set_le16(sync, 7, 110);        // action frame period (TU)
    set_le16(sync, 9, 0x1800);
    set_le16(sync, 11, 16);        // extension window length
    set_le16(sync, 13, 16);        // common window length
    std::fill_n(sync.begin() + 17, 4, 3);
    put(sync, 21, ad.election.master_addr);
    sync[27] = 4;
    set_le16(sync, 29, ad.clock.aw_counter);
    set_le16(sync, 31, ad.clock.aw_counter);
    put(sync, 33, View(schedule).first(38));

    const Election &tree = ad.election;
    std::array<uint8_t, 21> v1{};
    v1[3] = uint8_t(tree.height);
    put(v1, 5, tree.master_addr);
    set_le32(v1, 11, tree.master_metric);
    set_le32(v1, 15, tree.self_metric);
    std::array<uint8_t, 40> v2{};
    put(v2, 0, tree.master_addr);
    put(v2, 6, tree.sync_addr);
    set_le32(v2, 12, tree.master_counter);
    set_le32(v2, 16, tree.height);
    set_le32(v2, 20, tree.master_metric);
    set_le32(v2, 24, tree.self_metric);
    set_le32(v2, 36, tree.self_counter);

    // One DNS label followed by the AWDL compressed .local suffix.
    std::array<uint8_t, 16> name{3, 12, 'e', 's', 'p', '3', '2', '-'};
    constexpr char hex[] = "0123456789abcdef";
    for (size_t i = 0; i < 3; ++i) {
        name[8 + 2 * i] = hex[ad.source[3 + i] >> 4];
        name[9 + 2 * i] = hex[ad.source[3 + i] & 15];
    }
    name[14] = 0xc0;
    name[15] = 0x0c;
    std::array<uint8_t, 15> path{0x24, 0x8f, uint8_t(ad.country[0]), uint8_t(ad.country[1]),
                                 0, channel_mask};
    put(path, 7, ad.source);
    constexpr std::array<uint8_t, 9> services{};
    constexpr std::array<uint8_t, 8> ht{0, 0, 0xcc, 0x11, 0x1b, 0xff, 0, 0};
    constexpr std::array<uint8_t, 2> protocol{0x34, 1};
    auto remaining = out.subspan(40);
    if (!append_tlv(remaining, synchronization, sync) ||
        !append_tlv(remaining, election_v1, v1) ||
        !append_tlv(remaining, channel_sequence, schedule) ||
        !append_tlv(remaining, election_v2, v2) ||
        !append_tlv(remaining, service, services) ||
        !append_tlv(remaining, ht_capabilities, ht) ||
        !append_tlv(remaining, arpa, name) ||
        !append_tlv(remaining, data_path, path) ||
        !append_tlv(remaining, version, protocol)) return 0;
    return out.size() - remaining.size();
}

size_t encode_data(const Mac &destination, const Mac &source, View ipv6,
                   uint16_t sequence, uint16_t data_sequence, Buffer out) {
    const auto packet = ipv6_packet(ipv6);
    if (packet.empty() || packet.size() != ipv6.size() || packet.size() > 1460 ||
        out.size() < 40 + packet.size()) return 0;
    write_header(out, 0x08, destination, source, sequence);
    put(out, 24, llc);
    set_le16(out, 32, 0x0403);
    set_le16(out, 34, data_sequence);
    set_le16(out, 36, 0);
    out[38] = 0x86;
    out[39] = 0xdd;
    if (packet.data() != out.data() + 40) {
        put(out, 40, packet);
    }
    return 40 + packet.size();
}

size_t decode_data(View frame, const Mac &local, ReceiveIPv6 sink, void *context) {
    if (!sink || !accepted_header(frame, local)) return 0;
    size_t header = 24;
    if (frame[0] == 0x88) {
        header += 2;
        if (frame[1] & 0x80) header += 4;    // QoS frame with HT Control
        if (frame.size() < header) return 0;
        if (frame[24] & 0x80) return decode_aggregate(frame.subspan(header), local, sink, context);
    } else if (frame[0] != 0x08 || (frame[1] & 0x80)) {
        return 0;
    }
    auto ipv6 = decode_msdu(frame.subspan(header));
    if (ipv6.empty()) return 0;
    sink(context, address(frame, 4), address(frame, 10), ipv6);
    return 1;
}

}  // namespace bridge::awdl
