#include "business_log.hpp"
#include "frame.hpp"
#include "usb_transport.hpp"

#include <algorithm>
#include <atomic>
#include <cstdarg>
#include <cstdio>
#include <cstring>

#include "esp_attr.h"
#include "esp_timer.h"

namespace bridge::business_log {
namespace {

constexpr const char *tags[]{"AD_SYS", "AD_AWDL", "AD_MDNS", "AD_AIRDROP", "AD_BLE", "AD_USB"};
constexpr size_t max_text = 256;
constexpr size_t fields = 8;
struct Record {
    std::array<uint8_t, fields + max_text + 1> bytes;
    uint16_t length;
};

EXT_RAM_BSS_ATTR std::array<Record, 16> queue;
uint32_t head, tail;
std::atomic<LogLevel> threshold{LogLevel::off};
std::atomic<uint32_t> generation{};
std::atomic<uint32_t> drop_count{};
portMUX_TYPE queue_lock = portMUX_INITIALIZER_UNLOCKED;

// Formatters may truncate a UTF-8 character or include terminal colour
// sequences. Compact only complete Unicode scalars and printable text in place.
size_t plain_text(uint8_t *text, size_t size) {
    size_t out = 0;
    for (size_t pos = 0; pos < size;) {
        const auto b = text[pos++];
        const bool c1 = b == 0xc2 && pos < size && text[pos] >= 0x80 && text[pos] <= 0x9f;
        if (b == 0x1b || c1) {
            if (pos == size) {
                continue;
            }
            // C1 controls can be encoded as ESC + final or as a Unicode scalar.
            const auto final = c1 ? text[pos++] - 0x40 : text[pos++];
            if (final == '[') {
                while (pos < size && text[pos] >= 0x20 && text[pos] <= 0x3f) {
                    ++pos;
                }
                if (pos < size && text[pos] >= 0x40 && text[pos] <= 0x7e) {
                    ++pos;
                }
            } else if (final == ']' || final == 'P' || final == 'X' || final == '^' || final == '_') {
                while (pos < size && text[pos] != 0x07) {
                    if (pos + 1 < size && ((text[pos] == 0x1b && text[pos + 1] == 0x5c) ||
                                           (text[pos] == 0xc2 && text[pos + 1] == 0x9c))) {
                        ++pos;
                        break;
                    }
                    ++pos;
                }
                pos += pos < size;
            }
            continue;
        }
        if (b < 0x20 || b == 0x7f) {
            continue;
        }
        if (b < 0x80) {
            text[out++] = b;
            continue;
        }
        if (b < 0xc2 || b > 0xf4) {
            continue;
        }
        const size_t extra = b < 0xe0 ? 1 : (b < 0xf0 ? 2 : 3);
        if (size - pos < extra) {
            continue;
        }
        const auto second = text[pos];
        if ((b == 0xe0 && second < 0xa0) || (b == 0xed && second >= 0xa0) ||
            (b == 0xf0 && second < 0x90) || (b == 0xf4 && second >= 0x90) ||
            !std::all_of(text + pos, text + pos + extra, [](uint8_t c) { return (c & 0xc0) == 0x80; })) {
            continue;
        }
        std::memmove(text + out, text + pos - 1, 1 + extra);
        out += 1 + extra;
        pos += extra;
    }
    return out;
}

}  // namespace

void init() {
    for (auto tag : tags) {
        esp_log_level_set(tag, ESP_LOG_DEBUG);
    }
}

void reset_session(LogLevel level) {
    portENTER_CRITICAL(&queue_lock);
    ++generation;
    tail = head;
    threshold = level;
    portEXIT_CRITICAL(&queue_lock);
}

void set_level(LogLevel level) {
    portENTER_CRITICAL(&queue_lock);
    if (level < threshold) {
        // Discard records the host opted out of before acknowledging the change.
        auto kept = tail;
        for (auto pos = tail; pos != head; ++pos) {
            auto &entry = queue[pos % queue.size()];
            if (entry.bytes[0] <= static_cast<uint8_t>(level)) {
                if (kept != pos) {
                    queue[kept % queue.size()] = entry;
                }
                ++kept;
            }
        }
        head = kept;
    }
    threshold = level;
    portEXIT_CRITICAL(&queue_lock);
}

const char *uart_tag(LogModule module) {
    return tags[static_cast<size_t>(module)];
}

void enqueue(LogLevel level, LogModule module, const char *format, ...) {
    const uint32_t session = generation.load();
    if (level > threshold.load()) {
        return;
    }
    const auto now = static_cast<uint32_t>(esp_timer_get_time() / 1000);
    Record entry{};
    auto *text = entry.bytes.data() + fields;
    va_list args;
    va_start(args, format);
    const int count = std::vsnprintf(reinterpret_cast<char *>(text), max_text + 1, format, args);
    va_end(args);
    if (count < 0) {
        return;
    }
    const size_t n = plain_text(text, std::min(static_cast<size_t>(count), max_text));
    entry.bytes[0] = static_cast<uint8_t>(level);
    entry.bytes[1] = static_cast<uint8_t>(module);
    for (size_t i = 0; i < 4; ++i) {
        entry.bytes[2 + i] = static_cast<uint8_t>(now >> (8 * i));
    }
    entry.bytes[6] = static_cast<uint8_t>(n);
    entry.bytes[7] = static_cast<uint8_t>(n >> 8);
    entry.length = fields + n;

    portENTER_CRITICAL(&queue_lock);
    if (session == generation && level <= threshold) {
        if (head - tail < queue.size()) {
            queue[head++ % queue.size()] = entry;
        } else {
            ++drop_count;
        }
    }
    portEXIT_CRITICAL(&queue_lock);
}

void flush() {
    // Bound each pass so continuous producers cannot starve USB commands.
    for (size_t i = 0; i < queue.size(); ++i) {
        Record entry;
        portENTER_CRITICAL(&queue_lock);
        if (head == tail) {
            portEXIT_CRITICAL(&queue_lock);
            break;
        }
        entry = queue[tail % queue.size()];
        portEXIT_CRITICAL(&queue_lock);

        std::array<uint8_t, header_size + fields + max_text> bytes;
        const auto size = encode_frame({Type::log, 0, std::span(entry.bytes).first(entry.length)}, bytes);
        if (!usb::write_frame(std::span(bytes).first(size), pdMS_TO_TICKS(5))) {
            // Keep the record queued across brief bulk-transfer writer contention;
            // sustained backpressure still drops new records when the queue fills.
            break;
        }
        portENTER_CRITICAL(&queue_lock);
        if (head != tail) {
            ++tail;
        }
        portEXIT_CRITICAL(&queue_lock);
    }
}

uint32_t dropped() {
    return drop_count.load();
}

}  // namespace bridge::business_log
