#include "test_report.hpp"
#include "aes/esp_aes_gcm.h"
#include "esp_attr.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "psa/crypto.h"
#include "unity.h"

#include <array>
#include <cstdio>
#include <cstring>

extern "C" {
decltype(esp_aes_crypt_cbc) __real_esp_aes_crypt_cbc;
decltype(esp_aes_gcm_crypt_and_tag) __real_esp_aes_gcm_crypt_and_tag;
decltype(esp_aes_gcm_auth_decrypt) __real_esp_aes_gcm_auth_decrypt;
}

namespace {
using Block = std::array<uint8_t, 16>;

// Give the SDK and accelerator separate, equally unaligned PSRAM record buffers.
constexpr size_t max_record = 16384;
EXT_RAM_BSS_ATTR uint8_t plain_storage[max_record + 16];
EXT_RAM_BSS_ATTR uint8_t sdk_storage[max_record + 16];
EXT_RAM_BSS_ATTR uint8_t fast_storage[max_record + 16];
constexpr auto plain = plain_storage + 5;
constexpr auto sdk_out = sdk_storage + 5;
constexpr auto fast_out = fast_storage + 5;
constexpr Block iv{0xf0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15};
constexpr uint8_t aad[]{0xf1, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 0xe1};

void fill(uint8_t* bytes, size_t size, unsigned seed) {
    for (size_t i = 0; i < size; ++i) bytes[i] = (seed + 31 * i + (i >> 7)) & 0xff;
}

void check_record(unsigned bits, size_t size, size_t aad_len, size_t iv_len, size_t tag_len) {
    // Fresh contexts model the one-shot PSA driver and give each side its own SDK state.
    esp_gcm_context reference, accelerated;
    esp_aes_gcm_init(&reference);
    esp_aes_gcm_init(&accelerated);
    alignas(4) uint8_t key[32];
    fill(key, sizeof(key), bits + size);
    TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_setkey(&reference, 0, key, bits));
    TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_setkey(&accelerated, 0, key, bits));
    Block sdk_tag{}, fast_tag{};
    TEST_ASSERT_EQUAL_INT(0, __real_esp_aes_gcm_crypt_and_tag(&reference, ESP_AES_ENCRYPT,
        size, iv.data(), iv_len, aad, aad_len, plain, sdk_out, tag_len, sdk_tag.data()));
    std::memcpy(fast_out, plain, size);
    TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_crypt_and_tag(&accelerated, ESP_AES_ENCRYPT,
        size, iv.data(), iv_len, aad, aad_len, fast_out, fast_out, tag_len, fast_tag.data()));
    TEST_ASSERT_EQUAL_MEMORY(sdk_tag.data(), fast_tag.data(), tag_len);
    if (size) TEST_ASSERT_EQUAL_MEMORY(sdk_out, fast_out, size);
    TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_auth_decrypt(&accelerated, size, iv.data(),
        iv_len, aad, aad_len, sdk_tag.data(), tag_len, fast_out, fast_out));
    if (size) TEST_ASSERT_EQUAL_MEMORY(plain, fast_out, size);

    sdk_tag[tag_len - 1] ^= 1;
    TEST_ASSERT_EQUAL_INT(PSA_ERROR_INVALID_SIGNATURE, esp_aes_gcm_auth_decrypt(&accelerated,
        size, iv.data(), iv_len, aad, aad_len, sdk_tag.data(), tag_len, sdk_out, fast_out));
    for (size_t i = 0; i < size; ++i) TEST_ASSERT_EQUAL_UINT8(0, fast_out[i]);
    esp_aes_gcm_free(&reference);
    esp_aes_gcm_free(&accelerated);
}
}  // namespace

