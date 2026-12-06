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
static DRAM_ATTR Element multiples[256];
static DRAM_ATTR Element multiples_x8[256];
static uint8_t cached_key[32];
static uint8_t cached_key_bytes;
static bool have_subkey;

uint32_t read_word(const uint8_t* bytes) {
    uint32_t word;
    std::memcpy(&word, bytes, sizeof(word));
    return __builtin_bswap32(word);
}

Element read_element(const uint8_t* block) {
    return {read_word(block), read_word(block + 4), read_word(block + 8), read_word(block + 12)};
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
static_assert([] {
    for (uint32_t v : reduction) {
        if (v & 0x1ffffu) return false;
    }
    return true;
}(), "16-bit shift relies on reduction entries occupying only bits 31..17");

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
    for (unsigned i = 0; i < 256; ++i) {
        const auto p = multiples[i];
        multiples_x8[i] = {(p.a >> 8) ^ reduction[p.d & 0xff], (p.b >> 8) | (p.a << 24),
                           (p.c >> 8) | (p.b << 24), (p.d >> 8) | (p.c << 24)};
    }
    have_subkey = true;
}

[[gnu::always_inline]] inline void ghash_step2(uint32_t& za, uint32_t& zb, uint32_t& zc, uint32_t& zd,
                                               uint32_t lo_byte, uint32_t hi_byte) {
    const uint32_t r0 = zd & 0xffu;
    const uint32_t r1 = (zd >> 8) & 0xffu;
    const uint32_t red = reduction[r1] ^ (reduction[r0] >> 8);
    zd = (zd >> 16) | (zc << 16);
    zc = (zc >> 16) | (zb << 16);
    zb = (zb >> 16) | (za << 16);
    za = (za >> 16) ^ red;
    const Element& t1 = multiples_x8[lo_byte];
    const Element& t0 = multiples[hi_byte];
    za ^= t1.a ^ t0.a;
    zb ^= t1.b ^ t0.b;
    zc ^= t1.c ^ t0.c;
    zd ^= t1.d ^ t0.d;
}

[[gnu::noinline]] Element IRAM_ATTR multiply(Element y) {
    const Element& i1 = multiples_x8[y.d & 0xffu];
    const Element& i0 = multiples[(y.d >> 8) & 0xffu];
    uint32_t za = i1.a ^ i0.a;
    uint32_t zb = i1.b ^ i0.b;
    uint32_t zc = i1.c ^ i0.c;
    uint32_t zd = i1.d ^ i0.d;
    ghash_step2(za, zb, zc, zd, (y.d >> 16) & 0xffu, y.d >> 24);
    ghash_step2(za, zb, zc, zd, y.c & 0xffu, (y.c >> 8) & 0xffu);
    ghash_step2(za, zb, zc, zd, (y.c >> 16) & 0xffu, y.c >> 24);
    ghash_step2(za, zb, zc, zd, y.b & 0xffu, (y.b >> 8) & 0xffu);
    ghash_step2(za, zb, zc, zd, (y.b >> 16) & 0xffu, y.b >> 24);
    ghash_step2(za, zb, zc, zd, y.a & 0xffu, (y.a >> 8) & 0xffu);
    ghash_step2(za, zb, zc, zd, (y.a >> 16) & 0xffu, y.a >> 24);
    return {za, zb, zc, zd};
}

void IRAM_ATTR hash_padded(Element& state, const uint8_t* data, size_t size) {
    uint32_t sa = state.a, sb = state.b, sc = state.c, sd = state.d;
    const uint8_t* const end = data + (size & ~size_t{15});
    while (data < end) {
        const Element& i1 = multiples_x8[(sd & 0xffu) ^ data[15]];
        const Element& i0 = multiples[((sd >> 8) & 0xffu) ^ data[14]];
        uint32_t za = i1.a ^ i0.a;
        uint32_t zb = i1.b ^ i0.b;
        uint32_t zc = i1.c ^ i0.c;
        uint32_t zd = i1.d ^ i0.d;
        ghash_step2(za, zb, zc, zd, ((sd >> 16) & 0xffu) ^ data[13], (sd >> 24) ^ data[12]);
        ghash_step2(za, zb, zc, zd, (sc & 0xffu) ^ data[11], ((sc >> 8) & 0xffu) ^ data[10]);
        ghash_step2(za, zb, zc, zd, ((sc >> 16) & 0xffu) ^ data[9], (sc >> 24) ^ data[8]);
        ghash_step2(za, zb, zc, zd, (sb & 0xffu) ^ data[7], ((sb >> 8) & 0xffu) ^ data[6]);
        ghash_step2(za, zb, zc, zd, ((sb >> 16) & 0xffu) ^ data[5], (sb >> 24) ^ data[4]);
        ghash_step2(za, zb, zc, zd, (sa & 0xffu) ^ data[3], ((sa >> 8) & 0xffu) ^ data[2]);
        ghash_step2(za, zb, zc, zd, ((sa >> 16) & 0xffu) ^ data[1], (sa >> 24) ^ data[0]);
        sa = za; sb = zb; sc = zc; sd = zd;
        data += 16;
    }
    state = {sa, sb, sc, sd};
    const size_t rem = size & 15u;
    if (rem) {
        uint8_t tail[16]{};
        std::memcpy(tail, data, rem);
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
    int rc = 0;
    if (!have_subkey || cached_key_bytes != aes.key_bytes ||
        mbedtls_ct_memcmp(cached_key, aes.key, aes.key_bytes) != 0) {
        rc = esp_aes_crypt_ecb(&aes, ESP_AES_ENCRYPT, r.h, r.h);
        if (rc != 0) return rc;
        prepare_table(read_element(r.h));
        std::memcpy(cached_key, aes.key, aes.key_bytes);
        cached_key_bytes = aes.key_bytes;
    }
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
