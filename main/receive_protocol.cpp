#include "receive_protocol.hpp"

#include <span>

namespace bridge {
namespace {

template<typename T>
void put(std::span<uint8_t> field, T value) {
    for (size_t i = 0; i < sizeof(T); ++i) field[i] = static_cast<uint8_t>(value >> (8 * i));
}

}  // namespace

std::array<uint8_t, 24> receive_begin(const std::array<uint8_t, 16>& peer, uint16_t files,
                                      uint64_t content_length, uint64_t expected_size) {
    std::array<uint8_t, 24> payload{};
    if (peer[0] == 0xfe && (peer[1] & 0xc0) == 0x80 && peer[11] == 0xff && peer[12] == 0xfe) {
        payload[0] = peer[8] ^ 2;
        payload[1] = peer[9];
        payload[2] = peer[10];
        payload[3] = peer[13];
        payload[4] = peer[14];
        payload[5] = peer[15];
    }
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

std::optional<Status> ArchiveDigest::ack_status(Type request, std::span<const uint8_t> ack) const {
    const bool probe = request == Type::recv_probe;
    if (ack.size() != 8 || ack[0] != static_cast<uint8_t>(probe)) return {};
    const auto status = static_cast<Status>(ack[1]);
    if (status == Status::incomplete && !probe) return Status::invalid_arg;
    if (status != Status::ok && status != Status::incomplete) return status;
    uint32_t echoed = 0;
    for (size_t i = 0; i < 4; ++i) echoed |= uint32_t(ack[4 + i]) << (8 * i);
    return echoed == checksum_ ? status : Status::crc_error;
}

}  // namespace bridge
