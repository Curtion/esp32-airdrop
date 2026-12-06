#include "mdns_wire.hpp"

#include <algorithm>
#include <array>
#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>
#include <string>
#include <vector>

using namespace bridge::mdns;
using Bytes = std::vector<uint8_t>;

namespace {
constexpr std::array<uint8_t, 6> mac{0x12, 0xbd, 0xa3, 0xdc, 0x62, 0xa6};
constexpr std::array<uint8_t, 16> ip{0xfe, 0x80, 0, 0, 0, 0, 0, 0, 0x10, 0xbd, 0xa3, 0xff, 0xfe, 0xdc, 0x62, 0xa6};
const wire::Service local(mac, ip);
std::array<uint8_t, 1232> result;
const std::string service = "_airdrop._tcp.local";
const std::string instance = "12bda3dc62a6." + service;
const std::string hostname = "esp32-dc62a6.local";

// Independent DNS decoder for the uncompressed announcements.
uint16_t number(size_t& off) {
    const auto hi = result.at(off++);
    return (hi << 8) | result.at(off++);
}
std::string name(size_t& off) {
    std::string value;
    while (auto size = result.at(off++)) {
        assert(size <= 63);
        if (!value.empty()) value += '.';
        while (size--) value += static_cast<char>(result.at(off++));
    }
    return value;
}
void browses_both_services_and_resolves_one_instance_label() {
    auto size = wire::browse(result);
    size_t off{};
    assert(number(off) == 0 && number(off) == 0 && number(off) == 2);
    assert(number(off) == 0 && number(off) == 0 && number(off) == 0);
    assert(name(off) == service && number(off) == 12 && number(off) == 1);
    assert(name(off) == "_appsvcprepair._tcp.local" && number(off) == 12 && number(off) == 1);
    assert(off == size && wire::browse(std::span(result).first(size - 1)) == 0);

    size = wire::resolve("A.B", 2, result);
    off = 4;
    assert(number(off) == 2);
    off = 12;
    for (int type : {33, 16}) {
        assert(result[off] == 3); // Embedded dot belongs to the instance's first label.
        assert(name(off) == "A.B._appsvcprepair._tcp.local");
        assert(number(off) == type && number(off) == 1);
    }
    assert(off == size);
}

void announces_native_airdrop_service() {
    size_t size = wire::announce(local, result);
    assert(size > 12 && size < 512);
    size_t off{};
    assert(number(off) == 0 && number(off) == 0x8400 && number(off) == 0);
    assert(number(off) == 5 && number(off) == 0 && number(off) == 0);
    auto record = [&](const std::string& owner, int type, int rclass, int ttl) {
        assert(name(off) == owner && number(off) == type && number(off) == rclass);
        assert(number(off) == 0 && number(off) == ttl);
        auto length = number(off);
        return off + length;
    };
    auto end = record(service, 12, 1, 4500);
    assert(name(off) == instance && off == end);
    end = record(instance, 33, 0x8001, 120);
    assert(number(off) == 0 && number(off) == 0 && number(off) == 8770);
    assert(name(off) == hostname && off == end);
    end = record(instance, 16, 0x8001, 4500);
    assert(Bytes(result.begin()+off,result.begin()+end) == Bytes({10,'f','l','a','g','s','=','1','0','1','9'}));
    off = end;
    end = record(hostname, 28, 0x8001, 120);
    assert(Bytes(result.begin()+off,result.begin()+end) == Bytes(ip.begin(), ip.end()));
    off = end;
    end = record(hostname, 47, 0x8001, 120);
    assert(name(off) == hostname);
    assert(Bytes(result.begin()+off,result.begin()+end) == Bytes({0,6,0,0,0,8,0,1}));
    assert(end == size);
    assert(wire::announce(local, std::span(result).first(size - 1)) == 0);
}

// One multicast PTR and a QU SRV for our instance. The suffix in the second
// question points back to the first QNAME, as emitted by mDNSResponder.
Bytes questions() {
    return {0xab,0xcd, 0,0, 0,2, 0,0, 0,0, 0,0,
            8,'_','A','I','R','D','R','O','P', 4,'_','t','c','p', 5,'l','o','c','a','l',0, 0,12,0,1,
            12,'1','2','b','d','a','3','d','c','6','2','a','6', 0xc0,12, 0,33,0x80,1};
}

void responds_to_compressed_questions_on_the_requested_route() {
    auto query = questions();
    auto reply = wire::answer(local, query, 5353, false, result);
    assert(reply.size && !reply.unicast);
    size_t off{};
    assert(number(off) == 0 && number(off) == 0x8400 && number(off) == 0);
    assert(number(off) == 2 && number(off) == 0 && number(off) == 3);
    query[35] = 0x80; // QU on both questions.
    reply = wire::answer(local, query, 5353, false, result);
    assert(reply.size && reply.unicast);
    query[35] = 0;
    assert(wire::answer(local, query, 5353, true, result).unicast);
    reply = wire::answer(local, query, 50025, false, result);
    assert(reply.size && reply.unicast);
    off = 0;
    assert(number(off) == 0xabcd && number(off) == 0x8400 && number(off) == 2);
    assert(number(off) == 2 && number(off) == 0 && number(off) == 3);
    assert(std::equal(query.begin() + 12, query.end(), result.begin() + off));
    off = query.size();
    assert(name(off) == service && number(off) == 12 && number(off) == 1);
    assert(number(off) == 0 && number(off) == 10);
    auto ptr_size = number(off);
    off += ptr_size;
    assert(name(off) == instance && number(off) == 33 && number(off) == 1);
    assert(number(off) == 0 && number(off) == 10);

    query.pop_back();
    assert(!wire::answer(local, query, 5353, false, result).size);
    query = questions();
    query[12] = 0xc0; query[13] = 12;
    assert(!wire::answer(local, query, 5353, false, result).size);
    query = questions();
    query[2] = 0x84; // Never respond to another responder.
    assert(!wire::answer(local, query, 5353, false, result).size);
}

void resolves_an_ipv4_question_for_our_ipv6_only_host() {
    Bytes query{0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0,
                12, 'e','s','p','3','2','-','d','c','6','2','a','6',
                5, 'l','o','c','a','l', 0, 0, 1, 0, 1};
    auto reply = wire::answer(local, query, 5353, false, result);
    assert(reply.size && !reply.unicast);
    size_t off = 6;
    assert(number(off) == 1 && number(off) == 0 && number(off) == 1);
    assert(name(off) == hostname && number(off) == 47);
    query[13] = 'x';
    assert(!wire::answer(local, query, 5353, false, result).size);
}

void suppresses_an_identical_fresh_known_answer_only() {
    auto query = questions();
    query[5] = 1;
    query[7] = 1;
    query.resize(37);
    // Cache contents from the Mac. PTR owner and target suffix reference QNAME.
    const Bytes known{0xc0,12, 0,12,0,1, 0,0,8,0xca, 0,15,
                      12,'1','2','b','d','a','3','d','c','6','2','a','6', 0xc0,12};
    query.insert(query.end(), known.begin(), known.end());
    assert(!wire::answer(local, query, 5353, false, result).size); // 2250s of 4500s.
    query[46]--;
    assert(wire::answer(local, query, 5353, false, result).size);
    query[46]++;
    query[50] = 'f';
    assert(wire::answer(local, query, 5353, false, result).size);
    query.pop_back();
    assert(!wire::answer(local, query, 5353, false, result).size);
}
}

int main() {
    browses_both_services_and_resolves_one_instance_label();
    announces_native_airdrop_service();
    responds_to_compressed_questions_on_the_requested_route();
    resolves_an_ipv4_question_for_our_ipv6_only_host();
    suppresses_an_identical_fresh_known_answer_only();
}
