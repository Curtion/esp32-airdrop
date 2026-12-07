#include "awdl_radio.hpp"

#include "awdl_net.hpp"
#include "awdl_schedule.hpp"
#include "business_log.hpp"
#include "health.hpp"

#include <algorithm>
#include <atomic>
#include <cstring>
#include <string_view>

#include "esp_attr.h"
#include "esp_check.h"
#include "esp_event.h"
#include "esp_mac.h"
#include "esp_netif.h"
#include "esp_timer.h"
#include "esp_wifi.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "nvs_flash.h"
#include "sdkconfig.h"

namespace bridge::awdl {
namespace {

constexpr size_t peer_limit = 8;
constexpr size_t pipeline_depth = 8;
#if CONFIG_AWDL_FILL_IDLE_SLOTS
constexpr bool fill_idle = true;
#else
constexpr bool fill_idle = false;
#endif
constexpr std::string_view country = CONFIG_AWDL_COUNTRY_CODE;
static_assert(country.size() == 2);
static_assert(CONFIG_LWIP_IPV6_ND6_NUM_NEIGHBORS >= peer_limit);

// Each ring has one producer (Wi-Fi or tcpip) and one consumer (radio task).
// Publish after copying, and release only when the consumer finishes with the slot.
template<class T>
struct Ring {
    std::span<T> slots;
    std::atomic<unsigned> read{}, write{};
    T* reserve() {
        const unsigned i = write.load(std::memory_order_relaxed);
        return i - read.load(std::memory_order_acquire) == slots.size() ? nullptr : &slots[i % slots.size()];
    }
    void publish() { write.fetch_add(1, std::memory_order_release); }
    T* front() {
        const unsigned i = read.load(std::memory_order_relaxed);
        return i == write.load(std::memory_order_acquire) ? nullptr : &slots[i % slots.size()];
    }
    void pop() { read.fetch_add(1, std::memory_order_release); }
};

struct Rx {
    std::array<uint8_t, 11454> bytes;  // Includes room for a complete QoS A-MSDU.
    int64_t time;
    uint16_t length;
    int8_t rssi;
    bool action;
};
struct Tx {
    Mac destination;
    std::array<uint8_t, 1500> frame;  // 40-byte 802.11+LLC+AWDL header + up to 1460-byte IPv6 in-place.
    uint16_t length;
    int64_t queued_us;
};

// Keep atomic indices internal on C5. External PSRAM holds only packet storage.
EXT_RAM_BSS_ATTR std::array<Rx, 64> rx_buffers;
EXT_RAM_BSS_ATTR std::array<Tx, 128> tx_buffers;
EXT_RAM_BSS_ATTR std::array<Tx, 8> group_buffers;
Ring<Rx> incoming{rx_buffers};
Ring<Tx> outgoing{tx_buffers};
Ring<Tx> multicast{group_buffers};

Mac self;
std::array<Peer, peer_limit> peers;
std::array<Mac, peer_limit> neighbors;
struct Signal { Mac mac; int8_t rssi; };
std::array<Signal, peer_limit> signals;
portMUX_TYPE signal_lock = portMUX_INITIALIZER_UNLOCKED;

TaskHandle_t radio_task;
esp_timer_handle_t slot_timer;
std::atomic<int64_t> timer_deadline_us{};
Timeline local_clock;
Mac last_destination;
Mac sync_neighbor;
int64_t destination_us{}, ready_us{}, retry_us{}, advertise_us{}, next_neighbors_us{};
bool radio_valid{}, peers_dirty{true};
uint8_t channel{};
uint16_t sequence{}, data_sequence{};
unsigned advertisements{};
const Peer* cached_sync{};
Channels cached_channels{};
size_t cached_slot{16};
Mac cached_dest_mac{};
AllowedChannels allowed_channels{};
std::atomic<unsigned> outstanding{}, stats_channel_sync{};
std::atomic<uint32_t> unicast_ok{}, unicast_failed{};

// Adaptive HT20 TX rate ladder for unicast data; control/multicast stay at MCS0_LGI.
constexpr std::array<wifi_phy_rate_t, 7> data_rates{
    WIFI_PHY_RATE_MCS0_LGI, WIFI_PHY_RATE_MCS2_LGI, WIFI_PHY_RATE_MCS4_LGI,
    WIFI_PHY_RATE_MCS5_LGI, WIFI_PHY_RATE_MCS6_LGI, WIFI_PHY_RATE_MCS7_LGI,
    WIFI_PHY_RATE_MCS7_SGI,
};
std::atomic<unsigned> rate_index{data_rates.size() - 1};
std::atomic<unsigned> rate_ok_streak{}, rate_fail_streak{};
wifi_phy_rate_t configured_rate = WIFI_PHY_RATE_MCS0_LGI;

bool apply_tx_rate(wifi_phy_rate_t desired) {
    if (desired == configured_rate) return true;
    // Wait for in-flight frames at the previous rate to avoid mixing control/data rates.
    if (outstanding.load() != 0) return false;
    wifi_tx_rate_config_t cfg{};
    cfg.phymode = WIFI_PHY_MODE_HT20;
    cfg.rate = desired;
    if (esp_wifi_config_80211_tx(WIFI_IF_STA, &cfg) == ESP_OK) {
        configured_rate = desired;
        return true;
    }
    return false;
}

Peer* find_peer(const Mac& mac) {
    for (auto& p : peers) if (p.seen_us && p.mac == mac) return &p;
    return nullptr;
}

void note_action(const Action& action, const Rx& rx) {
    auto* peer = find_peer(action.source);
    if (!peer) {
        peer = &*std::min_element(peers.begin(), peers.end(),
            [](const Peer& a, const Peer& b) { return a.seen_us < b.seen_us; });
        // A full table retains active neighbors until an entry actually expires.
        if (peer->seen_us && rx.time - peer->seen_us < peer_lifetime_us) return;
        *peer = {};
    }
    peer->observe(action, rx.time, rx.rssi);
    peers_dirty = true;
}

void note_ipv6(void*, const Mac& dst, const Mac& src, std::span<const uint8_t> ipv6) {
    net::receive(dst, src, ipv6);
}

void capture(void* buffer, wifi_promiscuous_pkt_type_t type) {
    if (type != WIFI_PKT_DATA && type != WIFI_PKT_MGMT) return;
    const auto* packet = static_cast<const wifi_promiscuous_pkt_t*>(buffer);
    const size_t length_with_fcs = packet->rx_ctrl.sig_len;
    if (packet->rx_ctrl.rx_state || length_with_fcs < 28) return;
    const size_t length = length_with_fcs - 4;
    if (packet->rx_ctrl.dump_len && packet->rx_ctrl.dump_len < length) return;
    constexpr Mac bssid{0x00, 0x25, 0x00, 0xff, 0x94, 0x73};
    const auto* bytes = packet->payload;
    if (length > rx_buffers.front().bytes.size() ||
        std::memcmp(bytes + 16, bssid.data(), 6) != 0 ||
        (type == WIFI_PKT_MGMT && bytes[0] != 0xd0)) return;
    auto* rx = incoming.reserve();
    if (!rx) return;
    rx->time = esp_timer_get_time();
    rx->action = type == WIFI_PKT_MGMT;
    rx->rssi = packet->rx_ctrl.rssi;
    rx->length = length;
    std::memcpy(rx->bytes.data(), bytes, length);
    incoming.publish();
    xTaskNotifyGive(radio_task);
}

esp_err_t queue_ipv6(const Mac& destination, std::span<const uint8_t> ipv6) {
    if (ipv6.size() < 40 || ipv6.size() > 1460) return ESP_ERR_INVALID_SIZE;
    auto& queue = destination[0] & 1 ? multicast : outgoing;
    auto* tx = queue.reserve();
    if (!tx) return ESP_ERR_NO_MEM;
    tx->destination = destination;
    tx->queued_us = esp_timer_get_time();
    tx->length = ipv6.size();
    std::memcpy(tx->frame.data() + 40, ipv6.data(), ipv6.size());
    queue.publish();
    if (radio_task) xTaskNotifyGive(radio_task);
    return ESP_OK;
}

void tx_done(const esp_80211_tx_info_t* info) {
    if (info && info->des_addr && !(info->des_addr[0] & 1)) {
        if (info->tx_status == WIFI_SEND_SUCCESS) {
            ++unicast_ok;
            rate_fail_streak.store(0, std::memory_order_relaxed);
            const unsigned ok = rate_ok_streak.fetch_add(1, std::memory_order_relaxed) + 1;
            const unsigned idx = rate_index.load(std::memory_order_relaxed);
            if (ok >= 64 && idx + 1 < data_rates.size()) {
                rate_index.store(idx + 1, std::memory_order_relaxed);
                rate_ok_streak.store(0, std::memory_order_relaxed);
            }
        } else {
            ++unicast_failed;
            rate_ok_streak.store(0, std::memory_order_relaxed);
            const unsigned fail = rate_fail_streak.fetch_add(1, std::memory_order_relaxed) + 1;
            const unsigned idx = rate_index.load(std::memory_order_relaxed);
            if (fail >= 3 && idx > 0) {
                rate_index.store(idx - 1, std::memory_order_relaxed);
                rate_fail_streak.store(0, std::memory_order_relaxed);
            }
        }
    }
    // This is the sole user of the raw TX interface; all frame types hold a slot.
    outstanding.fetch_sub(1);
    xTaskNotifyGive(radio_task);
}

bool submit(std::span<const uint8_t> frame) {
    if (frame.empty() || outstanding.load() >= pipeline_depth) return false;
    outstanding.fetch_add(1);
    if (esp_wifi_80211_tx(WIFI_IF_STA, frame.data(), frame.size(), false) != ESP_OK) {
        outstanding.fetch_sub(1);
        return false;
    }
    ++sequence;
    return true;
}

void maintain_peers(int64_t now) {
    std::array<Signal, peer_limit> current{};
    for (size_t i = 0; i < peers.size(); ++i) {
        auto& p = peers[i];
        if (p.seen_us && now - p.seen_us >= peer_lifetime_us) p = {};
        if (p.seen_us) current[i] = {p.mac, p.rssi};
        // Bind ND only after recognizing a normal AWDL neighbor and its clock.
        const Mac desired = p.mif && p.fresh_schedule(now) ? p.mac : Mac{};
        if (neighbors[i] == desired) continue;
        if (neighbors[i] != Mac{} && net::remove_peer(neighbors[i]) != ESP_OK) continue;
        neighbors[i] = {};
        if (desired != Mac{} && net::add_peer(desired) == ESP_OK) neighbors[i] = desired;
    }
    portENTER_CRITICAL(&signal_lock);
    signals = current;
    portEXIT_CRITICAL(&signal_lock);
    next_neighbors_us = now + 100'000;
    peers_dirty = true;
}

bool update_channel(uint8_t target, int64_t now) {
    if (!target || (radio_valid && channel == target) || outstanding.load() || now < retry_us) return false;
    const auto result = esp_wifi_set_channel(target, WIFI_SECOND_CHAN_NONE);
    const auto finished = esp_timer_get_time();
    if (result == ESP_OK) {
        radio_valid = true;
        channel = target;
        ready_us = finished + guard_us;
        return false;
    }
    if (result == ESP_ERR_INVALID_ARG) {
        allowed_channels.disallow(target);
        peers_dirty = true;
        AD_LOGW(LogModule::awdl, "Channel %u rejected (%s), disabling", target, esp_err_to_name(result));
        return true;
    }
    radio_valid = false;
    retry_us = finished + 100'000;
    AD_LOGW(LogModule::awdl, "Channel %u: %s", target, esp_err_to_name(result));
    return false;
}

void radio_step() {
    // Bound each pass even if more frames arrive while processing a burst.
    for (size_t i = 0; i < rx_buffers.size(); ++i) {
        auto* rx = incoming.front();
        if (!rx) break;
        const auto frame = std::span(rx->bytes).first(rx->length);
        if (rx->action) {
            if (auto action = decode_action(frame, self)) note_action(*action, *rx);
        } else {
            decode_data(frame, self, note_ipv6, nullptr);
        }
        incoming.pop();
    }
    auto now = esp_timer_get_time();
    if (now >= next_neighbors_us) maintain_peers(now);
    now = esp_timer_get_time();
    if (const auto* tx = outgoing.front()) {
        if (last_destination != tx->destination) peers_dirty = true;
        last_destination = tx->destination;
        destination_us = now;
    }
    const auto* dest = destination_us && now - destination_us < peer_lifetime_us
                       ? find_peer(last_destination) : nullptr;
#if CONFIG_AWDL_FORCE_MASTER
    const Peer* sync = nullptr;
#else
    if (peers_dirty) cached_sync = select_sync(self, peers, now);
    const Peer* sync = cached_sync;
#endif
    const auto& clock = sync ? sync->clock : local_clock;
    const Mac next_sync = sync ? sync->mac : Mac{};
    if (next_sync != sync_neighbor) {
        if (sync) {
            AD_LOGI(LogModule::awdl, "AWDL synchronized via " MACSTR, MAC2STR(next_sync.data()));
        } else {
            AD_LOGI(LogModule::awdl, "AWDL synchronization expired");
        }
        sync_neighbor = next_sync;
        peers_dirty = true;
    }
    // Use the synchronization neighbor's advertised multicast channel even
    // when unicast traffic most recently followed another neighbor's schedule.
    const bool group_window = multicast.front() && (!sync || clock.multicast_slot(sync->channels, now, allowed_channels));
    const Peer* sched_dest = group_window ? nullptr : dest;
    const size_t cur_slot = clock.slot(now);
    const Mac sched_mac = sched_dest ? sched_dest->mac : Mac{};
    if (peers_dirty || cur_slot != cached_slot || sched_mac != cached_dest_mac) {
        cached_channels = local_channels(clock, sync, sched_dest, now, fill_idle, allowed_channels);
        cached_slot = cur_slot;
        cached_dest_mac = sched_mac;
        peers_dirty = false;
    }
    auto window = radio_window(clock, cached_channels, sched_dest, now, pipeline_depth, allowed_channels);
    if (update_channel(window.channel, now)) {
        cached_channels = local_channels(clock, sync, sched_dest, now, fill_idle, allowed_channels);
        peers_dirty = false;
        window = radio_window(clock, cached_channels, sched_dest, now, pipeline_depth, allowed_channels);
        update_channel(window.channel, now);
    }
    const Channels& channels = cached_channels;
    stats_channel_sync.store(channel | (sync ? 0x100u : 0u));

    auto arm_timer = [&](int64_t cur_now) {
        if (!slot_timer) return;
        const auto& active_clock = (sched_dest && sched_dest->fresh_schedule(cur_now)) ? sched_dest->clock : clock;
        const int64_t phase = cur_now >= active_clock.origin_us ? (cur_now - active_clock.origin_us) % eaw_us : 0;
        int64_t next_us = cur_now + (eaw_us - phase);
        if (ready_us > cur_now && ready_us < next_us) next_us = ready_us;
        if (advertise_us > cur_now && advertise_us < next_us) next_us = advertise_us;
        if (next_neighbors_us > cur_now && next_neighbors_us < next_us) next_us = next_neighbors_us;
        if (retry_us > cur_now && retry_us < next_us) next_us = retry_us;
        // Wake shortly after a head guard expires when unicast packets are queued.
        if (outgoing.front() && phase < guard_us) {
            const int64_t open_us = cur_now + (guard_us - phase);
            if (open_us < next_us) next_us = open_us;
        }
        const int64_t delay_us = std::clamp<int64_t>(next_us - cur_now, 1000, 20'000);
        const int64_t target_us = cur_now + delay_us;
        const int64_t armed_us = timer_deadline_us.load(std::memory_order_acquire);
        if (armed_us == 0 || cur_now >= armed_us || target_us + 250 < armed_us) {
            esp_timer_stop(slot_timer);
            timer_deadline_us.store(target_us, std::memory_order_release);
            esp_timer_start_once(slot_timer, static_cast<uint64_t>(delay_us));
        }
    };

    if (!radio_valid || window.channel != channel || now < ready_us || !window.can_send) {
        arm_timer(esp_timer_get_time());
        return;
    }

    if (now >= advertise_us && outstanding.load() < pipeline_depth &&
        apply_tx_rate(WIFI_PHY_RATE_MCS0_LGI)) {
        std::array<uint8_t, 384> ad_frame;
        Election election{self, self, 0, 0, local_metric, local_metric, 0, true};
        if (sync) {
            election.master_addr = sync->election->master_addr;
            election.sync_addr = sync->mac;
            election.master_metric = sync->election->master_metric;
            election.master_counter = sync->election->master_counter;
            election.height = sync->election->height + 1;
        }
        Advertisement ad{advertisements % 5 == 0 ? ActionKind::mif : ActionKind::psf,
                         self, clock.at(now), channels, election, static_cast<uint32_t>(now),
                         sequence, channel, {country[0], country[1]}, allowed_channels.social_mask()};
        const auto length = encode_action(ad, ad_frame);
        if (submit(std::span(ad_frame).first(length))) {
            ++advertisements;
            // Use the standard 110 TU (~100 ms) action interval once synced to cut
            // rate-switch stalls during bulk transfers; stay at 25 ms while discovering.
            advertise_us = now + (sync ? 100'000 : 25'000);
        }
    }
    for (size_t i = 0; i < window.tx_limit && outstanding.load() < window.tx_limit; ++i) {
        // A multicast packet waiting for a rendezvous must not block TCP.
        const bool send_group = group_window && multicast.front() &&
            (!sync || sync->clock.can_send(sync->channels, now, channel));
        auto& queue = send_group ? multicast : outgoing;
        auto* next = queue.front();
        if (!next) break;
        auto& tx = *next;
        const auto* target_peer = find_peer(tx.destination);
        if (now - tx.queued_us >= peer_lifetime_us) {
            queue.pop();
            continue;
        }
        if (target_peer && target_peer->fresh_schedule(now) &&
            !target_peer->clock.can_send(target_peer->channels, now, channel)) {
            break;
        }
        const unsigned idx = rate_index.load(std::memory_order_relaxed);
        const wifi_phy_rate_t desired_rate = send_group
            ? WIFI_PHY_RATE_MCS0_LGI
            : data_rates[channel <= 14 ? std::min<unsigned>(idx, 3) : idx];
        if (!apply_tx_rate(desired_rate)) break;
        const auto length = encode_data(tx.destination, self, std::span(tx.frame).subspan(40, tx.length),
                                        sequence, data_sequence, tx.frame);
        if (!length) { queue.pop(); continue; }
        if (!submit(std::span(tx.frame).first(length))) break;
        ++data_sequence;
        queue.pop();
    }
    arm_timer(esp_timer_get_time());
}

void run(void*) {
    for (;;) {
        ulTaskNotifyTake(pdTRUE, portMAX_DELAY);
        radio_step();
    }
}

health::RadioStats stats() {
    const auto state = stats_channel_sync.load();
    return {static_cast<uint8_t>(state), bool(state & 0x100), unicast_ok.load(), unicast_failed.load()};
}

}  // namespace

const Mac& local_mac() { return self; }

bool peer_signal(const Mac& peer, int8_t& rssi) {
    if (peer == Mac{}) return false;
    portENTER_CRITICAL(&signal_lock);
    auto entry = std::find_if(signals.begin(), signals.end(), [&](const Signal& s) { return s.mac == peer; });
    const bool found = entry != signals.end();
    if (found) rssi = entry->rssi;
    portEXIT_CRITICAL(&signal_lock);
    return found;
}

esp_err_t init() {
    ESP_RETURN_ON_ERROR(esp_read_mac(self.data(), ESP_MAC_WIFI_STA), "awdl", "Read STA MAC");
    self[0] = (self[0] & 0xfc) | 0x02;
    self[5] ^= 0x5a;
    ESP_RETURN_ON_ERROR(nvs_flash_init(), "awdl", "NVS init");
    ESP_RETURN_ON_ERROR(esp_netif_init(), "awdl", "TCP/IP init");
    ESP_RETURN_ON_ERROR(esp_event_loop_create_default(), "awdl", "Event loop");
    wifi_init_config_t cfg = WIFI_INIT_CONFIG_DEFAULT();
    ESP_RETURN_ON_ERROR(esp_wifi_init(&cfg), "awdl", "Wi-Fi init");
    ESP_RETURN_ON_ERROR(esp_wifi_set_storage(WIFI_STORAGE_RAM), "awdl", "Wi-Fi storage");
    ESP_RETURN_ON_ERROR(esp_wifi_set_mode(WIFI_MODE_STA), "awdl", "STA mode");
    ESP_RETURN_ON_ERROR(esp_wifi_set_mac(WIFI_IF_STA, self.data()), "awdl", "STA MAC");
    ESP_RETURN_ON_ERROR(esp_wifi_start(), "awdl", "Wi-Fi start");
    ESP_RETURN_ON_ERROR(esp_wifi_set_country_code(country.data(), false), "awdl", "Country");
    wifi_country_t regulatory{};
    if (esp_wifi_get_country(&regulatory) == ESP_OK && regulatory.nchan > 0) {
        allowed_channels.limit_2g(regulatory.schan, regulatory.nchan);
    }
    ESP_RETURN_ON_ERROR(esp_wifi_set_band_mode(WIFI_BAND_MODE_AUTO), "awdl", "Dual band");
    ESP_RETURN_ON_ERROR(esp_wifi_set_ps(WIFI_PS_NONE), "awdl", "Power save");
    wifi_tx_rate_config_t rate{};
    rate.phymode = WIFI_PHY_MODE_HT20;
    rate.rate = WIFI_PHY_RATE_MCS0_LGI;
    ESP_RETURN_ON_ERROR(esp_wifi_config_80211_tx(WIFI_IF_STA, &rate), "awdl", "Raw frame rate");
    ESP_RETURN_ON_ERROR(esp_wifi_register_80211_tx_cb(tx_done), "awdl", "TX callback");
    ESP_RETURN_ON_ERROR(net::init(self, queue_ipv6), "awdl", "AWDL network interface");
    const wifi_promiscuous_filter_t filter{WIFI_PROMIS_FILTER_MASK_MGMT | WIFI_PROMIS_FILTER_MASK_DATA};
    ESP_RETURN_ON_ERROR(esp_wifi_set_promiscuous_filter(&filter), "awdl", "RX filter");
    ESP_RETURN_ON_ERROR(esp_wifi_set_promiscuous_rx_cb(capture), "awdl", "RX callback");
    local_clock.origin_us = esp_timer_get_time();
    // Stay above lwIP tcpip (18) so RX bursts and EAW channel switches are not preempted.
    if (xTaskCreate(run, "awdl_radio", 6144, nullptr, 19, &radio_task) != pdPASS) return ESP_ERR_NO_MEM;
    ESP_RETURN_ON_ERROR(esp_wifi_set_promiscuous(true), "awdl", "RX start");
    esp_timer_create_args_t timer_args{};
    timer_args.callback = [](void*) {
        timer_deadline_us.store(0, std::memory_order_release);
        xTaskNotifyGive(radio_task);
    };
    timer_args.name = "awdl slots";
    timer_args.skip_unhandled_events = true;
    ESP_RETURN_ON_ERROR(esp_timer_create(&timer_args, &slot_timer), "awdl", "Slot timer");
    ESP_RETURN_ON_ERROR(esp_timer_start_once(slot_timer, 1000), "awdl", "Slot clock");
    health::set_radio_stats_reader(stats);
    return ESP_OK;
}

}  // namespace bridge::awdl
