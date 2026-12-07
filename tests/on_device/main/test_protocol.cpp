#include "awdl_schedule.hpp"
#include "bplist.hpp"
#include "receive_protocol.hpp"
#include "peer_directory.hpp"
#include "send_wire.hpp"
#include "frame.hpp"
#include "unity.h"
#include <algorithm>
#include <array>
#include <cstring>
#include <string>
#include <vector>

namespace {
void test_v2_single_byte_resynchronization() {
    using namespace bridge;
    constexpr std::array<uint8_t, 20> ping{
        0,0x41,0x44,0xff,5,0,4,0,0x44,0x33,0x22,0x11,0x3e,0x55,0xcb,0xce,0,0xab,0xcd,0xff};
    // A length of 4097 overlaps a bad-CRC header, whose body contains a valid PING.
    std::array<uint8_t, 49> stream{0x45,0x53,0x50,0,0x41,0x44,0xff,3,0,1,0x10};
    std::copy_n(ping.begin(), 16, stream.begin() + 13);
    stream[19] = 20;
    std::copy(ping.begin(), ping.end(), stream.begin() + 29);
    FrameDecoder decoder;
    Frame frame{};
    unsigned invalid = 0, received = 0;
    for (const uint8_t& byte : stream) {
        std::span<const uint8_t> input(&byte, 1);
        DecodeResult result;
        while ((result = decoder.next(input, frame)) != DecodeResult::need_input) {
            if (result == DecodeResult::invalid) {
                ++invalid;
            } else {
                ++received;
                TEST_ASSERT_TRUE(frame.type == Type::ping);
                TEST_ASSERT_EQUAL_HEX32(0x11223344, frame.id);
                TEST_ASSERT_EQUAL_UINT(4, frame.payload.size());
                TEST_ASSERT_EQUAL_UINT8_ARRAY(ping.data() + 16, frame.payload.data(), 4);
            }
        }
    }
    TEST_ASSERT_EQUAL_UINT(2, invalid);
    TEST_ASSERT_EQUAL_UINT(1, received);
}

void test_v2_payload_limit() {
    using namespace bridge;
    std::vector<uint8_t> bytes(max_frame), payload(max_payload + 1, 0x55);
    TEST_ASSERT_EQUAL_UINT(0, encode_frame({Type::ping, 1, payload}, bytes));
    const auto valid = std::span(payload).first(max_payload);
    TEST_ASSERT_EQUAL_UINT(0, encode_frame({Type::ping, 1, valid}, std::span(bytes).first(max_frame - 1)));
    TEST_ASSERT_EQUAL_UINT(max_frame, encode_frame({Type::ping, 1, valid}, bytes));
    FrameDecoder decoder;
    Frame frame{};
    std::span<const uint8_t> input(bytes);
    TEST_ASSERT_TRUE(decoder.next(input, frame) == DecodeResult::frame);
    TEST_ASSERT_EQUAL_UINT(max_payload, frame.payload.size());
    TEST_ASSERT_EQUAL_UINT8_ARRAY(valid.data(), frame.payload.data(), max_payload);
    TEST_ASSERT_EQUAL_HEX32(crc32(0, valid), frame.payload_crc);
    std::array<uint8_t, header_size> hdr{};
    TEST_ASSERT_TRUE(encode_header(Type::ping, 1, valid.size(), frame.payload_crc, hdr));
    TEST_ASSERT_EQUAL_UINT8_ARRAY(bytes.data(), hdr.data(), header_size);
    // Exercise __wrap_memcpy across every 4x4 alignment pair and sizes spanning tail/loop boundaries.
    void* (*volatile copy_fn)(void*, const void*, size_t) = std::memcpy;
    alignas(4) uint8_t src_buf[160], dst_buf[160];
    for (size_t i = 0; i < sizeof(src_buf); ++i) src_buf[i] = static_cast<uint8_t>((i * 53u + 7u) & 0xffu);
    for (size_t sa = 0; sa < 4; ++sa) {
        for (size_t da = 0; da < 4; ++da) {
            for (size_t len : {size_t{0}, size_t{1}, size_t{3}, size_t{4}, size_t{7}, size_t{15},
                               size_t{16}, size_t{17}, size_t{31}, size_t{64}, size_t{129}}) {
                std::memset(dst_buf, 0xa5, sizeof(dst_buf));
                void* const ret = copy_fn(dst_buf + da, src_buf + sa, len);
                TEST_ASSERT_EQUAL_PTR(dst_buf + da, ret);
                if (len) TEST_ASSERT_EQUAL_UINT8_ARRAY(src_buf + sa, dst_buf + da, len);
                for (size_t i = 0; i < da; ++i) TEST_ASSERT_EQUAL_UINT8(0xa5, dst_buf[i]);
                TEST_ASSERT_EQUAL_UINT8(0xa5, dst_buf[da + len]);
            }
        }
    }
}

void test_owl_election_order_and_loop_rejection() {
    using namespace bridge::awdl;
    const Mac local{2,0,0,0,0,1}, root{2,0,0,0,0,9};
    std::array<Peer, 2> peers{};
    for (auto& peer : peers) {
        peer.mif = true;
        peer.version = {0x32, 1};
        peer.seen_us = peer.clock_us = peer.sequence_us = 900'000;
        peer.election = Election{root, root, 12, 1, 90, 80, 0, true};
    }
    auto& a = peers[0];
    auto& b = peers[1];
    a.mac = {2,0,0,0,0,3};
    b.mac = {2,0,0,0,0,2};
    auto selected = [&] { return select_sync(local, peers, 1'000'000); };
    TEST_ASSERT_EQUAL_PTR(&a, selected());  // equal rank: higher MAC
    a.election->height = 2;
    TEST_ASSERT_EQUAL_PTR(&b, selected());  // shorter route
    ++a.election->master_metric;
    TEST_ASSERT_EQUAL_PTR(&a, selected());
    ++b.election->master_counter;
    TEST_ASSERT_EQUAL_PTR(&b, selected());
    b.election->sync_addr = local;
    TEST_ASSERT_EQUAL_PTR(&a, selected());
    a.election->master_addr = local;
    TEST_ASSERT_NULL(selected());
    b.election->sync_addr = root;
    b.election->height = 10;
    TEST_ASSERT_NULL(selected());
    b.election->height = 9;
    TEST_ASSERT_EQUAL_PTR(&b, selected());
    TEST_ASSERT_NULL(select_sync(local, peers, 15'000'000));
}

// RFC 1035 response with a PTR target "A" + a pointer to the owner at 12.
constexpr std::array<uint8_t, 47> legacy_ptr{
    0,0,0x84,0,0,0,0,1,0,0,0,0,
    8,'_','a','i','r','d','r','o','p',4,'_','t','c','p',5,'l','o','c','a','l',0,
    0,12,0,1,0,0,0,30,0,4,1,'A',0xc0,12};

void test_mdns_compression_boundaries() {
    using namespace bridge::mdns::wire;
    unsigned count = 0;
    auto observe = [](void* context, const Observation& obs) {
        TEST_ASSERT_TRUE(obs.kind == Kind::ptr);
        TEST_ASSERT_TRUE(obs.instance == "A");
        TEST_ASSERT_EQUAL_UINT32(30, obs.ttl);
        ++*static_cast<unsigned*>(context);
    };
    TEST_ASSERT_TRUE(read_response(legacy_ptr, observe, &count));
    TEST_ASSERT_EQUAL_UINT(1, count);
    for (uint8_t offset : {45, 255}) {  // self-reference and outside datagram
        auto bad = legacy_ptr;
        bad.back() = offset;
        TEST_ASSERT_FALSE(read_response(bad, observe, &count));
    }
    TEST_ASSERT_FALSE(read_response(std::span(legacy_ptr).first(46), observe, &count));
    TEST_ASSERT_EQUAL_UINT(1, count);
}

void test_mdns_goodbye_grace_and_refresh() {
    using namespace bridge::discovery;
    const Mac mac{2,0,0,0,0,8};
    Directory directory;
    std::array<Peer, 1> peers;
    auto goodbye = legacy_ptr;
    goodbye[40] = 0;
    TEST_ASSERT_TRUE(directory.observe(mac, legacy_ptr, 100));
    TEST_ASSERT_TRUE(directory.observe(mac, goodbye, 200));
    TEST_ASSERT_EQUAL_UINT(1, directory.snapshot(peers, 1199));
    TEST_ASSERT_EQUAL_UINT(0, directory.snapshot(peers, 1200));
    TEST_ASSERT_TRUE(directory.observe(mac, legacy_ptr, 2000));
    TEST_ASSERT_TRUE(directory.observe(mac, goodbye, 2100));
    TEST_ASSERT_TRUE(directory.observe(mac, legacy_ptr, 3099));
    TEST_ASSERT_EQUAL_UINT(1, directory.snapshot(peers, 3100));
    TEST_ASSERT_EQUAL_UINT16(8770, peers[0].port);
}

// plistlib.dumps({"Files": [{"FileSize": 123}]}, fmt=plistlib.FMT_BINARY).
constexpr std::array<uint8_t, 71> ask_one{
    'b','p','l','i','s','t','0','0',0xd1,1,2,0x55,'F','i','l','e','s',
    0xa1,3,0xd1,4,5,0x58,'F','i','l','e','S','i','z','e',0x10,123,
    8,11,17,19,22,31,
    0,0,0,0,0,0,1,1, 0,0,0,0,0,0,0,6, 0,0,0,0,0,0,0,0, 0,0,0,0,0,0,0,33};

void assert_unknown(std::span<const uint8_t> ask, uint16_t count = 0) {
    const auto meta = bridge::bplist::read_ask(ask);
    TEST_ASSERT_EQUAL_UINT16(count, meta.expected_files);
    TEST_ASSERT_EQUAL_UINT64(0, meta.expected_size);
}

void test_ask_object_offsets_and_references() {
    const auto parsed = bridge::bplist::read_ask(ask_one);
    TEST_ASSERT_EQUAL_UINT16(1, parsed.expected_files);
    TEST_ASSERT_EQUAL_UINT64(123, parsed.expected_size);
    auto remapped = ask_one;
    std::swap(remapped[33 + 4], remapped[33 + 5]);
    std::swap(remapped[20], remapped[21]);
    const auto other = bridge::bplist::read_ask(remapped);
    TEST_ASSERT_EQUAL_UINT16(1, other.expected_files);
    TEST_ASSERT_EQUAL_UINT64(123, other.expected_size);

    for (const auto& [index, value] : std::initializer_list<std::pair<size_t, uint8_t>>{
        {0, 'a'}, {18, 6}, {21, 6}, {31, 0x13}, {33, 7}, {33, 33}, {34, 8},
        {45, 0}, {46, 9}, {54, 7}, {62, 6}, {70, 0xff}}) {
        auto bad = ask_one;
        bad[index] = value;
        assert_unknown(bad, index == 21 || index == 31 ? 1 : 0);
    }
}

void test_ask_body_size_limit() {
    // Pad prior to the trailer. Offsets still describe exactly the same objects.
    std::vector<uint8_t> padded(bridge::bplist::max_ask_bytes, 0);
    std::copy(ask_one.begin(), ask_one.end() - 32, padded.begin());
    std::copy(ask_one.end() - 32, ask_one.end(), padded.end() - 32);
    const auto parsed = bridge::bplist::read_ask(padded);
    TEST_ASSERT_EQUAL_UINT16(1, parsed.expected_files);
    TEST_ASSERT_EQUAL_UINT64(123, parsed.expected_size);
    padded.insert(padded.end() - 32, 0);
    assert_unknown(padded);
}

void test_ask_file_size_overflow() {
    // plistlib encoded three entries. The first two share INT64_MAX's object.
    std::array<uint8_t, 91> files{
        'b','p','l','i','s','t','0','0',0xd1,1,2,0x55,'F','i','l','e','s',
        0xa3,3,6,7,0xd1,4,5,0x58,'F','i','l','e','S','i','z','e',
        0x13,0x7f,0xff,0xff,0xff,0xff,0xff,0xff,0xff,0xd1,4,5,0xd1,4,8,0x10,1,
        8,11,17,21,24,33,42,45,48,
        0,0,0,0,0,0,1,1, 0,0,0,0,0,0,0,9, 0,0,0,0,0,0,0,0, 0,0,0,0,0,0,0,50};
    const auto maximum = bridge::bplist::read_ask(files);
    TEST_ASSERT_EQUAL_UINT16(3, maximum.expected_files);
    TEST_ASSERT_EQUAL_UINT64(UINT64_MAX, maximum.expected_size);
    files[49] = 2;  // INT64_MAX + INT64_MAX + 2
    assert_unknown(files, 3);
    files[49] = 1;
    files[34] = 0x80;  // signed 8-byte FileSize must be nonnegative
    assert_unknown(files, 3);
}

std::vector<uint8_t> start_payload(std::string_view name) {
    std::vector<uint8_t> bytes{2,0,0,0,0,1, 0,0, 3,0,0,0,0,0,0,0,
                               static_cast<uint8_t>(name.size()), static_cast<uint8_t>(name.size() >> 8)};
    bytes.insert(bytes.end(), name.begin(), name.end());
    return bytes;
}

void test_send_utf8_filename_bounds() {
    using bridge::send_wire::decode_start;
    TEST_ASSERT_TRUE(decode_start(start_payload("x")).has_value());
    const std::string longest = std::string(251, 'x') + "\xf0\x9f\x90\x95";
    const auto accepted = decode_start(start_payload(longest));
    TEST_ASSERT_TRUE(accepted.has_value());
    TEST_ASSERT_EQUAL_STRING(longest.c_str(), accepted->filename.data());
    TEST_ASSERT_FALSE(decode_start(start_payload(longest + 'x')).has_value());
    for (std::string_view bad : {"", ".", "..", "a/b", "a\\b", "\xc0\xaf", "\xed\xa0\x80",
                                 "\xf4\x90\x80\x80", "\x80", "\xe0\x9f\x80", "\xf0\x9f", "\xe2x\xa1"}) {
        TEST_ASSERT_FALSE(decode_start(start_payload(bad)).has_value());
    }
    TEST_ASSERT_FALSE(decode_start(start_payload(std::string_view("a\0b", 3))).has_value());
    auto short_frame = start_payload("ab");
    short_frame.pop_back();
    TEST_ASSERT_FALSE(decode_start(short_frame).has_value());
}

void test_ask_utf16be_filename() {
    using namespace bridge::send_wire;
    const auto start = decode_start(start_payload("雪🐕"));
    TEST_ASSERT_TRUE(start.has_value());
    std::array<uint8_t, 1200> out{};
    auto encode = [&](std::span<uint8_t> target) {
        return ask(*start, "Sender", "123456789abc", "00000000-0000-0000-0000-000000000000", target);
    };
    const size_t size = encode(out);
    TEST_ASSERT_GREATER_THAN_UINT(40, size);
    const auto meta = bridge::bplist::read_ask(std::span(out).first(size));
    TEST_ASSERT_EQUAL_STRING("Sender", meta.sender_name.data());
    TEST_ASSERT_EQUAL_STRING("雪🐕", meta.primary_name.data());
    TEST_ASSERT_EQUAL_MEMORY("bplist00", out.data(), 8);
    // U+96EA followed by the U+1F415 surrogate pair; three BE16 code units.
    constexpr uint8_t filename[]{0x63,0x96,0xea,0xd8,0x3d,0xdc,0x15};
    constexpr uint8_t path[]{0x65,0,'.',0,'/',0x96,0xea,0xd8,0x3d,0xdc,0x15};
    const auto end = out.begin() + size;
    TEST_ASSERT_TRUE(std::search(out.begin(), end, std::begin(filename), std::end(filename)) != end);
    TEST_ASSERT_TRUE(std::search(out.begin(), end, std::begin(path), std::end(path)) != end);
    TEST_ASSERT_EQUAL_UINT(0, encode(std::span(out).first(size - 1)));
}

void test_receive_authorization_wire() {
    using namespace bridge;
    const bplist::AskMetadata meta{2, 513, {'M'}, {'x'}};
    std::array<uint8_t, max_receive_ask> payload;
    const auto size = receive_ask({}, meta, payload);
    constexpr uint8_t expected[]{0,0,0,0,0,0,2,0,1,2,0,0,0,0,0,0,1,'M',1,'x'};
    TEST_ASSERT_EQUAL_UINT(sizeof(expected), size);
    TEST_ASSERT_EQUAL_MEMORY(expected, payload.data(), size);
    TEST_ASSERT_EQUAL_HEX8(0x25, static_cast<uint8_t>(Type::recv_ask));
    TEST_ASSERT_EQUAL_HEX8(0x26, static_cast<uint8_t>(Type::recv_ask_reply));
    const uint8_t accept[]{1}, reject[]{0}, invalid[]{2};
    TEST_ASSERT_TRUE(ask_decision(accept) == true);
    TEST_ASSERT_TRUE(ask_decision(reject) == false);
    TEST_ASSERT_FALSE(ask_decision(invalid).has_value());
}

void test_odc_header_filename_and_padding() {
    using namespace bridge::send_wire;
    const auto start = decode_start(start_payload("雪"));
    TEST_ASSERT_TRUE(start.has_value());
    std::array<uint8_t, 512> out;
    out.fill(0xfa);
    const auto prefix = cpio_prefix(*start, out);
    TEST_ASSERT_EQUAL_UINT(82, prefix);
    constexpr char header[] = "070707" "000000" "000000" "100644" "000000" "000000"
                              "000001" "000000" "00000000000" "000006" "00000000003";
    TEST_ASSERT_EQUAL_MEMORY(header, out.data(), 76);
    TEST_ASSERT_EQUAL_MEMORY("./雪", out.data() + 76, 6);
    TEST_ASSERT_EQUAL_UINT(0, cpio_prefix(*start, std::span(out).first(prefix - 1)));
    const auto suffix = cpio_suffix(*start, out);
    TEST_ASSERT_EQUAL_UINT(427, suffix);  // 82-byte prefix + 3-byte file + suffix = 512
    TEST_ASSERT_EQUAL_MEMORY("070707", out.data(), 6);
    TEST_ASSERT_EQUAL_MEMORY("00001300000000000TRAILER!!!", out.data() + 59, 28);
    TEST_ASSERT_TRUE(std::all_of(out.begin() + 87, out.begin() + suffix, [](auto b){ return b == 0; }));
    TEST_ASSERT_EQUAL_UINT(0, cpio_suffix(*start, std::span(out).first(suffix - 1)));
}

void test_dvzip_stored_block_limits() {
    using bridge::send_wire::stored_chunk;
    std::vector<uint8_t> body(65537, 0x5a), wire(65552);
    const std::span<const uint8_t> bytes(body);
    TEST_ASSERT_EQUAL_UINT(0, stored_chunk({}, wire));
    constexpr uint8_t tiny[]{'5','\r','\n',0x80,0,0,1,0x5a,'\r','\n'};
    TEST_ASSERT_EQUAL_UINT(sizeof(tiny), stored_chunk(bytes.first(1), wire));
    TEST_ASSERT_EQUAL_MEMORY(tiny, wire.data(), sizeof(tiny));
    const auto n = stored_chunk(bytes.first(65536), wire);
    TEST_ASSERT_EQUAL_UINT(65549, n);
    constexpr uint8_t header[]{'1','0','0','0','4','\r','\n',0x80,1,0,0};
    TEST_ASSERT_EQUAL_MEMORY(header, wire.data(), sizeof(header));
    TEST_ASSERT_EQUAL_MEMORY(body.data(), wire.data() + 11, 65536);
    TEST_ASSERT_EQUAL_MEMORY("\r\n", wire.data() + n - 2, 2);
    TEST_ASSERT_EQUAL_UINT(0, stored_chunk(bytes.first(65536), std::span(wire).first(n - 1)));
    TEST_ASSERT_EQUAL_UINT(0, stored_chunk(bytes, wire));
}

void test_awdl_channel_switch_window() {
    using namespace bridge::awdl;
    const Timeline clock{1'000'000, 0};
    // Match the real Apple active schedule: 5 GHz run -> 44 -> isolated 2.4 GHz ch 6 -> 149.
    const Channels active{149, 149, 149, 149, 149, 149, 44, 44, 6, 149, 149, 149, 149, 149, 44, 44};
    // Continuing slot (sl=0 -> sl=1, both ch 149): open all the way with full pipeline depth.
    TEST_ASSERT_TRUE(clock.can_send(active, clock.origin_us + eaw_us - 1000, 149));
    TEST_ASSERT_EQUAL_UINT(4, clock.tx_limit(active, clock.origin_us + eaw_us - 1000, 149, 4));
    // Pre-switch 5 GHz slot (sl=5 ch 149 -> sl=6 ch 44): tapers to 1, then stops before tail_guard_5g_us.
    const int64_t sl5 = clock.origin_us + 5 * eaw_us;
    TEST_ASSERT_EQUAL_UINT(4, clock.tx_limit(active, sl5 + eaw_us - 20'000, 149, 4));
    TEST_ASSERT_EQUAL_UINT(1, clock.tx_limit(active, sl5 + eaw_us - 13'000, 149, 4));
    TEST_ASSERT_FALSE(clock.can_send(active, sl5 + eaw_us - 4'000, 149));
    TEST_ASSERT_EQUAL_UINT(0, clock.tx_limit(active, sl5 + eaw_us - 4'000, 149, 4));
    // Isolated 2.4 GHz slot (sl=8 ch 6 -> sl=9 ch 149): single-flight and wider tail guard.
    const int64_t sl8 = clock.origin_us + 8 * eaw_us;
    TEST_ASSERT_TRUE(clock.can_send(active, sl8 + guard_us, 6));
    TEST_ASSERT_EQUAL_UINT(1, clock.tx_limit(active, sl8 + guard_us, 6, 4));
    TEST_ASSERT_FALSE(clock.can_send(active, sl8 + eaw_us - 15'000, 6));
    TEST_ASSERT_EQUAL_UINT(0, clock.tx_limit(active, sl8 + eaw_us - 15'000, 6, 4));
    // Destination clock overrides a phase-shifted sync neighbor during active slots,
    // and falls back to the sync schedule on destination unavailable (0) slots.
    Peer dest{};
    dest.clock = Timeline{clock.origin_us + 8'000, 0};
    dest.clock_us = dest.sequence_us = clock.origin_us;
    dest.channels = Channels{149, 0, 149, 149, 149, 149, 44, 44, 6, 149, 149, 149, 149, 149, 44, 44};
    const Channels sync_ch{44, 44, 149, 44, 44, 44, 44, 44, 6, 44, 149, 44, 44, 44, 44, 44};
    // At sync sl=1 + 2ms, dest is still in sl=0 (phase = eaw_us - 6ms, inside tail_guard_5g_us).
    const int64_t boundary_t = clock.origin_us + eaw_us + 2'000;
    const auto w_dest = radio_window(clock, sync_ch, &dest, boundary_t, 4);
    TEST_ASSERT_EQUAL_UINT8(149, w_dest.channel);
    TEST_ASSERT_FALSE(w_dest.can_send);
    TEST_ASSERT_EQUAL_UINT(0, w_dest.tx_limit);
    // Once dest enters its unavailable sl=1 (ch=0), fall back to sync schedule (ch=44).
    const int64_t idle_t = dest.clock.origin_us + eaw_us + 10'000;
    const auto w_fallback = radio_window(clock, sync_ch, &dest, idle_t, 4);
    TEST_ASSERT_EQUAL_UINT8(44, w_fallback.channel);
    TEST_ASSERT_TRUE(w_fallback.can_send);
    TEST_ASSERT_EQUAL_UINT(4, w_fallback.tx_limit);
    // Non-social non-DFS 5 GHz channel (ch 48) is followed at full depth; DFS ch 52 falls back.
    dest.channels[6] = 48;
    dest.channels[7] = 52;
    const auto w_48 = radio_window(clock, sync_ch, &dest, dest.clock.origin_us + 6 * eaw_us + guard_us, 4);
    TEST_ASSERT_EQUAL_UINT8(48, w_48.channel);
    TEST_ASSERT_TRUE(w_48.can_send);
    TEST_ASSERT_EQUAL_UINT(4, w_48.tx_limit);
    const auto w_dfs = radio_window(clock, sync_ch, &dest, dest.clock.origin_us + 7 * eaw_us + guard_us, 4);
    TEST_ASSERT_EQUAL_UINT8(44, w_dfs.channel);
    TEST_ASSERT_TRUE(w_dfs.can_send);
}

}  // namespace

void run_protocol_tests() {
    RUN_TEST(test_v2_single_byte_resynchronization);
    RUN_TEST(test_v2_payload_limit);
    RUN_TEST(test_owl_election_order_and_loop_rejection);
    RUN_TEST(test_awdl_channel_switch_window);
    RUN_TEST(test_mdns_compression_boundaries);
    RUN_TEST(test_mdns_goodbye_grace_and_refresh);
    RUN_TEST(test_ask_object_offsets_and_references);
    RUN_TEST(test_ask_body_size_limit);
    RUN_TEST(test_ask_file_size_overflow);
    RUN_TEST(test_send_utf8_filename_bounds);
    RUN_TEST(test_ask_utf16be_filename);
    RUN_TEST(test_receive_authorization_wire);
    RUN_TEST(test_odc_header_filename_and_padding);
    RUN_TEST(test_dvzip_stored_block_limits);
}
