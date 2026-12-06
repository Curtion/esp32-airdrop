#include "receive.hpp"
#include "bplist.hpp"
#include "discovery.hpp"
#include "identity.hpp"
#include "receive_protocol.hpp"
#include "tls.hpp"
#include "usb_transport.hpp"

#include <algorithm>
#include <atomic>
#include <cstring>
#include <limits>
#include <memory>

#include "esp_attr.h"
#include "esp_heap_caps.h"
#include "esp_timer.h"
#include "freertos/semphr.h"
#include "freertos/task.h"

namespace bridge::receive {
namespace {

using Address = std::array<uint8_t, 16>;
constexpr uint64_t archive_limit = 1ull << 30;
constexpr int64_t reservation_us = 30'000'000;
constexpr int64_t ack_timeout_us = 120'000'000;
constexpr int64_t tail_flush_us = 50'000;
enum class Phase {
    idle, ask, reserved, admitted, upload, draining_probe, waiting_probe, probe_verified,
    draining_end, waiting_ack, committed
};

StaticSemaphore_t mutex_storage, space_storage, work_storage, result_storage;
SemaphoreHandle_t mutex, space, work, result;
EXT_RAM_BSS_ATTR std::array<uint8_t, 128 * 1024> ring;
struct Slot {
    Phase phase{};
    uint32_t id{}, lease{};
    Address peer{};
    bplist::AskMetadata metadata{};
    int64_t deadline{};
    int64_t ack_budget{ack_timeout_us};
    int64_t last_append_us{};
    std::atomic_bool* cancelled{};
    size_t read{}, write{}, used{};
    std::array<uint8_t, 24> begin{};
    ArchiveDigest digest{};
    bool began{}, incomplete{};
};
Slot slot;
uint32_t session_generation, next_generation, last_id = 0x80000000, pumping_id;

class Guard {
public:
    Guard() { xSemaphoreTake(mutex, portMAX_DELAY); }
    ~Guard() { xSemaphoreGive(mutex); }
};

bool send(Type type, uint32_t id, std::span<const uint8_t> payload, TickType_t timeout = 0) {
    std::array<uint8_t, header_size + 24> frame;
    const size_t size = encode_frame({type, id, payload}, frame);
    return size && usb::write_frame(std::span(frame).first(size), timeout);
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
    if (slot.began && reason != Status::ok) {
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

bool start_upload(uint32_t id, uint64_t length) {
    Guard guard;
    if (slot.id != id || slot.phase != Phase::admitted) return false;
    slot.phase = Phase::upload;
    slot.begin = receive_begin(slot.peer, slot.metadata.expected_files, length, slot.metadata.expected_size);
    xSemaphoreGive(work);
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
        if (slot.phase != Phase::upload && slot.phase != Phase::draining_probe &&
            slot.phase != Phase::draining_end) return false;
        if (!slot.began) {
            if (!send(Type::recv_begin, slot.id, slot.begin, pdMS_TO_TICKS(10))) return true;
            slot.began = true;
        }
        const bool flush_tail = slot.phase != Phase::upload ||
                                (slot.last_append_us && esp_timer_get_time() - slot.last_append_us >= tail_flush_us);
        if (slot.used && (slot.used >= max_payload || flush_tail)) {
            id = slot.id;
            read_pos = slot.read;
            count = std::min({max_payload, slot.used, ring.size() - slot.read});
            pumping_id = id;
        } else if (!slot.used && slot.phase != Phase::upload) {
            const bool probe = slot.phase == Phase::draining_probe;
            if (!send(probe ? Type::recv_probe : Type::recv_end, slot.id, slot.digest.summary(), pdMS_TO_TICKS(10)))
                return true;
            slot.phase = probe ? Phase::waiting_probe : Phase::waiting_ack;
            slot.deadline = esp_timer_get_time() + slot.ack_budget;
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
        xSemaphoreGive(space);
        return true;
    }
    if (slot.id == id && (slot.phase == Phase::upload || slot.phase == Phase::draining_probe ||
                          slot.phase == Phase::draining_end)) {
        slot.digest.append_precomputed(count, chunk_crc);
        slot.read = (slot.read + count) % ring.size();
        slot.used -= count;
        xSemaphoreGive(space);
        if (slot.used >= max_payload || slot.phase != Phase::upload) {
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
                    slot.incomplete = false;
                    bytes = bytes.subspan(count);
                    if (was_empty || slot.used >= max_payload) xSemaphoreGive(work);
                    continue;
                }
            }
        }
        xSemaphoreTake(space, pdMS_TO_TICKS(50));
    }
    return true;
}

Status await_ack(uint32_t id, Type summary) {
    const bool probe = summary == Type::recv_probe;
    {
        Guard guard;
        if (slot.id != id || (slot.phase != Phase::upload &&
                              (probe || slot.phase != Phase::probe_verified))) return Status::aborted;
        // INCOMPLETE gives the sender another normal read interval. A second
        // timeout with no new bytes cannot produce a different archive.
        if (probe && slot.incomplete) {
            release(Status::timeout);
            return Status::timeout;
        }
        slot.phase = probe ? Phase::draining_probe : Phase::draining_end;
        xSemaphoreGive(work);
    }
    for (;;) {
        {
            Guard guard;
            if (slot.id != id) return Status::aborted;
            if (slot.phase == Phase::probe_verified || slot.phase == Phase::committed) return Status::ok;
            if (slot.phase == Phase::upload) return Status::incomplete;
        }
        xSemaphoreTake(result, pdMS_TO_TICKS(100));
    }
}

http::ChunkDecision probe_missing_chunk(void* context, int error) {
    if (error != MBEDTLS_ERR_SSL_TIMEOUT) return http::ChunkDecision::abort;
    const auto id = *static_cast<const uint32_t*>(context);
    switch (await_ack(id, Type::recv_probe)) {
    case Status::ok: return http::ChunkDecision::verified;
    case Status::incomplete: return http::ChunkDecision::resume;
    default: return http::ChunkDecision::abort;
    }
}

struct AskBody {
    std::unique_ptr<uint8_t, decltype(&heap_caps_free)> bytes{nullptr, heap_caps_free};
    size_t size{}, capacity{};
    static bool append(void* context, std::span<const uint8_t> data) {
        auto& body = *static_cast<AskBody*>(context);
        if (body.bytes && data.size() <= body.capacity - body.size) {
            std::memcpy(body.bytes.get() + body.size, data.data(), data.size());
            body.size += data.size();
        } else {
            body.bytes.reset();
        }
        return true;
    }
};

bool read_ask(http::Reader& reader, const http::Request& request, uint32_t id) {
    AskBody body;
    body.capacity = request.chunked ? bplist::max_ask_bytes :
                    request.length <= bplist::max_ask_bytes ? static_cast<size_t>(request.length) : 0;
    if (body.capacity) body.bytes.reset(static_cast<uint8_t*>(
        heap_caps_malloc(body.capacity, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT)));
    if (!reader.stream_body(request, std::numeric_limits<uint64_t>::max(), AskBody::append, &body)) return false;
    const auto metadata = body.bytes ? bplist::read_ask({body.bytes.get(), body.size}) : bplist::AskMetadata{};
    Guard guard;
    if (slot.id != id || slot.phase != Phase::ask) return false;
    slot.metadata = metadata;
    slot.phase = Phase::reserved;
    slot.deadline = esp_timer_get_time() + reservation_us;
    return true;
}

}  // namespace

esp_err_t init() {
    mutex = xSemaphoreCreateMutexStatic(&mutex_storage);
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
    if (frame.id != slot.id) return false;
    if (frame.type == Type::transfer_abort && frame.payload.size() == 1) {
        release(Status::ok);  // The host already knows the terminal reason.
        return true;
    }
    const bool probe = slot.phase == Phase::waiting_probe;
    if (frame.type != Type::recv_ack || (!probe && slot.phase != Phase::waiting_ack)) return false;
    const auto status = slot.digest.ack_status(probe ? Type::recv_probe : Type::recv_end, frame.payload);
    if (!status) return false;
    slot.ack_budget = slot.deadline - esp_timer_get_time();
    slot.deadline = 0;
    if (slot.ack_budget <= 0) release(Status::timeout);
    else if (*status == Status::ok || *status == Status::incomplete) {
        slot.incomplete = *status == Status::incomplete;
        slot.phase = slot.incomplete ? Phase::upload : probe ? Phase::probe_verified : Phase::committed;
        xSemaphoreGive(result);
    } else {
        release(*status);
    }
    return true;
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
            ok = read_ask(reader, request, id);
        } else if (start_upload(id, request.length)) {
            const auto body = reader.stream_upload(request, archive_limit, append, &id, probe_missing_chunk);
            if (body != http::BodyResult::failed) {
                ok = await_ack(id, Type::recv_end) == Status::ok;
                keep_alive &= body == http::BodyResult::complete;
                status = "500 Transfer Failed";
            }
        }
    }
    if (!ok) {
        Guard guard;
        if (slot.id == id) release(Status::aborted);
    }
    connection.watch(nullptr);
    const bool replied = http::respond(connection, ok ? "200 OK" : status, ok && keep_alive,
                                       ok && ask ? identity::discover() : std::span<const uint8_t>{});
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
