#pragma once

#include "awdl_wire.hpp"
#include "esp_err.h"

namespace bridge::awdl {

// Started once before the USB session is published.
esp_err_t init();
const Mac& local_mac();
bool peer_signal(const Mac& peer, int8_t& rssi);

}  // namespace bridge::awdl
