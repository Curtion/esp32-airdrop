#include <cstddef>
#include <cstdint>

#include "esp_attr.h"

namespace {

template <unsigned ShiftR>
[[gnu::always_inline]] inline void copy_shifted(uint32_t *__restrict d, const uint32_t *__restrict s,
                                                size_t &n, uint8_t *&db, const uint8_t *&sb) {
    constexpr unsigned shift_l = 32u - ShiftR;
    constexpr size_t s_off = ShiftR / 8u;
    uint32_t prev = *s++;
    while (n >= 16) {
        const uint32_t w0 = s[0];
        const uint32_t w1 = s[1];
        const uint32_t w2 = s[2];
        const uint32_t w3 = s[3];
        d[0] = (prev >> ShiftR) | (w0 << shift_l);
        d[1] = (w0 >> ShiftR) | (w1 << shift_l);
        d[2] = (w1 >> ShiftR) | (w2 << shift_l);
        d[3] = (w2 >> ShiftR) | (w3 << shift_l);
        prev = w3;
        s += 4;
        d += 4;
        n -= 16;
    }
    while (n >= 4) {
        const uint32_t w0 = *s++;
        *d++ = (prev >> ShiftR) | (w0 << shift_l);
        prev = w0;
        n -= 4;
    }
    db = reinterpret_cast<uint8_t *>(d);
    sb = reinterpret_cast<const uint8_t *>(s - 1) + s_off;
}

}  // namespace

// ESP32-C5's default RISC-V memcpy issues unaligned 32-bit loads when src and dst
// differ mod 4. On PSRAM (TLS +13, Ethernet +14, HTTP chunk headers), unaligned
// loads incur severe bus/cache penalties (~18x slower than aligned loads).
// This IRAM wrapper keeps every load and store strictly 4-byte aligned.
extern "C" [[gnu::optimize("no-tree-loop-distribute-patterns")]]
void *IRAM_ATTR __wrap_memcpy(void *__restrict dst, const void *__restrict src, size_t n) {
    auto *d = static_cast<uint8_t *>(dst);
    const auto *s = static_cast<const uint8_t *>(src);
    if (n >= 16) {
        while (reinterpret_cast<uintptr_t>(d) & 3u) {
            *d++ = *s++;
            --n;
        }
        auto *dw = reinterpret_cast<uint32_t *>(d);
        const uintptr_t s_off = reinterpret_cast<uintptr_t>(s) & 3u;
        if (s_off == 0) {
            const auto *sw = reinterpret_cast<const uint32_t *>(s);
            while (n >= 32) {
                const uint32_t w0 = sw[0], w1 = sw[1], w2 = sw[2], w3 = sw[3];
                const uint32_t w4 = sw[4], w5 = sw[5], w6 = sw[6], w7 = sw[7];
                dw[0] = w0; dw[1] = w1; dw[2] = w2; dw[3] = w3;
                dw[4] = w4; dw[5] = w5; dw[6] = w6; dw[7] = w7;
                sw += 8;
                dw += 8;
                n -= 32;
            }
            while (n >= 4) {
                *dw++ = *sw++;
                n -= 4;
            }
            d = reinterpret_cast<uint8_t *>(dw);
            s = reinterpret_cast<const uint8_t *>(sw);
        } else {
            const auto *sw = reinterpret_cast<const uint32_t *>(reinterpret_cast<uintptr_t>(s) & ~uintptr_t{3});
            if (s_off == 1) {
                copy_shifted<8>(dw, sw, n, d, s);
            } else if (s_off == 2) {
                copy_shifted<16>(dw, sw, n, d, s);
            } else {
                copy_shifted<24>(dw, sw, n, d, s);
            }
        }
    }
    while (n--) {
        *d++ = *s++;
    }
    return dst;
}
