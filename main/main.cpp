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
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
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
    // Keep USB RX above HTTP/TLS workers (prio 4-5) so SEND_DATA never starves.
    vTaskPrioritySet(nullptr, 6);
    session.start();
    uint32_t last_housekeeping_ms = 0;
    for (;;) {
        const auto writable = decoder.prepare_append();
        const size_t count = bridge::usb::read(writable, pdMS_TO_TICKS(5));
        const uint32_t now_ms = uptime_ms();
        bool saw_control = count == 0;
        if (count > 0) {
            decoder.commit(count);
            bridge::Frame frame{};
            bridge::DecodeResult result;
            while ((result = decoder.next_buffered(frame)) != bridge::DecodeResult::need_input) {
                if (result == bridge::DecodeResult::frame) {
                    if (frame.type != bridge::Type::send_data) saw_control = true;
                    session.dispatch(frame, now_ms);
                } else {
                    saw_control = true;
                    session.reject_bad_frame();
                }
            }
        }
        if (saw_control || now_ms - last_housekeeping_ms >= 20) {
            last_housekeeping_ms = now_ms;
            session.expire(now_ms);
            bridge::discovery::poll();
            bridge::business_log::flush();
        }
    }
}
