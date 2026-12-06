#include "airdrop_server.hpp"
#include "receive.hpp"
#include "send.hpp"
#include "awdl_radio.hpp"
#include "business_log.hpp"
#include "health.hpp"
#include "discovery.hpp"
#include "mdns.hpp"
#include "session.hpp"
#include "usb_transport.hpp"

#include "esp_timer.h"
#include "sdkconfig.h"

#if !CONFIG_ESP_CONSOLE_UART_DEFAULT || !CONFIG_ESP_CONSOLE_SECONDARY_NONE
#error "The native USB peripheral must be isolated from the ESP-IDF console"
#endif

namespace {

bridge::FrameDecoder decoder;
bridge::Session session;

uint32_t uptime_ms() {
    return static_cast<uint32_t>(esp_timer_get_time() / 1000);
}

}  // namespace

extern "C" void app_main() {
    bridge::business_log::init();
    bridge::health::init();
    ESP_ERROR_CHECK(bridge::usb::init());
    ESP_ERROR_CHECK(bridge::awdl::init());
    bridge::discovery::init();
    ESP_ERROR_CHECK(bridge::receive::init());
    ESP_ERROR_CHECK(bridge::send::init());
    ESP_ERROR_CHECK(bridge::airdrop::init());
    ESP_ERROR_CHECK(bridge::mdns::init());
    session.start();
    static std::array<uint8_t, 512> bytes;
    for (;;) {
        const size_t count = bridge::usb::read(bytes, pdMS_TO_TICKS(50));
        session.expire(uptime_ms());
        std::span<const uint8_t> input(bytes.data(), count);
        bridge::Frame frame{};
        bridge::DecodeResult result;
        while ((result = decoder.next(input, frame)) != bridge::DecodeResult::need_input) {
            if (result == bridge::DecodeResult::frame) {
                session.dispatch(frame, uptime_ms());
            } else {
                session.reject_bad_frame();
            }
        }
        bridge::discovery::poll();
        bridge::business_log::flush();
    }
}
