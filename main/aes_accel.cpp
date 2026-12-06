#include "aes/esp_aes_gcm.h"
#include "esp_attr.h"
#include "esp_memory_utils.h"
#include "freertos/FreeRTOS.h"
#include "freertos/semphr.h"
extern "C" {
#include "mbedtls/constant_time.h"
}
#include "mbedtls/platform_util.h"
#include "psa/crypto.h"

#include <algorithm>
#include <array>
#include <cstdint>
#include <cstring>

extern "C" {
decltype(esp_aes_crypt_cbc) __real_esp_aes_crypt_cbc;
decltype(esp_aes_gcm_crypt_and_tag) __real_esp_aes_gcm_crypt_and_tag;
decltype(esp_aes_gcm_auth_decrypt) __real_esp_aes_gcm_auth_decrypt;
}

namespace {
// One internal, word-aligned buffer fits 255 complete AES blocks in one GDMA descriptor.
constexpr size_t chunk_size = 4080;
alignas(16) static DMA_ATTR uint8_t chunk[chunk_size];
StaticSemaphore_t mutex_storage;
const SemaphoreHandle_t mutex = xSemaphoreCreateMutexStatic(&mutex_storage);

struct ChunkLock {
    ChunkLock() { xSemaphoreTake(mutex, portMAX_DELAY); }
    ~ChunkLock() { xSemaphoreGive(mutex); }
};

bool partially_overlaps(const uint8_t* first, const uint8_t* second, size_t length) {
    const auto a = reinterpret_cast<uintptr_t>(first);
    const auto b = reinterpret_cast<uintptr_t>(second);
    return a != b && std::max(a, b) - std::min(a, b) < length;
}

bool record_mode(int mode) {
    return mode == ESP_AES_ENCRYPT || mode == ESP_AES_DECRYPT;
}

bool supported_key(const esp_aes_context& aes) {
    return aes.key_bytes == 16 || aes.key_bytes == 32;
}

// GHASH uses big-endian polynomial order. The high bit of the first word represents 1.
struct Element {
    uint32_t a, b, c, d;

