#pragma once

#include "awdl_wire.hpp"
#include "esp_err.h"

#include <string_view>

namespace bridge::mdns {

// Start once with the AWDL interface and the local AirDrop TLS listener ready.
esp_err_t init();

// USB task consumes passive responses. The supplied span is valid only in the callback.
using Observer = void (*)(const awdl::Mac&, std::span<const uint8_t>, uint64_t received_ms);
void drain(Observer observer);
void browse();
void resolve(std::string_view instance_label, uint8_t flag);

}  // namespace bridge::mdns
