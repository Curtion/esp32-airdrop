#include "receive.hpp"
#include "bplist.hpp"
#include "discovery.hpp"
#include "identity.hpp"
#include "receive_protocol.hpp"
#include "receive_window.hpp"
#include "tls.hpp"
#include "usb_transport.hpp"

#include <algorithm>
#include <atomic>
#include <cstring>
#include <limits>

#include "esp_attr.h"
#include "esp_timer.h"
#include "freertos/semphr.h"
#include "freertos/task.h"

namespace bridge::receive {
namespace {

using Address = std::array<uint8_t, 16>;
constexpr uint64_t archive_limit = 1ull << 30;
constexpr int64_t reservation_us = 30'000'000;
constexpr int64_t ask_timeout_us = 60'000'000;
constexpr int64_t credit_timeout_us = 15'000'000;
constexpr int64_t ack_timeout_us = 120'000'000;
constexpr int64_t tail_flush_us = 50'000;
enum class Phase {
    idle, ask, waiting_ask_reply, approved, reserved, admitted, upload, draining_end, waiting_ack, committed
};

StaticSemaphore_t mutex_storage, ask_buffer_storage, space_storage, work_storage, result_storage;
SemaphoreHandle_t mutex, ask_buffer_mutex, space, work, result;
EXT_RAM_BSS_ATTR std::array<uint8_t, 128 * 1024> ring;
EXT_RAM_BSS_ATTR std::array<uint8_t, bplist::max_ask_bytes> ask_buffer;
struct Slot {
    Phase phase{};
    uint32_t id{}, lease{};
    Address peer{};
    bplist::AskMetadata metadata{};
    int64_t deadline{};
    int64_t last_append_us{};
    std::atomic_bool* cancelled{};
    size_t read{}, write{}, used{};
    std::array<uint8_t, 24> begin{};
    ArchiveDigest digest{};
    ReceiveWindow window{};
    bool ask_sent{}, began{}, chunked{}, has_pending_ack{};
    std::array<uint8_t, 8> pending_ack{};
};
Slot slot;
uint32_t session_generation, next_generation, last_id = 0x80000000, pumping_id;

class Guard {
public:
    Guard() { xSemaphoreTake(mutex, portMAX_DELAY); }
    ~Guard() { xSemaphoreGive(mutex); }
};

bool send(Type type, uint32_t id, std::span<const uint8_t> payload, TickType_t timeout = 0) {
    std::array<uint8_t, header_size> header;
    return encode_header(type, id, payload.size(), crc32(0, payload), header) &&
           usb::write_frame_parts(header, payload, timeout);
}

struct PendingAbort {
    uint32_t id{};
    Status reason{};
};
PendingAbort pending_abort;

bool send_abort(TickType_t timeout) {
    const uint8_t payload[]{static_cast<uint8_t>(pending_abort.reason)};
    if (!send(Type::transfer_abort, pending_abort.id, payload, timeout)) return false;
    pending_abort = {};
    return true;
}

// All slot changes and complete frame publications use the same lock. A USB
// writer never waits indefinitely while holding it, even with IN stalled.
void release(Status reason) {
    if (slot.phase == Phase::idle) return;
    if (slot.cancelled) slot.cancelled->store(true);
    if (slot.ask_sent && reason != Status::ok) {
        pending_abort = {slot.id, reason};
        if (!send_abort(pdMS_TO_TICKS(10))) xSemaphoreGive(work);
    }
    discovery::release_transfer(slot.lease);
    slot = {};
    xSemaphoreGive(space);
    xSemaphoreGive(result);
}

void expire_locked() {
    if (slot.deadline && esp_timer_get_time() >= slot.deadline) release(Status::timeout);
}

uint32_t claim(bool ask, const Address& peer, uint32_t& generation,
               std::atomic_bool& cancelled) {
    Guard guard;
    expire_locked();
    if (!session_generation || (generation && generation != session_generation)) return 0;
    if (slot.phase == Phase::idle) {
        if (!ask) return 0;
        slot.lease = discovery::acquire_transfer(health::TransferActivity::receiving);
        if (!slot.lease) return 0;
        if (++last_id < 0x80000001) last_id = 0x80000001;
        slot.id = last_id;
        slot.peer = peer;
    } else if (ask || slot.phase != Phase::reserved || slot.peer != peer) {
        return 0;
    }
    generation = session_generation;
    slot.cancelled = &cancelled;
    slot.phase = ask ? Phase::ask : Phase::admitted;
    slot.deadline = ask ? esp_timer_get_time() + reservation_us : 0;
    return slot.id;
}

bool start_upload(uint32_t id, uint64_t length, bool chunked) {
    Guard guard;
    if (slot.id != id || slot.phase != Phase::admitted) return false;
    slot.phase = Phase::upload;
    slot.chunked = chunked;
    slot.begin = receive_begin(slot.peer, slot.metadata.expected_files, length, slot.metadata.expected_size);
    xSemaphoreGive(work);
    return true;
}

bool apply_ack_locked(std::span<const uint8_t> payload) {
    if (slot.phase != Phase::upload && slot.phase != Phase::draining_end &&
        slot.phase != Phase::waiting_ack) return false;
    const auto status = slot.digest.ack_status(payload);
    if (!status) return false;
    if (slot.phase == Phase::waiting_ack && slot.deadline && esp_timer_get_time() >= slot.deadline) {
        release(Status::timeout);
        return true;
    }
    if (*status != Status::ok) {
        release(*status);
        return true;
    }
    if ((slot.phase == Phase::upload && !slot.chunked) || slot.used) {
        release(Status::crc_error);
        return true;
    }
    const bool early = slot.phase == Phase::upload;
    slot.deadline = 0;
    slot.phase = Phase::committed;
    if (early && slot.cancelled) slot.cancelled->store(true);
    xSemaphoreGive(result);
    return true;
}

// The sole consumer uses contiguous sections of the PSRAM ring. CRC and USB
// framing execute outside the slot mutex so HTTP/TLS decryption is never
// stalled on USB writes, while blocking on USB TX space eliminates spin-wait retries.
bool pump(bool& wait_flush) {
    wait_flush = false;
    uint32_t id = 0;
    size_t read_pos = 0, count = 0;
    {
        Guard guard;
        // A stalled IN endpoint may free space long after cancellation. Publish
        // the old terminal frame before admitting any bytes from the next job.
        if (pending_abort.id && !send_abort(0)) return true;
        if (slot.phase == Phase::waiting_ask_reply && !slot.ask_sent) {
            std::array<uint8_t, max_receive_ask> payload;
            const auto size = receive_ask(slot.peer, slot.metadata, payload);
            slot.ask_sent = send(Type::recv_ask, slot.id, std::span(payload).first(size), pdMS_TO_TICKS(10));
            return !slot.ask_sent;
        }
        if (slot.phase != Phase::upload && slot.phase != Phase::draining_end) return false;
        if (!slot.began) {
            if (!send(Type::recv_begin, slot.id, slot.begin, pdMS_TO_TICKS(10))) return true;
            slot.began = true;
        }
        const bool flush_tail = slot.phase != Phase::upload ||
                                (slot.last_append_us && esp_timer_get_time() - slot.last_append_us >= tail_flush_us);
        if (slot.used && (slot.used >= max_payload || flush_tail)) {
            // Only DATA consumes credit. An empty ring must still publish END
            // when the host has not yet credited the final frame.
            if (!slot.window.available()) {
                if (!slot.deadline) slot.deadline = esp_timer_get_time() + credit_timeout_us;
                return false;  // Sleep until credit arrives or the watchdog expires the slot.
            }
            id = slot.id;
            read_pos = slot.read;
            count = std::min({max_payload, slot.used, ring.size() - slot.read});
            pumping_id = id;
        } else if (!slot.used && slot.phase == Phase::draining_end) {
            if (!send(Type::recv_end, slot.id, slot.digest.summary(), pdMS_TO_TICKS(10)))
                return true;
            slot.phase = Phase::waiting_ack;
            slot.deadline = esp_timer_get_time() + ack_timeout_us;
            return false;
        } else {
            wait_flush = slot.used > 0 && slot.phase == Phase::upload;
            return false;
        }
    }

    const auto bytes = std::span(ring).subspan(read_pos, count);
    const uint32_t chunk_crc = crc32(0, bytes);
    std::array<uint8_t, header_size> hdr;
    const bool ok_hdr = encode_header(Type::recv_data, id, count, chunk_crc, hdr);
    const bool wrote = ok_hdr && usb::write_frame_parts(hdr, bytes, pdMS_TO_TICKS(20));

    Guard guard;
    pumping_id = 0;
    if (!wrote) {
        if (slot.id == id) slot.window.write_failed();
        if (slot.id == id && slot.has_pending_ack && slot.pending_ack[1] != static_cast<uint8_t>(Status::ok)) {
            slot.has_pending_ack = false;
            apply_ack_locked(slot.pending_ack);
        }
        xSemaphoreGive(space);
        return true;
    }
    if (slot.id == id && (slot.phase == Phase::upload || slot.phase == Phase::draining_end)) {
        slot.window.published();
        slot.digest.append_precomputed(count, chunk_crc);
        slot.read = (slot.read + count) % ring.size();
        slot.used -= count;
        xSemaphoreGive(space);
        if (slot.has_pending_ack) {
            slot.has_pending_ack = false;
            apply_ack_locked(slot.pending_ack);
        } else if (slot.used >= max_payload || slot.phase != Phase::upload) {
            xSemaphoreGive(work);
        } else if (slot.used > 0) {
            wait_flush = true;
        }
    } else {
        xSemaphoreGive(space);
    }
    return false;
}

void usb_sender(void*) {
    bool wait_flush = false;
    for (;;) {
        xSemaphoreTake(work, wait_flush ? pdMS_TO_TICKS(50) : portMAX_DELAY);
        while (pump(wait_flush)) vTaskDelay(1);
    }
}

bool append(void* context, std::span<const uint8_t> bytes) {
    const auto id = *static_cast<const uint32_t*>(context);
    while (!bytes.empty()) {
        {
            Guard guard;
            if (slot.phase != Phase::upload || slot.id != id) return false;
            if (!pumping_id || pumping_id == id) {
                const size_t count = std::min({bytes.size(), ring.size() - slot.used, ring.size() - slot.write});
                if (count) {
                    const bool was_empty = slot.used == 0;
                    std::memcpy(ring.data() + slot.write, bytes.data(), count);
                    slot.write = (slot.write + count) % ring.size();
                    slot.used += count;
                    slot.last_append_us = esp_timer_get_time();
                    bytes = bytes.subspan(count);
                    if (!slot.deadline && (was_empty || slot.used >= max_payload)) xSemaphoreGive(work);
                    continue;
                }
            }
        }
        xSemaphoreTake(space, pdMS_TO_TICKS(50));
    }
    return true;
}

Status await_ack(uint32_t id) {
    {
        Guard guard;
        if (slot.id != id) return Status::aborted;
        if (slot.phase == Phase::committed) return Status::ok;
        if (slot.phase != Phase::upload) return Status::aborted;
        slot.phase = Phase::draining_end;
        xSemaphoreGive(work);
    }
    for (;;) {
        {
            Guard guard;
            if (slot.id != id) return Status::aborted;
            if (slot.phase == Phase::committed) return Status::ok;
        }
        xSemaphoreTake(result, pdMS_TO_TICKS(100));
    }
}

struct AskBody {
    size_t size{};
    static bool append(void* context, std::span<const uint8_t> data) {
        auto& body = *static_cast<AskBody*>(context);
        if (body.size <= ask_buffer.size() && data.size() <= ask_buffer.size() - body.size) {
            std::memcpy(ask_buffer.data() + body.size, data.data(), data.size());
            body.size += data.size();
        } else {
            body.size = ask_buffer.size() + 1;
        }
        return true;
    }
};

bool read_ask(http::Reader& reader, const http::Request& request, uint32_t id) {
    // An invalidated worker may still be unwinding its read as the next Ask arrives.
    // Only HTTP readers share this mutex. USB and the session watchdog never take it.
    xSemaphoreTake(ask_buffer_mutex, portMAX_DELAY);
    AskBody body;
    const bool complete = reader.stream_body(request, std::numeric_limits<uint64_t>::max(), AskBody::append, &body);
    const auto metadata = complete && body.size <= ask_buffer.size()
        ? bplist::read_ask(std::span(ask_buffer).first(body.size)) : bplist::AskMetadata{};
    xSemaphoreGive(ask_buffer_mutex);
    if (!complete) return false;
    Guard guard;
    if (slot.id != id || slot.phase != Phase::ask) return false;
    slot.metadata = metadata;
    slot.phase = Phase::waiting_ask_reply;
    slot.deadline = esp_timer_get_time() + ask_timeout_us;
    xSemaphoreGive(work);
    return true;
}

bool await_decision(tls::Connection& connection, uint32_t id) {
    for (;;) {
        const bool connected = connection.poll_open();
        {
            Guard guard;
            expire_locked();
            if (slot.id != id) return false;
            if (!connected) {
                release(Status::aborted);
                return false;
            }
            if (slot.phase == Phase::approved) {
                slot.phase = Phase::reserved;
                slot.deadline = esp_timer_get_time() + reservation_us;
                return true;
            }
        }
        xSemaphoreTake(result, pdMS_TO_TICKS(50));
    }
}

}  // namespace

esp_err_t init() {
    mutex = xSemaphoreCreateMutexStatic(&mutex_storage);
    ask_buffer_mutex = xSemaphoreCreateMutexStatic(&ask_buffer_storage);
    space = xSemaphoreCreateBinaryStatic(&space_storage);
    work = xSemaphoreCreateBinaryStatic(&work_storage);
    result = xSemaphoreCreateBinaryStatic(&result_storage);
    return xTaskCreate(usb_sender, "receive_usb", 3584, nullptr, 6, nullptr) == pdPASS ? ESP_OK : ESP_ERR_NO_MEM;
}

void open_session() {
    Guard guard;
    if (++next_generation == 0) ++next_generation;
    session_generation = next_generation;
    discovery::open();
}

void close_session(bool replacing) {
    Guard guard;
    session_generation = 0;
    release(Status::aborted);
    // HELLO(OPEN) invalidates the previous host's transaction. Any bytes already
    // in the TX ring precede HELLO_ACK; never append an old abort after it.
    if (replacing) pending_abort = {};
    discovery::close();
}

void expire() {
    Guard guard;
    expire_locked();
}

void bad_usb_frame() {
    Guard guard;
    release(Status::crc_error);
}

bool dispatch(Frame frame) {
    Guard guard;
    expire_locked();
    if (frame.id != slot.id) return false;
    if (frame.type == Type::recv_ask_reply) {
        const auto accept = ask_decision(frame.payload);
        if (slot.phase != Phase::waiting_ask_reply || !slot.ask_sent || !accept.has_value()) return false;
        if (*accept) {
            slot.phase = Phase::approved;
            slot.deadline = 0;
            xSemaphoreGive(result);
        } else {
            release(Status::ok);
        }
        return true;
    }
    if (frame.type == Type::transfer_abort && frame.payload.size() == 1) {
        release(Status::ok);  // The host already knows the terminal reason.
        return true;
    }
    if (frame.type == Type::recv_credit) {
        if ((slot.phase != Phase::upload && slot.phase != Phase::draining_end) ||
            !slot.window.credit(frame.payload, pumping_id == slot.id)) return false;
        if (slot.deadline) {
            slot.deadline = 0;
            xSemaphoreGive(work);
        }
        return true;
    }
    if (frame.type != Type::recv_ack || frame.payload.size() != 8 || frame.payload[0] != 0) return false;
    if (slot.phase != Phase::upload && slot.phase != Phase::draining_end &&
        slot.phase != Phase::waiting_ack) return false;
    if (pumping_id == slot.id) {
        std::memcpy(slot.pending_ack.data(), frame.payload.data(), slot.pending_ack.size());
        slot.has_pending_ack = true;
        return true;
    }
    return apply_ack_locked(frame.payload);
}

bool request(tls::Connection& connection, http::Reader& reader, const http::Request& request,
             const Address& peer, uint32_t& generation) {
    const bool ask = request.route == http::Route::ask;
    std::atomic_bool cancelled{false};
    auto id = claim(ask, peer, generation, cancelled);
    if (!id) {
        http::respond(connection, "503 Service Unavailable");
        return false;
    }
    const char* status = "400 Bad Request";
    bool ok = false;
    bool keep_alive = request.keep_alive;
    if (!request.has_length && !request.chunked) {
        status = "411 Length Required";
    } else if (!ask && request.length > archive_limit) {
        status = "413 Content Too Large";
    } else if (connection.watch(&cancelled) &&
               (!request.expect_continue || connection.write("HTTP/1.1 100 Continue\r\n\r\n"))) {
        if (ask) {
            if (read_ask(reader, request, id)) {
                status = "401 Unauthorized";
                ok = await_decision(connection, id);
            }
        } else if (start_upload(id, request.length, request.chunked)) {
            if (reader.stream_body(request, archive_limit, append, &id)) {
                ok = await_ack(id) == Status::ok;
                status = "500 Transfer Failed";
            } else {
                Guard guard;
                if (slot.id == id && slot.phase == Phase::committed) {
                    ok = true;
                    keep_alive = false;
                }
            }
        }
    }
    if (!ok) {
        Guard guard;
        if (slot.id == id) release(Status::aborted);
    }
    if (!ok || !ask) connection.watch(nullptr);
    const bool replied = http::respond(connection, ok ? "200 OK" : status, ok && keep_alive,
                                       ok && ask ? identity::discover() : std::span<const uint8_t>{});
    if (ok && ask) connection.watch(nullptr);
    {
        Guard guard;
        // Another worker may have taken the accepted Ask on a new connection.
        if (slot.id == id && slot.cancelled == &cancelled) {
            slot.cancelled = nullptr;
            if (!ask || !replied) release(replied ? Status::ok : Status::aborted);
        }
    }
    return ok && replied && keep_alive;
}

}  // namespace bridge::receive