    Element operator^(Element other) const {
        return {a ^ other.a, b ^ other.b, c ^ other.c, d ^ other.d};
    }
};

static_assert(sizeof(Element) == 16);
constexpr uint32_t polynomial = 0xe1000000;
static Element multiples[256];
static bool have_subkey;

uint32_t read_word(const uint8_t* bytes) {
    uint32_t word;
    std::memcpy(&word, bytes, sizeof(word));
    return __builtin_bswap32(word);
}

Element read_element(const uint8_t* block) {
    return {read_word(block), read_word(block + 4), read_word(block + 8), read_word(block + 12)};
}

void prepare_table(Element h) {
    // Entry 128 is H itself. Publish the new table under the same lock that protects its users.
    if (have_subkey && mbedtls_ct_memcmp(&h, &multiples[128], sizeof(h)) == 0) return;
    multiples[128] = h;
    for (unsigned i = 64; i != 0; i >>= 1) {
        const auto p = multiples[2 * i];
        multiples[i] = {(p.a >> 1) ^ ((0u - (p.d & 1u)) & polynomial),
                        (p.b >> 1) | (p.a << 31), (p.c >> 1) | (p.b << 31),
                        (p.d >> 1) | (p.c << 31)};
    }
    for (unsigned i = 2; i <= 128; i <<= 1) {
        for (unsigned j = 1; j < i; ++j) multiples[i + j] = multiples[i] ^ multiples[j];
    }
    have_subkey = true;
}

constexpr auto make_reduction_table() {
    std::array<uint32_t, 256> table{};
    for (unsigned i = 0; i < table.size(); ++i) {
        for (unsigned bit = 0; bit < 8; ++bit) {
            if (i & (1u << bit)) table[i] ^= polynomial >> (7 - bit);
        }
    }
    return table;
}

static DRAM_ATTR constexpr auto reduction = make_reduction_table();

inline Element multiply_byte(Element z, uint32_t byte) {
    const Element shifted{(z.a >> 8) ^ reduction[z.d & 0xff], (z.b >> 8) | (z.a << 24),
                          (z.c >> 8) | (z.b << 24), (z.d >> 8) | (z.c << 24)};
    return shifted ^ multiples[byte & 0xff];
}

[[gnu::always_inline]] inline Element multiply_word(Element z, uint32_t word) {
    z = multiply_byte(z, word);
    z = multiply_byte(z, word >> 8);
    z = multiply_byte(z, word >> 16);
    return multiply_byte(z, word >> 24);
}

Element multiply(Element y) {
    auto z = multiples[y.d & 0xff];
    z = multiply_byte(z, y.d >> 8);
    z = multiply_byte(z, y.d >> 16);
    z = multiply_byte(z, y.d >> 24);
    z = multiply_word(z, y.c);
    z = multiply_word(z, y.b);
    return multiply_word(z, y.a);
}

void hash_padded(Element& state, const uint8_t* data, size_t size) {
    while (size >= 16) {
        state = multiply(state ^ read_element(data));
        data += 16;
        size -= 16;
    }
    if (size) {
        uint8_t tail[16]{};
        std::memcpy(tail, data, size);
        state = multiply(state ^ read_element(tail));
    }
}

bool supports_gcm(esp_gcm_context* ctx, int mode, size_t size, const uint8_t* iv, size_t iv_len,
                  const uint8_t* aad, size_t aad_len, const uint8_t* in, uint8_t* out, size_t tag_len) {
    return mutex && ctx && supported_key(ctx->aes_ctx) && record_mode(mode) && iv && iv_len == 12 &&
           (!aad_len || aad) && aad_len < (1u << 29) && tag_len >= 4 && tag_len <= 16 &&
           in && out && !partially_overlaps(in, out, size);
}

struct Record {
    alignas(4) uint8_t h[16]{}, counter[16]{}, mask[16]{}, stream[16]{};
    Element hash{};
    ~Record() { mbedtls_platform_zeroize(this, sizeof(*this)); }
};

int crypt_record(esp_aes_context& aes, int mode, size_t size, const uint8_t* iv,
                 const uint8_t* aad, size_t aad_len, const uint8_t* in, uint8_t* out,
                 uint8_t* tag, size_t tag_len) {
    ChunkLock lock;
    Record r;
    int rc = esp_aes_crypt_ecb(&aes, ESP_AES_ENCRYPT, r.h, r.h);
    if (rc != 0) return rc;
    prepare_table(read_element(r.h));
    std::memcpy(r.counter, iv, 12);
    r.counter[15] = 1;
    rc = esp_aes_crypt_ecb(&aes, ESP_AES_ENCRYPT, r.counter, r.mask);
    if (rc != 0) return rc;
    r.counter[15] = 2;

    hash_padded(r.hash, aad, aad_len);
    size_t offset = 0;
    while (offset < size) {
        const size_t count = std::min(size - offset, chunk_size);
        std::memcpy(chunk, in + offset, count);
        if (mode == ESP_AES_DECRYPT) hash_padded(r.hash, chunk, count);
        size_t stream_offset = 0;
        rc = esp_aes_crypt_ctr(&aes, count, &stream_offset, r.counter, r.stream, chunk, chunk);
        if (rc != 0) break;
        if (mode == ESP_AES_ENCRYPT) hash_padded(r.hash, chunk, count);
        std::memcpy(out + offset, chunk, count);
        offset += count;
    }
    mbedtls_platform_zeroize(chunk, std::min(size, chunk_size));
    if (rc != 0) {
        mbedtls_platform_zeroize(out, size);
        return rc;
    }
    // SP 800-38D appends two big-endian 64-bit bit counts.
    const uint64_t aad_bits = static_cast<uint64_t>(aad_len) * 8;
    const uint64_t text_bits = static_cast<uint64_t>(size) * 8;
    const Element lengths{static_cast<uint32_t>(aad_bits >> 32), static_cast<uint32_t>(aad_bits),
                          static_cast<uint32_t>(text_bits >> 32), static_cast<uint32_t>(text_bits)};
    r.hash = multiply(r.hash ^ lengths) ^ read_element(r.mask);
    r.hash = {__builtin_bswap32(r.hash.a), __builtin_bswap32(r.hash.b),
              __builtin_bswap32(r.hash.c), __builtin_bswap32(r.hash.d)};
    std::memcpy(tag, &r.hash, tag_len);
    return 0;
}
} // namespace

