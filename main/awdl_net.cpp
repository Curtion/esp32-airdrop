#include "awdl_net.hpp"

#include <algorithm>
#include <atomic>
#include <cstring>

#include "esp_netif.h"
#include "esp_netif_net_stack.h"
#include "freertos/FreeRTOS.h"
#include "lwip/esp_netif_net_stack.h"
#include "lwip/mem.h"
#include "lwip/nd6.h"
#include "lwip/netif.h"
#include "lwip/prot/ethernet.h"

namespace bridge::awdl::net {
namespace {

constexpr size_t mtu = 1460;
constexpr size_t ipv6_header = 40;

struct Driver {
    MacAddress mac{};
    Transmit transmit{};
};

Driver driver;
std::atomic<esp_netif_t*> active{nullptr};

bool is_unicast(const MacAddress& mac) {
    return !(mac[0] & 1) && mac != MacAddress{};
}

size_t datagram_length(std::span<const uint8_t> bytes) {
    if (bytes.size() < ipv6_header || (bytes[0] >> 4) != 6) {
        return 0;
    }
    const size_t length = ipv6_header + (bytes[4] << 8) + bytes[5];
    return length <= mtu && length <= bytes.size() ? length : 0;
}

err_t init_ethernet(struct netif* iface) {
    const err_t result = ethernetif_init(iface);
    // netif_add snapshots mtu into mtu6 immediately after this callback.
    iface->mtu = mtu;
    return result;
}

esp_err_t transmit_ethernet(void* context, void* buffer, size_t size) {
    // ethernetif_init's link output coalesces a pbuf chain before calling the driver.
    if (!buffer || size < SIZEOF_ETH_HDR) {
        return ESP_ERR_INVALID_SIZE;
    }
    const auto frame = std::span(static_cast<const uint8_t*>(buffer), size);
    if (frame[ETH_PAD_SIZE + 12] != 0x86 || frame[ETH_PAD_SIZE + 13] != 0xdd) {
        return ESP_ERR_NOT_SUPPORTED;
    }
    auto ipv6 = frame.subspan(SIZEOF_ETH_HDR);
    const size_t length = datagram_length(ipv6);
    if (!length) {
        return ESP_ERR_INVALID_SIZE;
    }
    MacAddress destination;
    std::copy_n(frame.begin() + ETH_PAD_SIZE, destination.size(), destination.begin());
    return static_cast<Driver*>(context)->transmit(destination, ipv6.first(length));
}

void free_ethernet(void*, void* buffer) {
    mem_free(buffer);
}

struct NeighborChange {
    esp_netif_t* interface;
    const MacAddress& mac;
    bool add;
};

esp_err_t change_neighbor(void* context) {
    const auto& change = *static_cast<const NeighborChange*>(context);
    auto* iface = static_cast<struct netif*>(esp_netif_get_netif_impl(change.interface));
    const auto bytes = link_local(change.mac);
    ip6_addr_t address{};
    std::memcpy(address.addr, bytes.data(), bytes.size());
    const err_t result = change.add ? nd6_add_static_neighbor(iface, &address, change.mac.data())
                                    : nd6_remove_static_neighbor(iface, &address);
    if (result == ERR_MEM) {
        return ESP_ERR_NO_MEM;
    }
    if (!change.add && result == ERR_VAL) {
        return ESP_OK;  // Already absent on this interface.
    }
    return result == ERR_OK ? ESP_OK : ESP_FAIL;
}

esp_err_t update_peer(const MacAddress& mac, bool add) {
    auto* iface = active.load();
    if (!iface || xPortInIsrContext()) {
        return ESP_ERR_INVALID_STATE;
    }
    if (!is_unicast(mac) || mac == driver.mac) {
        return ESP_ERR_INVALID_ARG;
    }
    NeighborChange change{iface, mac, add};
    return esp_netif_tcpip_exec(change_neighbor, &change);
}

}  // namespace

IPv6Address link_local(const MacAddress& mac) {
    return {0xfe, 0x80, 0, 0, 0, 0, 0, 0, static_cast<uint8_t>(mac[0] ^ 2),
            mac[1], mac[2], 0xff, 0xfe, mac[3], mac[4], mac[5]};
}

esp_err_t init(const MacAddress& local, Transmit transmit) {
    if (xPortInIsrContext() || active.load()) {
        return ESP_ERR_INVALID_STATE;
    }
    if (!transmit || !is_unicast(local) || !(local[0] & 2)) {
        return ESP_ERR_INVALID_ARG;
    }
    driver = {local, transmit};
    esp_netif_inherent_config_t base{};
    base.if_key = "AWDL";
    base.if_desc = "awdl";
    base.flags = ESP_NETIF_FLAG_AUTOUP;
    esp_netif_driver_ifconfig_t io{};
    io.handle = &driver;
    io.transmit = transmit_ethernet;
    io.driver_free_rx_buffer = free_ethernet;
    const esp_netif_netstack_config_t stack{.lwip = {init_ethernet, ethernetif_input}};
    const esp_netif_config_t config{&base, &io, &stack};
    auto* iface = esp_netif_new(&config);
    if (!iface) {
        return ESP_ERR_ESP_NETIF_INIT_FAILED;
    }
    esp_err_t result = esp_netif_set_mac(iface, driver.mac.data());
    if (result == ESP_OK) {
        esp_netif_action_start(iface, nullptr, 0, nullptr);
        if (!esp_netif_is_netif_up(iface)) {
            result = ESP_ERR_ESP_NETIF_IF_NOT_READY;
        }
    }
    if (result == ESP_OK) {
        const auto bytes = link_local(local);
        esp_ip6_addr_t address{};
        std::memcpy(address.addr, bytes.data(), bytes.size());
        address.zone = static_cast<uint8_t>(esp_netif_get_netif_impl_index(iface));
        result = esp_netif_add_ip6_address(iface, address, true);
    }
    if (result != ESP_OK) {
        esp_netif_destroy(iface);
        return result;
    }
    active.store(iface);
    return ESP_OK;
}

esp_err_t receive(const MacAddress& destination, const MacAddress& source,
                  std::span<const uint8_t> ipv6) {
    auto* iface = active.load();
    if (!iface || xPortInIsrContext()) {
        return ESP_ERR_INVALID_STATE;
    }
    if (!is_unicast(source) || source == driver.mac ||
        (!(destination[0] & 1) && destination != driver.mac)) {
        return ESP_ERR_INVALID_ARG;
    }
    const size_t length = datagram_length(ipv6);
    if (!length) {
        return ESP_ERR_INVALID_SIZE;
    }
    const size_t size = SIZEOF_ETH_HDR + length;
    auto* frame = static_cast<uint8_t*>(mem_malloc(size));
    if (!frame) {
        return ESP_ERR_NO_MEM;
    }
    auto* header = reinterpret_cast<eth_hdr*>(frame);
    std::memcpy(header->dest.addr, destination.data(), destination.size());
    std::memcpy(header->src.addr, source.data(), source.size());
    header->type = PP_HTONS(ETHTYPE_IPV6);
    std::memcpy(frame + SIZEOF_ETH_HDR, ipv6.data(), length);

    // ethernetif_input takes ownership even on allocation/queue failure. Its custom
    // pbuf releases frame through free_ethernet after the final lwIP reference.
    return esp_netif_receive(iface, frame, size, nullptr);
}

esp_err_t add_peer(const MacAddress& peer) {
    return update_peer(peer, true);
}

esp_err_t remove_peer(const MacAddress& peer) {
    return update_peer(peer, false);
}

unsigned scope_id() {
    const int index = esp_netif_get_netif_impl_index(active.load());
    return index > 0 ? static_cast<unsigned>(index) : 0;
}

IPv6Address local_address() {
    return active.load() ? link_local(driver.mac) : IPv6Address{};
}

esp_netif_t* interface() {
    return active.load();
}

}  // namespace bridge::awdl::net
