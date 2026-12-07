#include "frame.hpp"
#include "test_report.hpp"
#include "usb_transport.hpp"

#include <algorithm>
#include <array>
#include <cstring>
#include "esp_timer.h"
#include "unity.h"

void run_protocol_tests();
void test_aes_gcm_vectors();
void test_aes_gcm_records();
void test_aes_cbc_records();
void test_aes_gcm_concurrent();
void test_aes_gcm_timing();

namespace {
using namespace bridge;
constexpr std::array<uint8_t, 4> start_token{'U', 'N', 'I', 'T'};
FrameDecoder decoder;

void send(Frame frame) {
    std::array<uint8_t, header_size + 8 + 256> bytes;
    const auto size = encode_frame(frame, bytes);
    ESP_ERROR_CHECK(size && usb::write_frame(std::span(bytes).first(size), portMAX_DELAY)
                    ? ESP_OK : ESP_FAIL);
}
}  // namespace

void unity_log(const char* text) {
    std::array<uint8_t, 8 + 256> payload{3, 0};  // INFO, SYS
    const auto now_ms = static_cast<uint32_t>(esp_timer_get_time() / 1000);
    for (unsigned i = 0; i < 4; ++i) payload[2 + i] = now_ms >> (8 * i);
    const auto n = std::min<size_t>(std::strlen(text), 256);
    payload[6] = n & 0xff;
    payload[7] = n >> 8;
    std::memcpy(payload.data() + 8, text, n);
    send({Type::log, 0, std::span(payload).first(8 + n)});
}

// Unity's single-threaded reporter emits characters. Package each line as one
// USB frame, keeping normal IDF console output on UART0.
extern "C" void __wrap_unity_putc(int c) {
    static std::array<char, 257> line;
    static size_t n;
    if (c == '\n') {
        line[n] = 0;
        if (n) unity_log(line.data());
        n = 0;
    } else if (c != '\r' && n < line.size() - 1) {
        line[n++] = static_cast<char>(c);
    }
}

extern "C" void setUp() {}
extern "C" void tearDown() {}

extern "C" void app_main() {
    ESP_ERROR_CHECK(usb::init());
    uint32_t previous_id = 0;
    for (;;) {
        std::array<uint8_t, 64> bytes;
        std::span<const uint8_t> input(bytes.data(), usb::read(bytes, portMAX_DELAY));
        Frame request{};
        DecodeResult result;
        while ((result = decoder.next(input, request)) != DecodeResult::need_input) {
            if (result != DecodeResult::frame || request.type != Type::ping ||
                !std::ranges::equal(request.payload, start_token) ||
                request.id == 0 || request.id == previous_id) continue;
            previous_id = request.id;
            send({Type::pong, request.id, request.payload});
            UnityBegin("test_protocol.cpp");
            run_protocol_tests();
            Unity.TestFile = "test_aes.cpp";
            RUN_TEST(test_aes_gcm_vectors);
            RUN_TEST(test_aes_gcm_records);
            RUN_TEST(test_aes_cbc_records);
            RUN_TEST(test_aes_gcm_concurrent);
            RUN_TEST(test_aes_gcm_timing);
            UNITY_END();
        }
    }
}
