#pragma once

#include <cstdint>

#include "esp_log.h"

namespace bridge {

enum class LogModule : uint8_t { sys, awdl, mdns, airdrop, ble, usb };
enum class LogLevel : uint8_t { off, error, warn, info, debug };

namespace business_log {

void init();
// Called only by the USB task, which also owns publication onto the wire.
void reset_session(LogLevel level = LogLevel::off);
void set_level(LogLevel level);
void flush();
uint32_t dropped();

const char *uart_tag(LogModule module);
// Task context. Formats and queues at most one record without waiting for USB.
void enqueue(LogLevel level, LogModule module, const char *format, ...)
    __attribute__((format(printf, 3, 4)));

}  // namespace business_log
}  // namespace bridge

// Evaluate the caller's arguments once. UART uses ESP-IDF's original format
// and full text even when the USB policy filters or truncates the record.
#define AD_LOG_IMPL(level, module, fmt, ...)                                                   \
    [&](::bridge::LogModule mod, const auto &...args) {                                        \
        ::bridge::business_log::enqueue(level, mod, fmt, args...);                             \
        ESP_LOG_LEVEL(static_cast<esp_log_level_t>(level), ::bridge::business_log::uart_tag(mod), \
                      fmt, args...);                                                           \
    }((module) __VA_OPT__(,) __VA_ARGS__)

#define AD_LOGE(module, ...) AD_LOG_IMPL(::bridge::LogLevel::error, module, __VA_ARGS__)
#define AD_LOGW(module, ...) AD_LOG_IMPL(::bridge::LogLevel::warn, module, __VA_ARGS__)
#define AD_LOGI(module, ...) AD_LOG_IMPL(::bridge::LogLevel::info, module, __VA_ARGS__)
#define AD_LOGD(module, ...) AD_LOG_IMPL(::bridge::LogLevel::debug, module, __VA_ARGS__)
