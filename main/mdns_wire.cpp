#include "mdns_wire.hpp"

#include <algorithm>
#include <bit>
#include <array>
#include <cstring>
#include <string_view>

namespace bridge::mdns::wire {
namespace {

constexpr std::string_view service_name = "_airdrop._tcp.local";
constexpr std::string_view prepair_name = "_appsvcprepair._tcp.local";
constexpr std::string_view flags = "flags=1019";
constexpr std::array<uint8_t, 8> nsec_bitmap{0, 6, 0, 0, 0, 8, 0, 1}; // AAAA and NSEC.
enum class Record { ptr, srv, txt, aaaa, nsec };
constexpr std::array records{Record::ptr, Record::srv, Record::txt, Record::aaaa, Record::nsec};
constexpr std::array<uint16_t, 5> types{12, 33, 16, 28, 47};
constexpr std::array<uint16_t, 5> lifetimes{4500, 120, 4500, 120, 120};

struct Writer {
    std::span<uint8_t> buffer;
    size_t offset{};
    bool fits{true};

    void byte(uint8_t value) {
        if (offset < buffer.size()) buffer[offset++] = value;
        else fits = false;
    }

    void short_int(uint16_t value) {
        byte(static_cast<uint8_t>(value >> 8));
        byte(static_cast<uint8_t>(value));
    }

    template<class Range>
    void bytes(const Range& value) {
        for (const auto octet : value) byte(static_cast<uint8_t>(octet));
    }

    void name(std::string_view labels) {
        while (!labels.empty()) {
            const auto label = labels.substr(0, labels.find('.'));
            byte(static_cast<uint8_t>(label.size()));
            bytes(label);
            labels.remove_prefix(std::min(labels.size(), label.size() + 1));
        }
        byte(0);
    }
};

std::string_view owner(const Service& local, Record record) {
    if (record == Record::ptr) return service_name;
    if (record == Record::srv || record == Record::txt) return local.instance.data();
    return local.hostname.data();
}

void record_data(Writer& w, const Service& local, Record record) {
    switch (record) {
    case Record::ptr:
        w.name(local.instance.data());
        break;
    case Record::srv:
        w.short_int(0);
        w.short_int(0);
        w.short_int(8770);
        w.name(local.hostname.data());
        break;
    case Record::txt:
        w.byte(flags.size());
        w.bytes(flags);
        break;
    case Record::aaaa:
        w.bytes(local.address);
        break;
    case Record::nsec:
        w.name(local.hostname.data());
        w.bytes(nsec_bitmap);
        break;
    }
}

void write_record(Writer& w, const Service& local, Record record, bool legacy = false) {
    const size_t index = static_cast<size_t>(record);
    w.name(owner(local, record));
    w.short_int(types[index]);
    w.short_int(record == Record::ptr || legacy ? 1 : 0x8001);
    w.short_int(0);
    w.short_int(legacy ? 10 : lifetimes[index]);
    const size_t length_at = w.offset;
    w.short_int(0);
    record_data(w, local, record);
    if (w.fits) {
        const size_t length = w.offset - length_at - 2;
        w.buffer[length_at] = static_cast<uint8_t>(length >> 8);
        w.buffer[length_at + 1] = static_cast<uint8_t>(length);
    }
}

uint16_t read16(std::span<const uint8_t> bytes, size_t at) {
    return static_cast<uint16_t>((bytes[at] << 8) | bytes[at + 1]);
}

uint8_t fold(uint8_t ch) {
    return ch >= 'A' && ch <= 'Z' ? static_cast<uint8_t>(ch + ('a' - 'A')) : ch;
}

struct Name {
    std::array<uint8_t, 255> labels;
    size_t size{};

    bool read(std::span<const uint8_t> packet, size_t& offset) {
        size = 0;
        size_t pos = offset;
        // A compression pointer must address a prior occurrence of a name.
        // Bound subsequent reads to before the pointer, including label bodies.
        size_t limit = packet.size();
        bool jumped = false;
        while (pos < limit) {
            const size_t start = pos;
            auto length = packet[pos++];
            if ((length & 0xc0) == 0xc0) {
                if (pos >= limit) return false;
                const size_t target = ((length & 0x3f) << 8) | packet[pos++];
                if (target < 12 || target >= start) return false;
                if (!jumped) offset = pos;
                jumped = true;
                limit = start;
                pos = target;
                continue;
            }
            if (length > 63 || length > limit - pos || size + 1 + length > labels.size()) return false;
            labels[size++] = length;
            if (length == 0) {
                if (!jumped) offset = pos;
                return true;
            }
            std::copy_n(packet.data() + pos, length, labels.data() + size);
            size += length;
            pos += length;
        }
        return false;
    }

    std::string_view first_label() const {
        return {reinterpret_cast<const char*>(labels.data() + 1), labels[0]};
    }

