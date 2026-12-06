#include "discovery.hpp"

#include "awdl_net.hpp"
#include "awdl_radio.hpp"
#include "business_log.hpp"
#include "discover_client.hpp"
#include "frame.hpp"
#include "mdns.hpp"
#include "name_store.hpp"
#include "peer_directory.hpp"
#include "usb_transport.hpp"

#include <algorithm>
#include <cstring>

#include "esp_attr.h"
#include "esp_mac.h"
#include "esp_timer.h"
#include "freertos/semphr.h"

namespace bridge::discovery {
namespace {

constexpr size_t capacity = 16;
constexpr size_t max_list_size = 1 + capacity * (9 + 80);
constexpr uint64_t initial_browse_ms = 1000;
constexpr uint64_t max_browse_ms = 3'600'000;

EXT_RAM_BSS_ATTR Directory directory;
EXT_RAM_BSS_ATTR std::array<Peer, capacity> current, last_sent;
EXT_RAM_BSS_ATTR std::array<uint8_t, max_list_size> payload;
EXT_RAM_BSS_ATTR std::array<uint8_t, header_size + max_list_size> frame;
size_t last_count;
bool session, published;
uint32_t transfer_lease, last_lease;
uint64_t next_browse, browse_interval, force_window;
uint32_t force_round;

struct Candidate {
    Mac mac{};
    uint64_t next_attempt{};
    uint32_t round{};
    unsigned forced_attempts{};
    bool reported{};
};
std::array<Candidate, capacity> candidates;
Mac looking_up;
StaticSemaphore_t lock_storage;
SemaphoreHandle_t mutex;

class Guard {
public:
    Guard() { xSemaphoreTake(mutex, portMAX_DELAY); }
    ~Guard() { xSemaphoreGive(mutex); }
};

uint64_t now_ms() { return esp_timer_get_time() / 1000; }

void stop_lookup() {
    discover_client::cancel();
    looking_up = {};
}

void resolve(void*, std::string_view label, uint8_t flag) {
    mdns::resolve(label, flag);
}

void observe(const Mac& mac, std::span<const uint8_t> packet, uint64_t received_ms) {
    directory.observe(mac, packet, received_ms, session && !transfer_lease ? resolve : nullptr);
}

bool has_legacy_service(std::span<const Peer> peers, const Mac& mac) {
    return std::any_of(peers.begin(), peers.end(), [&](const Peer& p) { return (p.flags & 1) && p.mac == mac; });
}

bool complete_lookup(std::span<const Peer> peers, uint64_t now) {
    if (looking_up == Mac{}) return false;
    if (!has_legacy_service(peers, looking_up)) {
        stop_lookup();
        return false;
    }
    discover_client::Result result;
    if (!discover_client::poll(result)) return false;
    looking_up = {};
    if (!result.name[0]) {
        AD_LOGI(LogModule::mdns, "Name lookup failed " MACSTR, MAC2STR(result.mac.data()));
        return false;
    }
    for (auto& c : candidates) {
        if (c.mac == result.mac) c.forced_attempts = 0;
    }
    directory.remember(result.mac, result.name.data(), now);
    AD_LOGI(LogModule::mdns, "Name lookup finished " MACSTR, MAC2STR(result.mac.data()));
    return true;
}

void schedule_names(std::span<const Peer> peers, uint64_t now) {
    for (auto& c : candidates) {
        if (c.mac != Mac{} && !has_legacy_service(peers, c.mac)) c = {};
    }
    for (const auto& peer : peers) {
        if (!(peer.flags & 1)) continue;
        auto c = std::find_if(candidates.begin(), candidates.end(),
                              [&](const Candidate& slot) { return slot.mac == peer.mac; });
        if (c == candidates.end()) {
            c = std::find_if(candidates.begin(), candidates.end(),
                             [](const Candidate& slot) { return slot.mac == Mac{}; });
            if (c == candidates.end()) continue;
            c->mac = peer.mac;
            if (now < force_window) c->forced_attempts = 2;
            c->round = force_round;
        }
        if (peer.resolved && !c->reported) {
            AD_LOGD(LogModule::mdns, "Name cache hit " MACSTR, MAC2STR(peer.mac.data()));
            c->reported = true;
        }
        if (c->round != force_round) {
            c->round = force_round;
            c->forced_attempts = 2;
            c->next_attempt = 0;
        }
        if (looking_up != Mac{} || (peer.resolved && !c->forced_attempts) || now < c->next_attempt)
            continue;
        c->next_attempt = now + 15'000;
        if (!discover_client::start(peer.mac, awdl::net::link_local(peer.mac), peer.port)) continue;
        looking_up = peer.mac;
        c->reported = true;
        if (c->forced_attempts) --c->forced_attempts;
        AD_LOGI(LogModule::mdns, "Name lookup started " MACSTR, MAC2STR(peer.mac.data()));
    }
}

void publish(std::span<const Peer> peers) {
    const bool unchanged = published && last_count == peers.size() &&
        std::equal(peers.begin(), peers.end(), last_sent.begin(), [](const Peer& a, const Peer& b) {
            return a.mac == b.mac && std::strcmp(a.name.data(), b.name.data()) == 0;
        });
    if (unchanged) return;
    size_t size = 0;
    payload[size++] = static_cast<uint8_t>(peers.size());
    for (const auto& p : peers) {
        std::memcpy(payload.data() + size, p.mac.data(), p.mac.size());
        size += p.mac.size();
        int8_t rssi = -128;
        awdl::peer_signal(p.mac, rssi);
        payload[size++] = static_cast<uint8_t>(rssi);
        payload[size++] = p.flags;
        const auto length = std::strlen(p.name.data());
        payload[size++] = static_cast<uint8_t>(length);
        std::memcpy(payload.data() + size, p.name.data(), length);
        size += length;
    }
    const auto bytes = encode_frame({Type::peer_list, 0, std::span(payload).first(size)}, frame);
    if (bytes && usb::write_frame(std::span(frame).first(bytes), pdMS_TO_TICKS(20))) {
        std::copy(peers.begin(), peers.end(), last_sent.begin());
        last_count = peers.size();
        published = true;
    }
}

void update() {
    mdns::drain(observe);
    const auto now = now_ms();
    auto peers = std::span(current).first(directory.snapshot(current, now));
    health::set_peer_count(static_cast<uint8_t>(peers.size()));
    if (!transfer_lease) flush_names(directory, now);
    if (!session || transfer_lease) return;
    if (complete_lookup(peers, now)) {
        directory.snapshot(current, now);
    }
    schedule_names(peers, now);
    publish(peers);

    const bool renew = directory.refresh_due(now, resolve);
    if (now >= next_browse || renew) {
        mdns::browse();
        if (now >= next_browse) {
            next_browse = now + browse_interval;
            browse_interval = std::min(max_browse_ms, 2 * browse_interval);
        }
    }
}

}  // namespace

void init() {
    mutex = xSemaphoreCreateMutexStatic(&lock_storage);
    restore_names(directory);
}

void open() {
    Guard guard;
    session = true;
    published = false;
    next_browse = 0;
    browse_interval = initial_browse_ms;
    update();
}

void close() {
    Guard guard;
    session = false;
    transfer_lease = 0;
    health::set_active_transfer(health::TransferActivity::idle);
    stop_lookup();
    candidates = {};
    force_window = 0;
}

bool refresh(bool force_names) {
    Guard guard;
    if (!session || transfer_lease) return false;
    next_browse = 0;
    browse_interval = initial_browse_ms;
    if (force_names) {
        ++force_round;
        force_window = now_ms() + 5000;
    }
    return true;
}

void poll() {
    Guard guard;
    update();
}

uint32_t acquire_transfer(health::TransferActivity activity) {
    Guard guard;
    if (!session || transfer_lease || activity == health::TransferActivity::idle) return 0;
    if (++last_lease == 0) ++last_lease;
    transfer_lease = last_lease;
    for (auto& c : candidates) {
        if (looking_up != Mac{} && c.mac == looking_up) {
            c.next_attempt = 0;
            c.forced_attempts = 1;
        }
    }
    stop_lookup();
    health::set_active_transfer(activity);
    return transfer_lease;
}

void release_transfer(uint32_t lease) {
    Guard guard;
    if (!lease || transfer_lease != lease) return;
    transfer_lease = 0;
    next_browse = 0;
    browse_interval = initial_browse_ms;
    health::set_active_transfer(health::TransferActivity::idle);
}

}  // namespace bridge::discovery
