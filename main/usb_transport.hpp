#pragma once

#include <cstddef>
#include <cstdint>
#include <span>

#include "esp_err.h"
#include "freertos/FreeRTOS.h"

namespace bridge::usb {

// Called once at startup, before starting USB readers and writers.
esp_err_t init();

// One task owns the input stream. Returns available bytes, or zero on timeout.
std::size_t read(std::span<std::uint8_t> destination, TickType_t timeout);

// Concurrent producers enqueue complete encoded frames. On timeout no bytes
// from this frame have been published. A zero timeout is a nonblocking try.
bool write_frame(std::span<const std::uint8_t> frame, TickType_t timeout);
bool write_frame_parts(std::span<const std::uint8_t> head, std::span<const std::uint8_t> body, TickType_t timeout);

}  // namespace bridge::usb
