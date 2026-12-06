#pragma once

#include <array>
#include <cstdint>
#include <span>

#include "esp_err.h"
#include "esp_netif_types.h"

namespace bridge::awdl::net {

using MacAddress = std::array<uint8_t, 6>;
using IPv6Address = std::array<uint8_t, 16>;

// Called by lwIP. Copy/enqueue before returning, without waiting for the radio.
using Transmit = esp_err_t (*)(const MacAddress& destination, std::span<const uint8_t> ipv6);

// Call once from the startup task after esp_netif_init() and event loop creation.
esp_err_t init(const MacAddress& local, Transmit transmit);

// Task context. Copies the declared IPv6 datagram before returning.
esp_err_t receive(const MacAddress& destination, const MacAddress& source,
                  std::span<const uint8_t> ipv6);

// The radio task owns peer lifetimes and removes an old MAC before reusing its slot.
esp_err_t add_peer(const MacAddress& peer);
esp_err_t remove_peer(const MacAddress& peer);

// Stable after successful init(). A scope of zero means the interface is unavailable.
IPv6Address link_local(const MacAddress& mac);
unsigned scope_id();
IPv6Address local_address();
esp_netif_t* interface();

}  // namespace bridge::awdl::net