void test_aes_gcm_vectors() {
    // NIST AES-GCM example, zero AES-128 key, 96-bit IV and one zero block.
    const Block ciphertext{0x03, 0x88, 0xda, 0xce, 0x60, 0xb6, 0xa3, 0x92,
                           0xf3, 0x28, 0xc2, 0xb9, 0x71, 0xb2, 0xfe, 0x78};
    const Block expected_tag{0xab, 0x6e, 0x47, 0xd4, 0x2c, 0xec, 0x13, 0xbd,
                             0xf5, 0x3a, 0x67, 0xb2, 0x12, 0x57, 0xbd, 0xdf};
    const Block zeros{};
    const uint8_t iv[12]{};
    esp_gcm_context gcm;
    esp_aes_gcm_init(&gcm);
    TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_setkey(&gcm, 0, zeros.data(), 128));
    Block data{}, tag{};
    TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_crypt_and_tag(&gcm, ESP_AES_ENCRYPT, data.size(),
        iv, sizeof(iv), nullptr, 0, data.data(), data.data(), tag.size(), tag.data()));
    TEST_ASSERT_EQUAL_MEMORY(ciphertext.data(), data.data(), data.size());
    TEST_ASSERT_EQUAL_MEMORY(expected_tag.data(), tag.data(), tag.size());
    TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_auth_decrypt(&gcm, data.size(), iv, sizeof(iv),
        nullptr, 0, tag.data(), tag.size(), data.data(), data.data()));
    TEST_ASSERT_EQUAL_MEMORY(zeros.data(), data.data(), data.size());
    tag.back() ^= 0x80;
    data.fill(0x5a);
    TEST_ASSERT_EQUAL_INT(PSA_ERROR_INVALID_SIGNATURE, esp_aes_gcm_auth_decrypt(
        &gcm, data.size(), iv, sizeof(iv), nullptr, 0, tag.data(), tag.size(),
        ciphertext.data(), data.data()));
    TEST_ASSERT_EQUAL_MEMORY(zeros.data(), data.data(), data.size());
    esp_aes_gcm_free(&gcm);
}

void test_aes_gcm_records() {
    fill(plain, max_record, 7);
    constexpr size_t sizes[]{0, 1, 15, 16, 17, 4079, 4080, 4081, 4096, 16384};
    constexpr size_t aad_sizes[]{0, 1, 5, 13, 16, 17};
    constexpr size_t tags[]{4, 8, 12, 13, 14, 15, 16};
    for (const auto bits : {128u, 256u}) {
        for (size_t i = 0; i < std::size(sizes); ++i) {
            check_record(bits, sizes[i], aad_sizes[i % std::size(aad_sizes)], 12,
                         tags[i % std::size(tags)]);
        }
    }
    check_record(256, 4081, 17, 16, 16);  // SDK fallback for a nonstandard nonce size.

    esp_gcm_context ctx;
    esp_aes_gcm_init(&ctx);
    Block key{}, tag{};
    TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_setkey(&ctx, 0, key.data(), 128));
    TEST_ASSERT_EQUAL_INT(PSA_ERROR_INVALID_ARGUMENT, esp_aes_gcm_auth_decrypt(&ctx,
        16, iv.data(), 12, nullptr, 0, tag.data(), 0, plain, fast_out));
    TEST_ASSERT_EQUAL_INT(PSA_ERROR_INVALID_ARGUMENT, esp_aes_gcm_crypt_and_tag(&ctx,
        ESP_AES_ENCRYPT, 16, iv.data(), 12, nullptr, 0, plain, plain + 1, 16, tag.data()));
    TEST_ASSERT_EQUAL_INT(PSA_ERROR_INVALID_ARGUMENT, esp_aes_gcm_crypt_and_tag(&ctx,
        ESP_AES_ENCRYPT, 1, iv.data(), 12, aad, 1u << 29, plain, fast_out, 16, tag.data()));
    esp_aes_gcm_free(&ctx);
}

void test_aes_cbc_records() {
    constexpr size_t size = 8192;
    fill(plain, size, 29);
    alignas(4) uint8_t key[32];
    fill(key, sizeof(key), 91);
    esp_aes_context ctx;
    esp_aes_init(&ctx);
    TEST_ASSERT_EQUAL_INT(0, esp_aes_setkey(&ctx, key, 256));
    alignas(4) auto sdk_iv = iv;
    alignas(4) auto fast_iv = iv;
    TEST_ASSERT_EQUAL_INT(0, __real_esp_aes_crypt_cbc(&ctx, ESP_AES_ENCRYPT, size,
        sdk_iv.data(), plain, sdk_out));
    std::memcpy(fast_out, plain, size);
    TEST_ASSERT_EQUAL_INT(0, esp_aes_crypt_cbc(&ctx, ESP_AES_ENCRYPT, size, fast_iv.data(),
        fast_out, fast_out));
    TEST_ASSERT_EQUAL_MEMORY(sdk_out, fast_out, size);
    TEST_ASSERT_EQUAL_MEMORY(sdk_iv.data(), fast_iv.data(), fast_iv.size());
    fast_iv = iv;
    TEST_ASSERT_EQUAL_INT(0, esp_aes_crypt_cbc(&ctx, ESP_AES_DECRYPT, size, fast_iv.data(),
        fast_out, fast_out));
    TEST_ASSERT_EQUAL_MEMORY(plain, fast_out, size);
    TEST_ASSERT_EQUAL_MEMORY(sdk_iv.data(), fast_iv.data(), fast_iv.size());
    esp_aes_free(&ctx);
}

