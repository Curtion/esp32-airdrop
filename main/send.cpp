#include "send.hpp"
#include "send_client.hpp"
#include "discovery.hpp"
#include "tls.hpp"
#include "usb_transport.hpp"

#include <algorithm>
#include <cstring>
#include "esp_attr.h"
#include "esp_timer.h"
#include "freertos/semphr.h"
#include "freertos/task.h"

namespace bridge::send {
namespace {

constexpr uint32_t window = 64 * 1024, grant_step = 32 * 1024, block = 8 * 1024;
constexpr int64_t input_timeout_us = 15'000'000;
EXT_RAM_BSS_ATTR std::array<uint8_t, 128 * 1024> ring;
EXT_RAM_BSS_ATTR std::array<uint8_t, block + 16> chunk;
StaticSemaphore_t mutex_storage, ready_storage, data_storage;
SemaphoreHandle_t mutex, ready, data;

struct Slot {
    send_wire::Start start{};
    uint32_t id{}, lease{}, received{}, allowed{}, end_crc{};
    int64_t input_deadline{};
    Status failure = Status::ok;
    bool launched{}, ended{}, report_abort{};
    Job* running{};
};
Slot slot;

class Guard {
public:
    Guard() { xSemaphoreTake(mutex, portMAX_DELAY); }
    ~Guard() { xSemaphoreGive(mutex); }
};

void cancel_locked(Status reason) {
    if (slot.failure == Status::ok) slot.failure = reason;
    if (slot.running) slot.running->cancelled.store(true);
    xSemaphoreGive(data);
}

// Under the slot lock only try an atomic publication. Retrying tasks drop
// the lock even when the host has stopped reading the IN endpoint.
bool try_event(Type type, std::span<const uint8_t> payload) {
    std::array<uint8_t, header_size + 16> bytes;
    const auto count = encode_frame({type, slot.id, payload}, bytes);
    return count && usb::write_frame(std::span(bytes).first(count), 0);
}

bool grant(Job& job, uint32_t consumed) {
    const uint32_t allowed = std::min(job.start.file_size, consumed + window);
    const auto payload = send_wire::credit(allowed, consumed);
    while (!job.cancelled.load()) {
        {
            Guard guard;
            if (slot.lease != job.lease || slot.failure != Status::ok) return false;
            if (try_event(Type::send_credit, payload)) {
                // Only start a fresh interval when USB can send again. Further
                // wireless progress must not prolong an outstanding grant.
                if (slot.received == slot.allowed && allowed > slot.received)
                    slot.input_deadline = esp_timer_get_time() + input_timeout_us;
                slot.allowed = allowed;
                return true;
            }
        }
        vTaskDelay(1);
    }
    return false;
}

// USB owns the ring head. The sole network worker owns its tail. The read
// span remains reserved until TLS has consumed the encoded chunk. Only this
// worker can grant credits to a successor, including across HELLO(OPEN).
std::span<const uint8_t> next_block(Job& job, uint32_t consumed, uint32_t wanted) {
    const auto offset = consumed % ring.size();
    wanted = std::min<uint32_t>(wanted, ring.size() - offset);
    for (;;) {
        {
            Guard guard;
            if (slot.lease != job.lease || slot.failure != Status::ok) return {};
            if (slot.received - consumed >= wanted) return std::span(ring).subspan(offset, wanted);
        }
        xSemaphoreTake(data, pdMS_TO_TICKS(50));
    }
}

Status verify_end(Job& job, uint32_t crc) {
    for (;;) {
        {
            Guard guard;
            if (slot.lease != job.lease || slot.failure != Status::ok) return Status::aborted;
            if (slot.ended) return slot.end_crc == crc ? Status::ok : Status::crc_error;
        }
        xSemaphoreTake(data, pdMS_TO_TICKS(50));
    }
}

bool write_chunk(tls::Connection& connection, std::span<const uint8_t> bytes) {
    const size_t size = send_wire::stored_chunk(bytes, chunk);
    connection.set_timeout(15);
    return size && connection.write(std::span(chunk).first(size));
}

void finish_job(Job& job, Status result) {
    for (;;) {
        {
            Guard guard;
            if (slot.lease != job.lease) return;
            const auto reason = slot.failure == Status::ok ? result : slot.failure;
            if (slot.report_abort) {
                const uint8_t abort[]{static_cast<uint8_t>(reason)};
                if (try_event(Type::transfer_abort, abort)) slot.report_abort = false;
            }
            const uint8_t payload[]{static_cast<uint8_t>(reason == Status::ok ? State::done : State::failed),
                                    static_cast<uint8_t>(reason)};
            if (!slot.report_abort && try_event(Type::send_state, payload)) {
                // The socket has already closed. Release the shared lease before
                // the USB owner can admit the next SEND_START.
                discovery::release_transfer(job.lease);
                slot = {};
                return;
            }
        }
        vTaskDelay(1);
    }
}

void worker(void*) {
    for (;;) {
        xSemaphoreTake(ready, portMAX_DELAY);
        Job job;
        {
            Guard guard;
            if (!slot.launched) continue;
            slot.launched = false;
            job.start = slot.start;
            job.lease = slot.lease;
            job.cancelled.store(slot.failure != Status::ok);
            slot.running = &job;
        }
        const auto result = send_file(job);
        finish_job(job, result);
    }
}

}  // namespace

bool Job::state(State phase) {
    const uint8_t payload[]{static_cast<uint8_t>(phase), static_cast<uint8_t>(Status::ok)};
    while (!cancelled.load()) {
        {
            Guard guard;
            if (slot.lease != lease || slot.failure != Status::ok) return false;
            if (try_event(Type::send_state, payload)) return true;
        }
        vTaskDelay(1);
    }
    return false;
}

Status Job::stream_archive(tls::Connection& connection) {
    if (!grant(*this, 0)) return Status::aborted;
    std::array<uint8_t, 600> metadata;
    const auto prefix = send_wire::cpio_prefix(start, metadata);
    if (!prefix) return Status::internal;
    if (!write_chunk(connection, std::span(metadata).first(prefix))) return Status::peer_unreachable;
    uint32_t consumed = 0, last_report = 0, crc = 0;
    const auto drain_step = std::min(block, (start.file_size + 3) / 4);
    while (consumed < start.file_size) {
        const bool draining = start.file_size - last_report <= window;
        const uint32_t step = draining ? drain_step : grant_step;
        const uint32_t wanted = std::min({block, last_report + step - consumed, start.file_size - consumed});
        const auto bytes = next_block(*this, consumed, wanted);
        if (bytes.empty()) return Status::aborted;
        if (!write_chunk(connection, bytes)) return connection.timed_out() ? Status::timeout : Status::peer_unreachable;
        crc = crc32(crc, bytes);
        consumed += bytes.size();
        if (consumed - last_report == step || consumed == start.file_size) {
            if (!grant(*this, consumed)) return Status::aborted;
            last_report = consumed;
        }
    }
    const Status result = verify_end(*this, crc);
    if (result != Status::ok) return result;
    const auto suffix = send_wire::cpio_suffix(start, metadata);
    if (!suffix) return Status::internal;
    if (!write_chunk(connection, std::span(metadata).first(suffix)) || !connection.write("0\r\n\r\n"))
        return connection.timed_out() ? Status::timeout : Status::peer_unreachable;
    return Status::ok;
}

esp_err_t init() {
    mutex = xSemaphoreCreateMutexStatic(&mutex_storage);
    ready = xSemaphoreCreateBinaryStatic(&ready_storage);
    data = xSemaphoreCreateBinaryStatic(&data_storage);
    return xTaskCreate(worker, "airdrop_send", 12 * 1024, nullptr, 4, nullptr) == pdPASS ? ESP_OK : ESP_ERR_NO_MEM;
}

Status reserve(Frame start) {
    const auto manifest = send_wire::decode_start(start.payload);
    if (!manifest) return Status::invalid_arg;
    const auto lease = discovery::acquire_transfer(health::TransferActivity::sending);
    if (!lease) return Status::busy;
    Guard guard;
    slot.start = *manifest;
    slot.id = start.id;
    slot.lease = lease;
    return Status::ok;
}

void launch() {
    Guard guard;
    slot.launched = true;
    xSemaphoreGive(ready);
}

void close_session() {
    Guard guard;
    if (!slot.lease) return;
    cancel_locked(Status::aborted);
    discovery::release_transfer(slot.lease);
    slot = {};
}

void bad_usb_frame() {
    Guard guard;
    if (!slot.lease || slot.failure != Status::ok) return;
    slot.report_abort = true;
    cancel_locked(Status::crc_error);
}

void expire() {
    Guard guard;
    if (slot.failure == Status::ok && slot.input_deadline && esp_timer_get_time() >= slot.input_deadline)
        cancel_locked(Status::timeout);
}

bool dispatch(Frame frame) {
    Guard guard;
    if (!slot.lease || frame.id != slot.id || slot.failure != Status::ok) return false;
    const auto bytes = frame.payload;
    if (frame.type == Type::transfer_abort) {
        if (bytes.size() != 1) return false;
        const auto reason = static_cast<Status>(bytes[0]);
        cancel_locked(reason == Status::ok || reason > Status::internal ? Status::aborted : reason);
    } else if (frame.type == Type::send_data) {
        if (bytes.empty() || bytes.size() > slot.allowed - slot.received || slot.ended) {
            cancel_locked(Status::invalid_arg);
            return false;
        }
        const size_t offset = slot.received % ring.size();
        const size_t first = std::min(bytes.size(), ring.size() - offset);
        std::memcpy(ring.data() + offset, bytes.data(), first);
        std::memcpy(ring.data(), bytes.data() + first, bytes.size() - first);
        slot.received += bytes.size();
        // A full window can legitimately wait for wireless progress. After the
        // final byte, the host still owes SEND_END even if it keeps PINGing.
        const bool waiting_for_host = slot.received < slot.allowed || slot.received == slot.start.file_size;
        slot.input_deadline = waiting_for_host ? esp_timer_get_time() + input_timeout_us : 0;
        xSemaphoreGive(data);
    } else if (frame.type == Type::send_end) {
        if (slot.ended || bytes.size() != 12) {
            cancel_locked(Status::invalid_arg);
            return false;
        }
        uint64_t total = 0;
        for (size_t i = 0; i < 8; ++i) total |= uint64_t{bytes[i]} << (8 * i);
        if (total != slot.received || total != slot.start.file_size) {
            cancel_locked(Status::crc_error);
            return false;
        }
        for (size_t i = 0; i < 4; ++i) slot.end_crc |= uint32_t{bytes[8 + i]} << (8 * i);
        slot.ended = true;
        slot.input_deadline = 0;
        xSemaphoreGive(data);
    }
    return true;
}

}  // namespace bridge::send