    bool matches(std::string_view text, size_t pos = 0) const {
        while (!text.empty()) {
            const auto label = text.substr(0, text.find('.'));
            if (pos >= size || labels[pos++] != label.size()) return false;
            for (auto ch : label) {
                if (fold(labels[pos++]) != static_cast<uint8_t>(ch)) return false;
            }
            text.remove_prefix(std::min(text.size(), label.size() + 1));
        }
        return pos + 1 == size && labels[pos] == 0;
    }
};

uint8_t browse_type(const Name& name, bool instance) {
    const size_t offset = instance ? 1 + name.labels[0] : 0;
    if (name.matches(service_name, offset)) return 1;
    if (name.matches("_appsvcprepair._tcp.local", offset)) return 2;
    return 0;
}

bool scan_response(std::span<const uint8_t> packet, size_t offset, RecordSink sink, void* context) {
    const unsigned total = read16(packet, 6) + read16(packet, 8) + read16(packet, 10);
    Name owner, data;
    for (unsigned i = 0; i < total; ++i) {
        if (!owner.read(packet, offset) || packet.size() - offset < 10) return false;
        const auto type = read16(packet, offset);
        const auto klass = read16(packet, offset + 2) & 0x7fff;
        const auto ttl = (uint32_t(read16(packet, offset + 4)) << 16) | read16(packet, offset + 6);
        const size_t length = read16(packet, offset + 8);
        offset += 10;
        if (length > packet.size() - offset) return false;
        const auto end = offset + length;
        const auto service = browse_type(owner, type != 12);
        if (klass == 1 && service && type == 12) {
            if (!data.read(packet, offset) || offset != end) return false;
            if (browse_type(data, true) == service && sink)
                sink(context, {Kind::ptr, service, data.first_label(), ttl});
        } else if (klass == 1 && service == 1 && type == 33) {
            if (length < 7) return false;
            const auto port = read16(packet, offset + 4);
            offset += 6;
            if (!data.read(packet, offset) || offset != end) return false;
            const auto host = data.matches("local", 1 + data.labels[0]) ? data.first_label() : std::string_view{};
            if (sink) sink(context, {Kind::srv, service, owner.first_label(), ttl, port, host});
        } else if (klass == 1 && service == 2 && type == 16) {
            Observation rr{Kind::txt, service, owner.first_label(), ttl};
            while (offset < end) {
                const size_t n = packet[offset++];
                if (n > end - offset) return false;
                const std::string_view text(reinterpret_cast<const char*>(packet.data() + offset), n);
                if (text == "sn=com.apple.sharingd.AirDrop") rr.airdrop = true;
                if (text.starts_with("dnm=")) rr.name = text.substr(4);
                offset += n;
            }
            if (sink) sink(context, rr);
        }
        offset = end;
    }
    return offset == packet.size();
}

constexpr unsigned bit(Record rr) { return 1u << static_cast<unsigned>(rr); }
constexpr unsigned all = (1u << records.size()) - 1;

// Compare an advertised RR with the querier's cached copy. Embedded DNS names
// may use compression, so comparing RDATA bytes verbatim is insufficient.
bool same_data(Record rr, const Service& local, std::span<const uint8_t> packet,
               size_t start, size_t end, Name& name) {
    if (rr == Record::ptr) {
        return name.read(packet, start) && start == end && name.matches(local.instance.data());
    }
    if (rr == Record::srv) {
        if (end - start < 6 || read16(packet, start) || read16(packet, start + 2) ||
            read16(packet, start + 4) != 8770) return false;
        start += 6;
        return name.read(packet, start) && start == end && name.matches(local.hostname.data());
    }
    if (rr == Record::nsec) {
        return name.read(packet, start) && start <= end && name.matches(local.hostname.data()) &&
               end - start == nsec_bitmap.size() &&
               std::equal(nsec_bitmap.begin(), nsec_bitmap.end(), packet.data() + start);
    }
    if (rr == Record::aaaa) {
        return end - start == local.address.size() &&
               std::equal(local.address.begin(), local.address.end(), packet.data() + start);
    }
    return end - start == flags.size() + 1 && packet[start] == flags.size() &&
           std::equal(flags.begin(), flags.end(), packet.data() + start + 1);
}

bool known_answers(const Service& local, std::span<const uint8_t> packet, size_t offset,
                   unsigned& known, Name& name) {
    const unsigned answer_count = read16(packet, 6);
    const unsigned count = answer_count + read16(packet, 8) + read16(packet, 10);
    for (unsigned i = 0; i < count; ++i) {
        if (!name.read(packet, offset) || packet.size() - offset < 10) return false;
        const auto type = read16(packet, offset);
        const auto klass = read16(packet, offset + 2) & 0x7fff;
        const uint32_t ttl = (uint32_t(read16(packet, offset + 4)) << 16) | read16(packet, offset + 6);
        const size_t length = read16(packet, offset + 8);
        offset += 10;
        if (length > packet.size() - offset) return false;
        if (i < answer_count && klass == 1) {
            for (auto rr : records) {
                const size_t idx = static_cast<size_t>(rr);
                if (type != types[idx] || ttl < lifetimes[idx] / 2 || !name.matches(owner(local, rr))) continue;
                if (same_data(rr, local, packet, offset, offset + length, name)) known |= bit(rr);
                break;
            }
        }
        offset += length;
    }
    return true;
}

unsigned match(const Service& local, const Name& name, uint16_t type) {
    unsigned found{};
    for (auto rr : records) {
        if ((type == 255 || type == types[static_cast<size_t>(rr)]) && name.matches(owner(local, rr)))
            found |= bit(rr);
    }
    if (!found && name.matches(local.hostname.data())) return bit(Record::nsec);
    return found;
}

}  // namespace

bool read_response(std::span<const uint8_t> packet, RecordSink sink, void* context) {
    if (packet.size() < 12 || (read16(packet, 2) & 0xf80f) != 0x8000) return false;
    size_t offset = 12;
    Name question;
    for (unsigned i = 0; i < read16(packet, 4); ++i) {
        if (!question.read(packet, offset) || packet.size() - offset < 4) return false;
        offset += 4;
    }
    // Validate the complete datagram before exposing any record to the caller.
    return scan_response(packet, offset, nullptr, nullptr) && scan_response(packet, offset, sink, context);
}

Service::Service(const std::array<uint8_t, 6>& mac, const std::array<uint8_t, 16>& ip)
    : address(ip) {
    constexpr std::string_view hex = "0123456789abcdef";
    for (size_t i = 0; i < mac.size(); ++i) {
        instance[i * 2] = hex[mac[i] >> 4];
        instance[i * 2 + 1] = hex[mac[i] & 15];
    }
    instance[12] = '.';
    std::copy(service_name.begin(), service_name.end(), instance.begin() + 13);
    std::memcpy(hostname.data(), "esp32-", 6);
    std::copy_n(instance.begin() + 6, 6, hostname.begin() + 6);
    std::memcpy(hostname.data() + 12, ".local", 6);
}

size_t announce(const Service& service, std::span<uint8_t> output) {
    Writer w{output};
    w.short_int(0);
    w.short_int(0x8400);
    w.short_int(0);
    w.short_int(records.size());
    w.short_int(0);
    w.short_int(0);
    for (auto record : records) write_record(w, service, record);
    return w.fits ? w.offset : 0;
}

namespace {
Writer two_questions(std::span<uint8_t> output) {
    Writer w{output};
    for (const auto word : {0, 0, 2, 0, 0, 0}) w.short_int(word);
    return w;
}
}

size_t browse(std::span<uint8_t> output) {
    auto w = two_questions(output);
    for (auto service : {service_name, prepair_name}) {
        w.name(service);
        w.short_int(12);  // PTR
        w.short_int(1);
    }
    return w.fits ? w.offset : 0;
}

size_t resolve(std::string_view label, uint8_t flag, std::span<uint8_t> output) {
    if (label.empty() || label.size() > 63 || (flag != 1 && flag != 2)) return 0;
    auto w = two_questions(output);
    for (const auto type : {33, 16}) {  // SRV and TXT
        w.byte(static_cast<uint8_t>(label.size()));
        w.bytes(label);
        w.name(flag == 1 ? service_name : prepair_name);
        w.short_int(type);
        w.short_int(1);
    }
    return w.fits ? w.offset : 0;
}

Reply answer(const Service& local, std::span<const uint8_t> query, uint16_t source_port,
             bool direct, std::span<uint8_t> output) {
    if (query.size() < 12 || (read16(query, 2) & 0xf80f) != 0 || !source_port) return {};
    unsigned answers{};
    bool wants_multicast = false;
    const uint16_t questions = read16(query, 4);
    size_t offset = 12;
    Name name;
    for (size_t i = 0; i < questions; ++i) {
        if (!name.read(query, offset) || query.size() - offset < 4) return {};
        const auto type = read16(query, offset);
        const auto klass = read16(query, offset + 2);
        offset += 4;
        if ((klass & 0x7fff) != 1 && (klass & 0x7fff) != 255) continue;
        const auto found = match(local, name, type);
        answers |= found;
        if (found && !(klass & 0x8000)) wants_multicast = true;
    }
    if (!answers) return {};
    const bool legacy = source_port != 5353;
    const bool unicast = legacy || direct || !wants_multicast;

    unsigned additional{};
    if (answers & bit(Record::ptr)) additional = all;
    if (answers & (bit(Record::srv) | bit(Record::aaaa) | bit(Record::nsec))) {
        additional |= bit(Record::aaaa) | bit(Record::nsec);
    }
    unsigned known{};
    if (!known_answers(local, query, offset, known, name)) return {};
    if (legacy) known = 0;
    additional &= ~(answers | known);
    answers &= ~known;
    if (!answers) return {};
    Writer w{output};
    w.short_int(legacy ? read16(query, 0) : 0);
    w.short_int(0x8400);
    w.short_int(legacy ? questions : 0);
    w.short_int(std::popcount(answers));
    w.short_int(0);
    w.short_int(std::popcount(additional));
    if (legacy) w.bytes(query.subspan(12, offset - 12));
    for (auto mask : {answers, additional}) {
        for (auto rr : records) if (mask & bit(rr)) write_record(w, local, rr, legacy);
    }
    return {w.fits ? w.offset : 0, unicast};
}

}  // namespace bridge::mdns::wire
