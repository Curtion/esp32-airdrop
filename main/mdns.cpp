#include "mdns.hpp"

#include "awdl_net.hpp"
#include "awdl_radio.hpp"
#include "business_log.hpp"
#include "mdns_wire.hpp"

#include <array>
#include <atomic>
#include <cstring>
#include <optional>

#include "esp_attr.h"
#include "esp_timer.h"
#include "esp_netif.h"
#include "lwip/ip.h"
#include "lwip/mld6.h"
#include "lwip/netif.h"
#include "lwip/pbuf.h"
#include "lwip/timeouts.h"
#include "lwip/udp.h"

namespace bridge::mdns {
namespace {

// All mutable state, timers and callbacks belong to the lwIP tcpip thread.
constexpr uint16_t port = 5353;
constexpr size_t max_dns = 1280 - 40 - 8;
EXT_RAM_BSS_ATTR std::array<uint8_t, max_dns> incoming, outgoing;
netif* iface;
udp_pcb* socket;
ip_addr_t group = IPADDR6_INIT_HOST(0xff020000, 0, 0, 0xfb);
ip_addr_t source;
std::optional<wire::Service> service;

// lwIP publishes complete responses to the USB task without waiting on flash or TLS.
struct Response {
    awdl::Mac mac;
    uint16_t size;
    uint64_t received_ms;
    std::array<uint8_t, max_dns> data;
};
EXT_RAM_BSS_ATTR std::array<Response, 8> responses;
std::atomic<unsigned> head{}, tail{};

void queue_response(const ip6_addr_t* address, std::span<const uint8_t> dns) {
    if (dns.size() < 12 || (dns[2] & 0xf8) != 0x80 || (dns[3] & 0xf)) return;
    const auto* ip = reinterpret_cast<const uint8_t*>(address->addr);
    if (ip[11] != 0xff || ip[12] != 0xfe) return;
    const awdl::Mac mac{static_cast<uint8_t>(ip[8] ^ 2), ip[9], ip[10], ip[13], ip[14], ip[15]};
    if ((mac[0] & 1) || mac == awdl::Mac{} || mac == awdl::local_mac()) return;
    const auto n = head.load(std::memory_order_relaxed);
    if (n - tail.load(std::memory_order_acquire) == responses.size()) return;
    auto& entry = responses[n % responses.size()];
    entry.mac = mac;
    entry.received_ms = esp_timer_get_time() / 1000;
    entry.size = static_cast<uint16_t>(dns.size());
    std::memcpy(entry.data.data(), dns.data(), dns.size());
    head.store(n + 1, std::memory_order_release);
}

void send(std::span<const uint8_t> data, const ip_addr_t& address, uint16_t dest_port) {
    pbuf* packet = pbuf_alloc(PBUF_TRANSPORT, data.size(), PBUF_RAM);
    if (!packet) return;
    if (pbuf_take(packet, data.data(), data.size()) == ERR_OK) {
        udp_sendto_if_src(socket, packet, &address, dest_port, iface, &source);
    }
    pbuf_free(packet);
}

void announce(void*) {
    const auto size = wire::announce(*service, outgoing);
    if (size) send(std::span(outgoing).first(size), group, port);
    // AWDL peers can join during any availability window, with no USB session.
    sys_timeout(2000, announce, nullptr);
}

void receive(void*, udp_pcb*, pbuf* packet, const ip_addr_t* from, uint16_t source_port) {
    const size_t length = packet->tot_len;
    const bool direct = ip_addr_cmp(ip_current_dest_addr(), &source);
    const bool relevant = direct || ip_addr_cmp(ip_current_dest_addr(), &group);
    if (relevant && IP_IS_V6(from) && ip6_addr_islinklocal(ip_2_ip6(from)) &&
        !ip_addr_cmp(from, &source) && length <= incoming.size() &&
        pbuf_copy_partial(packet, incoming.data(), length, 0) == length) {
        if (source_port == port) queue_response(ip_2_ip6(from), std::span(incoming).first(length));
        const auto reply = wire::answer(*service, std::span(incoming).first(length),
                                        source_port, direct, outgoing);
        if (reply.size) send(std::span(outgoing).first(reply.size),
                             reply.unicast ? *from : group, reply.unicast ? source_port : port);
    }
    pbuf_free(packet);
}

struct Query {
    std::string_view label;
    uint8_t flag;
};

esp_err_t query(void* argument) {
    const auto& q = *static_cast<const Query*>(argument);
    const auto size = q.label.empty() ? wire::browse(outgoing) : wire::resolve(q.label, q.flag, outgoing);
    if (size) send(std::span(outgoing).first(size), group, port);
    return ESP_OK;
}

esp_err_t start(void*) {
    if (socket) return ESP_ERR_INVALID_STATE;
    iface = netif_get_by_index(static_cast<uint8_t>(awdl::net::scope_id()));
    if (!iface) return ESP_ERR_INVALID_STATE;
    socket = udp_new_ip6();
    if (!socket) return ESP_ERR_NO_MEM;
    ip6_addr_assign_zone(ip_2_ip6(&group), IP6_MULTICAST, iface);
    udp_bind_netif(socket, iface);
    auto err = udp_bind(socket, IP6_ADDR_ANY, port);
    if (err == ERR_OK) err = mld6_joingroup_netif(iface, ip_2_ip6(&group));
    if (err != ERR_OK) {
        udp_remove(socket);
        socket = nullptr;
        return err == ERR_MEM ? ESP_ERR_NO_MEM : ESP_FAIL;
    }
    socket->ttl = 255;
    udp_set_multicast_ttl(socket, 255);
    service.emplace(awdl::local_mac(), awdl::net::local_address());
    ip_addr_set_zero_ip6(&source);
    std::memcpy(ip_2_ip6(&source)->addr, service->address.data(), service->address.size());
    ip6_addr_assign_zone(ip_2_ip6(&source), IP6_UNICAST, iface);
    udp_recv(socket, receive, nullptr);
    announce(nullptr);
    AD_LOGI(LogModule::mdns, "Advertising %s", service->instance.data());
    return ESP_OK;
}

}  // namespace

esp_err_t init() {
    return esp_netif_tcpip_exec(start, nullptr);
}

void drain(Observer observer) {
    const auto end = head.load(std::memory_order_acquire);
    auto n = tail.load(std::memory_order_relaxed);
    while (n != end) {
        const auto& entry = responses[n % responses.size()];
        observer(entry.mac, std::span(entry.data).first(entry.size), entry.received_ms);
        tail.store(++n, std::memory_order_release);
    }
}

void browse() {
    Query q{};
    esp_netif_tcpip_exec(query, &q);
}

void resolve(std::string_view label, uint8_t flag) {
    Query q{label, flag};
    esp_netif_tcpip_exec(query, &q);
}

}  // namespace bridge::mdns
