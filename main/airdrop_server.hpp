#pragma once

#include "esp_err.h"

namespace bridge::airdrop {

// Start once after AWDL has assigned its scoped local IPv6 address.
esp_err_t init();

}  // namespace bridge::airdrop
