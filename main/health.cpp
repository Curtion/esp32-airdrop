#include "health.hpp"

#include <atomic>
#include <cmath>
#include <limits>

#include "driver/temperature_sensor.h"
#include "esp_heap_caps.h"

namespace bridge::health {
namespace {

using RadioReader = RadioStats (*)();
std::atomic<RadioReader> radio_reader{};
std::atomic<uint8_t> peer_count{};
std::atomic<TransferActivity> active_transfer{TransferActivity::idle};
temperature_sensor_handle_t sensor;

int16_t temperature_x10() {
    float degrees;
    if (sensor && temperature_sensor_get_celsius(sensor, &degrees) == ESP_OK) {
        return static_cast<int16_t>(std::lround(degrees * 10.f));
    }
    return std::numeric_limits<int16_t>::min();
}

}  // namespace

void set_radio_stats_reader(RadioReader reader) {
    radio_reader.store(reader);
}

void set_peer_count(uint8_t count) {
    peer_count.store(count);
}

void set_active_transfer(TransferActivity activity) {
    active_transfer.store(activity);
}

void init() {
    const temperature_sensor_config_t config = TEMPERATURE_SENSOR_CONFIG_DEFAULT(10, 80);
    if (temperature_sensor_install(&config, &sensor) == ESP_OK &&
        temperature_sensor_enable(sensor) != ESP_OK) {
        temperature_sensor_uninstall(sensor);
        sensor = nullptr;
    }
}

std::array<uint8_t, 40> snapshot(uint32_t uptime_ms, uint32_t log_dropped,
                                 uint32_t usb_crc_errors) {
    std::array<uint8_t, 40> bytes{};
    auto put32 = [&bytes](size_t offset, uint32_t value) {
        for (size_t i = 0; i < 4; ++i) {
            bytes[offset + i] = static_cast<uint8_t>(value >> (8 * i));
        }
    };
    constexpr auto internal_caps = MALLOC_CAP_INTERNAL | MALLOC_CAP_8BIT;
    put32(0, uptime_ms);
    put32(4, heap_caps_get_free_size(internal_caps));
    put32(8, heap_caps_get_minimum_free_size(internal_caps));
    put32(12, heap_caps_get_free_size(MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT));
    const auto temp = static_cast<uint16_t>(temperature_x10());
    bytes[16] = static_cast<uint8_t>(temp);
    bytes[17] = static_cast<uint8_t>(temp >> 8);
    const auto reader = radio_reader.load();
    const auto radio = reader ? reader() : RadioStats{};
    bytes[18] = radio.channel;
    bytes[19] = radio.synced;
    bytes[20] = peer_count.load();
    bytes[21] = static_cast<uint8_t>(active_transfer.load());
    put32(24, radio.ucast_ok);
    put32(28, radio.ucast_fail);
    put32(32, log_dropped);
    put32(36, usb_crc_errors);
    return bytes;
}

}  // namespace bridge::health