namespace {
struct Worker {
    alignas(4) Block key;
    Block tag;
    uint8_t* output;
    TaskHandle_t caller;
    bool passed;
};

bool authenticate_repeatedly(Worker& work) {
    constexpr size_t size = 4096;
    esp_gcm_context ctx;
    esp_aes_gcm_init(&ctx);
    bool ok = esp_aes_gcm_setkey(&ctx, 0, work.key.data(), 128) == 0;
    for (unsigned i = 0; i < 32 && ok; ++i) {
        Block tag{};
        ok = esp_aes_gcm_crypt_and_tag(&ctx, ESP_AES_ENCRYPT, size, iv.data(), 12, aad, 13,
                                      plain, work.output, tag.size(), tag.data()) == 0 &&
             work.tag == tag;
        taskYIELD();
    }
    esp_aes_gcm_free(&ctx);
    return ok;
}

void run_worker(void* arg) {
    auto& worker = *static_cast<Worker*>(arg);
    worker.passed = authenticate_repeatedly(worker);
    xTaskNotifyGive(worker.caller);
    vTaskDelete(nullptr);
}
}  // namespace

void test_aes_gcm_concurrent() {
    fill(plain, 4096, 8);
    Worker workers[2]{};
    for (unsigned i = 0; i < 2; ++i) {
        auto& worker = workers[i];
        fill(worker.key.data(), worker.key.size(), i);
        worker.output = i ? sdk_out : fast_out;
        worker.caller = xTaskGetCurrentTaskHandle();
        esp_gcm_context reference;
        esp_aes_gcm_init(&reference);
        TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_setkey(&reference, 0, worker.key.data(), 128));
        TEST_ASSERT_EQUAL_INT(0, __real_esp_aes_gcm_crypt_and_tag(&reference, ESP_AES_ENCRYPT,
            4096, iv.data(), 12, aad, 13, plain, worker.output, worker.tag.size(), worker.tag.data()));
        esp_aes_gcm_free(&reference);
    }
    TEST_ASSERT_EQUAL_INT(pdPASS, xTaskCreate(run_worker, "aes-unity", 4096, &workers[1],
                                              uxTaskPriorityGet(nullptr), nullptr));
    const bool first_passed = authenticate_repeatedly(workers[0]);
    ulTaskNotifyTake(pdTRUE, portMAX_DELAY);
    TEST_ASSERT_TRUE(first_passed);
    TEST_ASSERT_TRUE(workers[1].passed);
}

void test_aes_gcm_timing() {
    // Measure only the AES entry points, in-place at the same PSRAM offset for both variants.
    // Each measured pair starts with plaintext and ends with verified plaintext again.
    constexpr unsigned pairs = 32;
    fill(plain, max_record, 123);
    alignas(4) Block key{};
    for (const size_t size : {4096u, 16384u}) {
        for (const bool fast : {false, true}) {
            auto encrypt = fast ? esp_aes_gcm_crypt_and_tag : __real_esp_aes_gcm_crypt_and_tag;
            auto decrypt = fast ? esp_aes_gcm_auth_decrypt : __real_esp_aes_gcm_auth_decrypt;
            esp_gcm_context ctx;
            esp_aes_gcm_init(&ctx);
            TEST_ASSERT_EQUAL_INT(0, esp_aes_gcm_setkey(&ctx, 0, key.data(), 128));
            std::memcpy(fast_out, plain, size);
            int64_t encrypt_us = 0, decrypt_us = 0;
            auto nonce = iv;
            for (unsigned i = 0; i <= pairs; ++i) {
                nonce[0] = i;
                Block tag{};
                const auto start = esp_timer_get_time();
                const int enc = encrypt(&ctx, ESP_AES_ENCRYPT, size, nonce.data(), 12,
                    aad, 13, fast_out, fast_out, tag.size(), tag.data());
                const auto middle = esp_timer_get_time();
                TEST_ASSERT_EQUAL_INT(0, enc);
                const auto resume = esp_timer_get_time();
                const int dec = decrypt(&ctx, size, nonce.data(), 12,
                    aad, 13, tag.data(), tag.size(), fast_out, fast_out);
                const auto end = esp_timer_get_time();
                TEST_ASSERT_EQUAL_INT(0, dec);
                if (i) {
                    encrypt_us += middle - start;
                    decrypt_us += end - resume;
                }
            }
            TEST_ASSERT_EQUAL_MEMORY(plain, fast_out, size);
            esp_aes_gcm_free(&ctx);
            char line[160];
            std::snprintf(line, sizeof(line), "AES-GCM %s bytes=%u records=%u encrypt_us=%lld decrypt_us=%lld",
                          fast ? "accelerated" : "SDK", static_cast<unsigned>(size), pairs,
                          static_cast<long long>(encrypt_us), static_cast<long long>(decrypt_us));
            unity_log(line);
        }
    }
}
