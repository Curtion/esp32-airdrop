#include "ble_wake.hpp"

#include <algorithm>
#include <array>
#include <cstdint>
#include <span>

#include "business_log.hpp"
#include "esp_bt.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"

namespace bridge::ble_wake {
namespace {

constexpr uint16_t reset = 0x0c03;
constexpr uint16_t set_parameters = 0x2006;
constexpr uint16_t set_data = 0x2008;
constexpr uint16_t set_enable = 0x200a;

// 160 units of 0.625 ms, non-connectable undirected, public address, all channels.
constexpr std::array<uint8_t, 15> parameters{
    0xa0, 0, 0xa0, 0, 0x03, 0, 0, 0, 0, 0, 0, 0, 0, 0x07, 0
};
// LE flags and Apple manufacturer data. The anonymous AirDrop record leaves
// all contact hashes zero. The controller expects 31 data bytes plus a length.
constexpr std::array<uint8_t, 32> presence{
    27, 2, 0x01, 0x06, 23, 0xff, 0x4c, 0x00, 0x05, 18,
    0x40, 0, 0, 0, 0, 0, 0, 0, 0x03
};
constexpr std::array<uint8_t, 1> on{1}, off{0};

// The singleton controller has one command in flight. VHCI has no callback
// context, so keep its mailbox independent of the send worker's stack lifetime.
constexpr uint32_t awaiting = 1u << 16;
std::atomic<uint32_t> command_status{};

int receive_event(uint8_t* packet, uint16_t size) {
    if (size < 7 || packet[0] != 0x04 || packet[1] != 0x0e ||
        packet[2] < 4 || size != 3 + packet[2]) return 0;
    // HCI Command Complete: number of command packets, opcode LE, status.
    uint32_t expected = awaiting | packet[4] | (uint32_t{packet[5]} << 8);
    command_status.compare_exchange_strong(expected, packet[6]);
    return 0;
}

constexpr esp_vhci_host_callback_t callbacks{[]() {}, receive_event};

esp_err_t command(uint16_t opcode, std::span<const uint8_t> payload,
                  const std::atomic_bool* cancelled) {
    std::array<uint8_t, 36> packet{
        0x01, static_cast<uint8_t>(opcode), static_cast<uint8_t>(opcode >> 8),
        static_cast<uint8_t>(payload.size())
    };
    if (payload.size() > packet.size() - 4) return ESP_ERR_INVALID_SIZE;
    std::copy(payload.begin(), payload.end(), packet.begin() + 4);

    const auto deadline = esp_timer_get_time() + 250000;
    while (!esp_vhci_host_check_send_available()) {
        if (cancelled && cancelled->load()) return ESP_ERR_INVALID_STATE;
        if (esp_timer_get_time() >= deadline) return ESP_ERR_TIMEOUT;
        vTaskDelay(1);
    }
    if (cancelled && cancelled->load()) return ESP_ERR_INVALID_STATE;
    command_status.store(awaiting | opcode);
    esp_vhci_host_send_packet(packet.data(), 4 + payload.size());
    // Once submitted, consume the matching completion even if cancelled. This
    // keeps enable and disable (the same opcode) ordered during teardown.
    uint32_t status;
    while ((status = command_status.load()) >= awaiting) {
        if (esp_timer_get_time() >= deadline) return ESP_ERR_TIMEOUT;
        vTaskDelay(1);
    }
    if (status == 0) return ESP_OK;
    AD_LOGW(LogModule::ble, "Wake HCI command %04x failed with status %02x",
            static_cast<unsigned>(opcode), static_cast<unsigned>(status));
    return ESP_FAIL;
}

}  // namespace

Advertisement::~Advertisement() {
    const auto result = stop();
    if (result != ESP_OK)
        AD_LOGE(LogModule::ble, "Wake controller cleanup failed: %s", esp_err_to_name(result));
}

esp_err_t Advertisement::start(const std::atomic_bool& cancelled) {
    if (cancelled.load() || owns_controller_ ||
        esp_bt_controller_get_status() != ESP_BT_CONTROLLER_STATUS_IDLE) return ESP_ERR_INVALID_STATE;

    // The IDF 6.1 C5 default leaves its two optional CCA fields zero-initialized.
#pragma GCC diagnostic push
#pragma GCC diagnostic ignored "-Wmissing-field-initializers"
    esp_bt_controller_config_t config = BT_CONTROLLER_INIT_CONFIG_DEFAULT();
#pragma GCC diagnostic pop
    esp_err_t result = esp_bt_controller_init(&config);
    if (result != ESP_OK) return result;
    owns_controller_ = true;
    result = esp_bt_controller_enable(ESP_BT_MODE_BLE);
    if (result == ESP_OK) result = esp_vhci_host_register_callback(&callbacks);
    if (result == ESP_OK) result = command(reset, {}, &cancelled);
    if (result == ESP_OK) result = command(set_parameters, parameters, &cancelled);
    if (result == ESP_OK) result = command(set_data, presence, &cancelled);
    if (result == ESP_OK) result = command(set_enable, on, &cancelled);
    if (result == ESP_OK) {
        advertising_ = true;
        AD_LOGI(LogModule::ble, "AirDrop wake advertising started (100 ms interval)");
        return ESP_OK;
    }
    const auto cleanup = stop();
    return cleanup == ESP_OK ? result : cleanup;
}

esp_err_t Advertisement::stop() {
    if (!owns_controller_) return ESP_OK;
    if (esp_bt_controller_get_status() == ESP_BT_CONTROLLER_STATUS_ENABLED) {
        if (advertising_) {
            const auto result = command(set_enable, off, nullptr);
            if (result == ESP_OK) advertising_ = false;
            else AD_LOGW(LogModule::ble, "Stopping wake advertising: %s", esp_err_to_name(result));
        }
        const auto result = esp_bt_controller_disable();
        if (result != ESP_OK) return result;
        advertising_ = false;
    }
    const auto result = esp_bt_controller_deinit();
    if (result != ESP_OK) return result;
    if (esp_bt_controller_get_status() != ESP_BT_CONTROLLER_STATUS_IDLE) return ESP_ERR_INVALID_STATE;
    owns_controller_ = false;
    AD_LOGI(LogModule::ble, "AirDrop wake controller idle");
    return ESP_OK;
}

}  // namespace bridge::ble_wake
