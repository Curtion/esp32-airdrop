#pragma once

#include <atomic>

#include "esp_err.h"

namespace bridge::ble_wake {

// Scoped to the send worker's WAKING phase. Release the controller before TLS.
class Advertisement {
public:
    Advertisement() = default;
    ~Advertisement();
    Advertisement(const Advertisement&) = delete;
    Advertisement& operator=(const Advertisement&) = delete;

    esp_err_t start(const std::atomic_bool& cancelled);
    esp_err_t stop();

private:
    bool owns_controller_{};
    bool advertising_{};
};

}  // namespace bridge::ble_wake
