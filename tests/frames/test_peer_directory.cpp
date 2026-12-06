#include "peer_directory.hpp"

#ifdef NDEBUG
#undef NDEBUG
#endif
#include <algorithm>
#include <cassert>
#include <string>
#include <vector>

using namespace bridge::discovery;
using Bytes = std::vector<uint8_t>;

namespace {
constexpr Mac mac{0x5e,0xe3,0x91,0xe4,0x4e,0x37};
constexpr std::string_view legacy = "_airdrop._tcp.local";
constexpr std::string_view prepair = "_appsvcprepair._tcp.local";

Bytes name(std::string_view value) {
    Bytes result;
    while (!value.empty()) {
        auto label = value.substr(0, value.find('.'));
        result.push_back(static_cast<uint8_t>(label.size()));
        result.insert(result.end(), label.begin(), label.end());
        value.remove_prefix(std::min(value.size(), label.size() + 1));
    }
    result.push_back(0);
    return result;
}

Bytes response() { return {0,0,0x84,0,0,0,0,0,0,0,0,0}; }

void record(Bytes& packet, const Bytes& owner, uint8_t type, uint8_t ttl, const Bytes& data) {
    ++packet[7];
    packet.insert(packet.end(), owner.begin(), owner.end());
    packet.insert(packet.end(), {0,type,0x80,1,0,0,0,ttl,0,static_cast<uint8_t>(data.size())});
    packet.insert(packet.end(), data.begin(), data.end());
}

Bytes ptr(std::string_view service, char label, uint8_t ttl) {
    Bytes packet = response();
    record(packet, name(service), 12, ttl, {1,static_cast<uint8_t>(label),0xc0,12});
    return packet;
}

void legacy_ptr_controls_presence_and_refresh() {
    Directory peers;
    std::array<Peer,16> list;
    assert(peers.observe(mac, ptr(legacy,'A',10), 100));
    assert(peers.snapshot(list, 101) == 1);
    assert(list[0].mac == mac && list[0].flags == 1 && list[0].port == 8770);
    assert(peers.observe(mac, ptr(legacy,'a',10), 9000));
    assert(peers.snapshot(list, 10100) == 1);
    assert(peers.snapshot(list, 19000) == 0);
}

Bytes pairing(std::string_view marker, std::string_view display, uint8_t ttl) {
    Bytes packet = response(), data;
    for (auto text : {marker,display}) {
        data.push_back(static_cast<uint8_t>(text.size()));
        data.insert(data.end(), text.begin(), text.end());
    }
    record(packet, name("X." + std::string(prepair)), 16, ttl, data);
    return packet;
}

void exact_pairing_txt_and_independent_goodbyes() {
    Directory peers;
    std::array<Peer,16> list;
    constexpr auto marker = "sn=com.apple.sharingd.AirDrop";
    peers.observe(mac, ptr(prepair,'x',30), 0);
    peers.observe(mac, pairing("sn=com.apple.sharingd.AirDrop2","dnm=Other",30), 1);
    assert(peers.snapshot(list, 2) == 0);
    peers.observe(mac, pairing(marker,"dnm=野草的 Mac",30), 3);
    peers.observe(mac, ptr(legacy,'a',30), 4);
    peers.observe(mac, ptr(legacy,'b',30), 5);
    assert(peers.snapshot(list, 6) == 1 && list[0].flags == 3);
    assert(std::string_view(list[0].name.data()) == "野草的 Mac" && list[0].resolved);
    peers.observe(mac, ptr(prepair,'x',0), 100);
    assert(peers.snapshot(list, 1099) == 1 && list[0].flags == 3);
    assert(peers.snapshot(list, 1100) == 1 && list[0].flags == 1);
    peers.observe(mac, ptr(legacy,'a',0), 1200);
    assert(peers.snapshot(list, 2200) == 1);
    peers.observe(mac, ptr(legacy,'b',0), 2300);
    peers.observe(mac, ptr(legacy,'b',30), 3200);
    assert(peers.snapshot(list, 3300) == 1);
}

void resolve_only_missing_records_and_renew_before_expiry() {
    Directory peers;
    std::array<Peer,16> list;
    int queries = 0;
    auto resolve = [](void* ptr, std::string_view label, uint8_t flag) {
        assert(label == "X" && flag == 2);
        ++*static_cast<int*>(ptr);
    };
    peers.observe(mac, ptr(prepair,'X',30), 10, resolve, &queries);
    peers.observe(mac, ptr(prepair,'X',30), 20, resolve, &queries);
    assert(queries == 1 && peers.snapshot(list, 21) == 0);
    auto complete = ptr(legacy,'a',10);
    auto target = name("cafebabe-0123-4567-89ab-0123456789ab.local");
    Bytes srv{0,0,0,0,0x23,0x28};
    srv.insert(srv.end(), target.begin(), target.end());
    record(complete, name("a." + std::string(legacy)), 33, 10, srv);
    peers.observe(mac, complete, 100, resolve, &queries);
    assert(queries == 1 && peers.snapshot(list, 101) == 1);
    assert(list[0].port == 9000 && !list[0].resolved && list[0].name[0] == 0);
    assert(!peers.refresh_due(8099));
    assert(peers.refresh_due(8100) && !peers.refresh_due(8101));
    assert(peers.refresh_due(8600));
    peers.observe(mac, complete, 8700);
    assert(!peers.refresh_due(9500));
}

void restored_names_survive_weak_or_repeated_announcements() {
    Directory peers;
    std::array<Peer,16> list;
    NameImage flash{};
    auto save = [](void* data, const NameImage& image) { *static_cast<NameImage*>(data) = image; return true; };
    peers.remember(mac, "办公室的 Mac", 10);
    peers.remember(mac, "办公室的 Mac", 4000);
    assert(!peers.persist(5009, save, &flash));
    assert(peers.persist(5010, save, &flash));
    Directory reboot;
    reboot.restore(flash);
    assert(reboot.snapshot(list, 1) == 0);
    auto packet = ptr(legacy, 'a', 120);
    auto target = name("ordinary-host.local");
    Bytes srv{0,0,0,0,0x22,0x42};
    srv.insert(srv.end(), target.begin(), target.end());
    record(packet, name("a." + std::string(legacy)), 33, 10, srv);
    reboot.observe(mac, packet, 2);
    assert(reboot.snapshot(list, 3) == 1 && list[0].resolved);
    assert(std::string_view(list[0].name.data()) == "办公室的 Mac");
    reboot.remember(mac, "办公室的 Mac", 4);
    reboot.remember(mac, "cafebabe-0123-4567-89ab-0123456789ab", 5);
    reboot.remember(mac, std::string_view("bad\0name",8), 6);
    reboot.remember(mac, std::string_view("\xED\xA0\x80",3), 7);
    reboot.remember(mac, "    ", 8);
    assert(!reboot.persist(30000, save, &flash));
    reboot.remember(mac, "改名了", 30100);
    assert(reboot.persist(35100, save, &flash));
}

void snapshots_preserve_lru_order_from_actual_peer_use() {
    Directory peers;
    std::array<Peer,16> list;
    const auto packet = ptr(legacy, 'a', 120);
    auto other = mac;
    for (uint8_t i = 0; i < 16; ++i) {
        other[5] = i;
        peers.remember(other, "known", i);
        peers.observe(other, packet, i);
    }
    other[5] = 0;
    peers.observe(other, packet, 20);
    assert(peers.snapshot(list, 30) == 16);
    other[5] = 16;
    peers.remember(other, "new", 40);
    assert(peers.snapshot(list, 41) == 16);
    assert(list[0].resolved && !list[1].resolved);
}

void lost_resolution_is_retried_and_pairing_txt_renewed() {
    Directory peers;
    int queries = 0;
    auto count = [](void* ctx, std::string_view label, uint8_t flag) {
        assert(label == "X" && flag == 2);
        ++*static_cast<int*>(ctx);
    };
    peers.observe(mac, ptr(prepair, 'X', 60), 100, count, &queries);
    peers.refresh_due(1099, count, &queries);
    assert(queries == 1);
    peers.refresh_due(1100, count, &queries);
    assert(queries == 2);
    peers.observe(mac, pairing("sn=com.apple.sharingd.AirDrop","dnm=Mac",30), 2000);
    assert(!peers.refresh_due(25999, count, &queries) && queries == 2);
    assert(peers.refresh_due(26000, count, &queries) && queries == 3);
}

void long_pairing_name_ends_at_a_utf8_boundary_and_supersedes_tls() {
    Directory peers;
    std::array<Peer,1> list;
    std::string display;
    for (int i = 0; i < 27; ++i) display += "草";
    peers.observe(mac, pairing("sn=com.apple.sharingd.AirDrop", "dnm=" + display, 30), 10);
    peers.remember(mac, "Fallback", 20);
    assert(peers.snapshot(list, 30) == 1 && list[0].resolved);
    assert(std::string_view(list[0].name.data()) == display.substr(0,78));
}

void malformed_responses_leave_the_directory_unchanged() {
    Directory peers;
    std::array<Peer,1> list;
    auto packet = ptr(legacy, 'a', 20);
    record(packet, name("x." + std::string(prepair)), 16, 20, {4,'d','n','m'});
    assert(!peers.observe(mac, packet, 10));
    assert(peers.snapshot(list, 11) == 0);
    auto loop = ptr(legacy, 'a', 20);
    loop.back() = static_cast<uint8_t>(loop.size() - 2);
    assert(!peers.observe(mac, loop, 12));
    auto query = ptr(legacy, 'a', 20);
    query[2] = 0;
    assert(!peers.observe(mac, query, 13));
    peers.observe(mac, ptr(legacy, 'a', 0), 14);
    assert(peers.snapshot(list, 15) == 0);
}

void failed_flash_write_retries_the_latest_name_after_backoff() {
    Directory peers;
    peers.remember(mac, "first", 10);
    int writes = 0;
    auto write = [](void* ctx, const NameImage& image) {
        auto& writes = *static_cast<int*>(ctx);
        if (++writes == 1) return false;
        assert(std::string_view(image.front().name.data()) == "latest");
        return true;
    };
    assert(!peers.persist(5010, write, &writes) && writes == 1);
    peers.remember(mac, "latest", 5011);
    assert(!peers.persist(35009, write, &writes) && writes == 1);
    assert(peers.persist(35010, write, &writes) && writes == 2);
    assert(!peers.persist(100000, write, &writes) && writes == 2);
}
}

int main() {
    legacy_ptr_controls_presence_and_refresh();
    exact_pairing_txt_and_independent_goodbyes();
    resolve_only_missing_records_and_renew_before_expiry();
    restored_names_survive_weak_or_repeated_announcements();
    snapshots_preserve_lru_order_from_actual_peer_use();
    lost_resolution_is_retried_and_pairing_txt_renewed();
    long_pairing_name_ends_at_a_utf8_boundary_and_supersedes_tls();
    malformed_responses_leave_the_directory_unchanged();
    failed_flash_write_retries_the_latest_name_after_backoff();
}
