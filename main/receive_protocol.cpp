#include "receive_protocol.hpp"

#include <algorithm>

namespace bridge {
namespace {

template<typename T>
void put(std::span<uint8_t> field, T value) {
    for (size_t i = 0; i < sizeof(T); ++i) field[i] = static_cast<uint8_t>(value >> (8 * i));
}

void put_mac(const std::array<uint8_t,16>& peer, std::span<uint8_t,6> payload) {
    if (peer[0] == 0xfe && (peer[1] & 0xc0) == 0x80 && peer[11] == 0xff && peer[12] == 0xfe) {
        payload[0] = peer[8] ^ 2;
        payload[1] = peer[9];
        payload[2] = peer[10];
        payload[3] = peer[13];
        payload[4] = peer[14];
        payload[5] = peer[15];
    } else {
        std::fill(payload.begin(), payload.end(), 0);
    }
}

}  // namespace

size_t receive_ask(const std::array<uint8_t,16>& peer, const bplist::AskMetadata& meta,
                   std::span<uint8_t, max_receive_ask> payload) {
    put_mac(peer, payload.first<6>());
    put(payload.subspan(6), meta.expected_files);
    put(payload.subspan(8), meta.expected_size);
    size_t pos = receive_ask_names_offset;
    auto append_name = [&](std::span<const char> name) {
        // The last byte is reserved for the local terminator.
        name = name.first(name.size() - 1);
        const size_t len = std::find(name.begin(), name.end(), '\0') - name.begin();
        payload[pos++] = static_cast<uint8_t>(len);
        std::copy_n(name.begin(), len, payload.begin() + pos);
        pos += len;
    };
    append_name(meta.sender_name);
    append_name(meta.primary_name);
    return pos;
}

std::optional<bool> ask_decision(std::span<const uint8_t> payload) {
    if (payload.size() != 1 || payload[0] > 1) return {};
    return payload[0] == 1;
}

std::array<uint8_t, 24> receive_begin(const std::array<uint8_t, 16>& peer, uint16_t files,
                                      uint64_t content_length, uint64_t expected_size) {
    std::array<uint8_t, 24> payload{};
    put_mac(peer, std::span(payload).first<6>());
    put(std::span(payload).subspan(6), files);
    put(std::span(payload).subspan(8), content_length);
    put(std::span(payload).subspan(16), expected_size);
    return payload;
}

void ArchiveDigest::append(std::span<const uint8_t> bytes) {
    count_ += bytes.size();
    checksum_ = crc32(checksum_, bytes);
}

void ArchiveDigest::append_precomputed(size_t count, uint32_t chunk_crc) {
    count_ += count;
    checksum_ = crc32_combine(checksum_, chunk_crc, count);
}

std::array<uint8_t, 12> ArchiveDigest::summary() const {
    std::array<uint8_t, 12> bytes{};
    put(std::span(bytes), count_);
    put(std::span(bytes).subspan(8), checksum_);
    return bytes;
}

std::optional<Status> ArchiveDigest::ack_status(std::span<const uint8_t> ack) const {
    if (ack.size() != 8 || ack[0] != 0) return {};
    const auto status = static_cast<Status>(ack[1]);
    if (status != Status::ok) return status;
    uint32_t echoed = 0;
    for (size_t i = 0; i < 4; ++i) echoed |= uint32_t(ack[4 + i]) << (8 * i);
    return count_ && echoed == checksum_ ? Status::ok : Status::crc_error;
}

}  // namespace bridge
