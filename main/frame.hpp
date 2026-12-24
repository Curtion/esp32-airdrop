#pragma once

#include <array>
#include <cstddef>
#include <cstdint>
#include <span>

namespace bridge {

constexpr size_t header_size = 16;
constexpr size_t max_payload = 4096;
constexpr size_t max_frame = header_size + max_payload;

enum class Type : uint8_t {
    ready = 0x01, hello = 0x02, hello_ack = 0x03, goodbye = 0x04,
    ping = 0x05, pong = 0x06, cmd_ack = 0x07, set_log_level = 0x08,
    log = 0x09, get_stats = 0x0a, stats = 0x0b, refresh_peers = 0x10, peer_list = 0x11,
    recv_begin = 0x20, recv_data = 0x21, recv_end = 0x23, recv_ack = 0x24,
    recv_ask = 0x25, recv_ask_reply = 0x26, recv_credit = 0x27,
    send_start = 0x30, send_state = 0x31, send_credit = 0x32, send_data = 0x33, send_end = 0x34,
    transfer_abort = 0x40,
};

enum class Status : uint8_t {
    ok = 0, unknown_type = 1, unsupported_version = 2, invalid_arg = 3, no_session = 4,
    busy = 5, timeout = 6, crc_error = 7, storage_error = 9,
    peer_unreachable = 10, peer_rejected = 11, aborted = 12, internal = 13,
};

uint32_t crc32(uint32_t previous, std::span<const uint8_t> bytes);
uint32_t crc32_combine(uint32_t crc1, uint32_t crc2, size_t len2);

struct Frame {
    Type type;
    uint32_t id;
    std::span<const uint8_t> payload;
    uint32_t payload_crc = 0;
};

// Returns zero if the payload or destination violates the frame size limits.
size_t encode_frame(Frame frame, std::span<uint8_t> destination);
// Encodes a 16-byte header using a precomputed crc32(0, payload). Returns false on overflow.
bool encode_header(Type type, uint32_t id, size_t payload_length, uint32_t payload_crc,
                   std::array<uint8_t, header_size> &header);

enum class DecodeResult { need_input, frame, invalid };

class FrameDecoder {
public:
    // Consumes input and also drains buffered frames when input is empty.
    // The returned payload view lives until the next call.
    DecodeResult next(std::span<const uint8_t> &input, Frame &frame);
    // Direct-fill API: returns writable tail space so callers can read directly into buffer_.
    std::span<uint8_t> prepare_append();
    void commit(size_t count);
    DecodeResult next_buffered(Frame &frame);

private:
    std::array<uint8_t, max_frame> buffer_{};
    size_t begin_ = 0;
    size_t end_ = 0;
};

}  // namespace bridge