extern "C" int __wrap_esp_aes_gcm_crypt_and_tag(esp_gcm_context* ctx, int mode, size_t size,
    const uint8_t* iv, size_t iv_len, const uint8_t* aad, size_t aad_len, const uint8_t* input,
    uint8_t* output, size_t tag_len, uint8_t* tag) {
    if (!tag) return PSA_ERROR_INVALID_ARGUMENT;
    if (!supports_gcm(ctx, mode, size, iv, iv_len, aad, aad_len, input, output, tag_len)) {
        return __real_esp_aes_gcm_crypt_and_tag(ctx, mode, size, iv, iv_len, aad, aad_len,
                                                input, output, tag_len, tag);
    }
    return crypt_record(ctx->aes_ctx, mode, size, iv, aad, aad_len, input, output, tag, tag_len);
}

extern "C" int __wrap_esp_aes_gcm_auth_decrypt(esp_gcm_context* ctx, size_t size,
    const uint8_t* iv, size_t iv_len, const uint8_t* aad, size_t aad_len, const uint8_t* tag,
    size_t tag_len, const uint8_t* input, uint8_t* output) {
    if (!tag) return PSA_ERROR_INVALID_ARGUMENT;
    if (!supports_gcm(ctx, ESP_AES_DECRYPT, size, iv, iv_len, aad, aad_len, input, output, tag_len)) {
        return __real_esp_aes_gcm_auth_decrypt(ctx, size, iv, iv_len, aad, aad_len,
                                               tag, tag_len, input, output);
    }
    uint8_t expected[16], actual[16];
    std::memcpy(expected, tag, tag_len);
    int rc = crypt_record(ctx->aes_ctx, ESP_AES_DECRYPT, size, iv, aad, aad_len,
                          input, output, actual, tag_len);
    if (rc == 0 && mbedtls_ct_memcmp(expected, actual, tag_len) != 0) {
        mbedtls_platform_zeroize(output, size);
        rc = PSA_ERROR_INVALID_SIGNATURE;
    }
    mbedtls_platform_zeroize(actual, sizeof(actual));
    mbedtls_platform_zeroize(expected, sizeof(expected));
    return rc;
}

extern "C" int __wrap_esp_aes_crypt_cbc(esp_aes_context* ctx, int mode, size_t size,
    uint8_t iv[16], const uint8_t* input, uint8_t* output) {
    if (!mutex || !ctx || !supported_key(*ctx) || !record_mode(mode) || !iv || !input || !output ||
        size < 256 || size % 16 != 0 || partially_overlaps(input, output, size) ||
        !(esp_ptr_external_ram(input) || esp_ptr_external_ram(output))) {
        return __real_esp_aes_crypt_cbc(ctx, mode, size, iv, input, output);
    }
    ChunkLock lock;
    int rc = 0;
    for (size_t offset = 0; offset < size;) {
        const size_t count = std::min(size - offset, chunk_size);
        std::memcpy(chunk, input + offset, count);
        rc = __real_esp_aes_crypt_cbc(ctx, mode, count, iv, chunk, chunk);
        if (rc != 0) {
            mbedtls_platform_zeroize(output, size);
            break;
        }
        std::memcpy(output + offset, chunk, count);
        offset += count;
    }
    mbedtls_platform_zeroize(chunk, std::min(size, chunk_size));
    return rc;
}
