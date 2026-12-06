#include "http.hpp"
#include "bplist.hpp"

#include <algorithm>
#include <array>
#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>
#include <cstring>
#include <string>

// Simulate TLS records ending at any byte of a status line, chunk, or trailer.
struct Stream {
    std::string wire;
    size_t fragment;
    size_t offset{};
    int end{};
    int read(std::span<uint8_t> bytes) {
        const size_t size = std::min({wire.size() - offset, bytes.size(), fragment});
        if (!size) return end;
        std::memcpy(bytes.data(), wire.data() + offset, size);
        offset += size;
        return static_cast<int>(size);
    }
};

void reads_final_response_and_requires_complete_close_delimited_body() {
    for (std::string status : {"200 OK", "403 Forbidden"}) {
        Stream stream{"HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 " + status +
                      "\r\n\r\ndone", 1};
        bridge::http::Reader reader(stream);
        bridge::http::Response response;
        assert(reader.response(response) && response.status == (status == "200 OK" ? 200 : 403));
        assert(!response.keep_alive);
        std::array<uint8_t, 4> body{};
        size_t size{};
        assert(reader.read_body(response, body, size) && size == 4);
        assert(std::memcmp(body.data(), "done", 4) == 0);
    }
    for (const bool over_limit : {true, false}) {
        Stream stream{"HTTP/1.0 200 OK\r\n\r\nbody", 2, 0, over_limit ? 0 : -1};
        bridge::http::Reader reader(stream);
        bridge::http::Response response;
        assert(reader.response(response));
        assert(!reader.discard_body(response, over_limit ? 3 : 4));
    }
}

void reads_pipelined_length_and_chunked_responses() {
    for (const size_t fragment : {1, 7, 1024}) {
        Stream stream{"HTTP/1.1 200 OK\r\ncontent-length: 5\r\n\r\nhello"
                      "HTTP/1.1 200 OK\r\nTransfer-Encoding: Chunked\r\n\r\n"
                      "2\r\nwo\r\n3;test=yes\r\nrld\r\n0\r\nX-Final: 1\r\n\r\n", fragment};
        bridge::http::Reader reader(stream);
        for (std::string_view word : {"hello", "world"}) {
            bridge::http::Response response;
            std::array<uint8_t, 5> body{};
            size_t size{};
            assert(reader.response(response) && response.status == 200);
            assert(reader.read_body(response, body, size) && size == body.size());
            assert(std::equal(body.begin(), body.end(), word.begin(), word.end()));
        }
    }
}

void rejects_ambiguous_truncated_or_oversized_responses() {
    const auto accepted = [](std::string wire) {
        Stream stream{std::move(wire), 3};
        bridge::http::Reader reader(stream);
        bridge::http::Response response;
        std::array<uint8_t, 5> body{};
        size_t size{};
        return reader.response(response) && reader.read_body(response, body, size);
    };
    const std::string head = "HTTP/1.1 200 OK\r\n";
    assert(!accepted(head + "Content-Length: 2\r\nContent-Length: 2\r\n\r\nok"));
    assert(!accepted(head + "Transfer-Encoding: chunked\r\nContent-Length: 0\r\n\r\n0\r\n\r\n"));
    assert(!accepted(head + "Content-Length: 6\r\n\r\n123456"));
    assert(!accepted(head + "Content-Length: 5\r\n\r\n1234"));
    const auto chunks = head + "Transfer-Encoding: chunked\r\n\r\n";
    assert(!accepted(chunks + "3\r\n123\r\n3\r\n456\r\n0\r\n\r\n"));
    assert(!accepted(chunks + "1\r\na\r\n")); // EOF before the terminal chunk
    assert(!accepted(chunks + "0\r\n : invalid trailer\r\n\r\n"));
    assert(!accepted(chunks + "0\r\nContent-Length: 1\r\n\r\n"));
}

void reads_the_receiver_name_from_a_native_binary_plist() {
    // Python plistlib binary dictionary, including a UTF-16 surrogate pair.
    const std::array<uint8_t, 125> plist{
        0x62, 0x70, 0x6c, 0x69, 0x73, 0x74, 0x30, 0x30, 0xd2, 0x01, 0x02, 0x03,
        0x04, 0x5f, 0x10, 0x14, 0x52, 0x65, 0x63, 0x65, 0x69, 0x76, 0x65, 0x72,
        0x43, 0x6f, 0x6d, 0x70, 0x75, 0x74, 0x65, 0x72, 0x4e, 0x61, 0x6d, 0x65,
        0x5f, 0x10, 0x11, 0x52, 0x65, 0x63, 0x65, 0x69, 0x76, 0x65, 0x72, 0x4d,
        0x6f, 0x64, 0x65, 0x6c, 0x4e, 0x61, 0x6d, 0x65, 0x6a, 0x5d, 0xe5, 0x4f,
        0x5c, 0x5b, 0xa4, 0x00, 0x20, 0x00, 0x4d, 0x00, 0x61, 0x00, 0x63, 0x00,
        0x20, 0xd8, 0x3e, 0xdd, 0x8a, 0x5a, 0x4d, 0x61, 0x63, 0x6d, 0x69, 0x6e,
        0x69, 0x39, 0x2c, 0x31, 0x08, 0x0d, 0x24, 0x38, 0x4d, 0x00, 0x00, 0x00,
        0x00, 0x00, 0x00, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
        0x05, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
        0x00, 0x00, 0x00, 0x00, 0x58
    };
    std::array<char, 256> name{};
    assert(bridge::bplist::read_string(plist, "ReceiverComputerName", name));
    assert(std::string_view(name.data()) == "\xe5\xb7\xa5\xe4\xbd\x9c\xe5\xae\xa4 Mac \xf0\x9f\xa6\x8a");
    assert(bridge::bplist::read_string(plist, "ReceiverModelName", name));
    assert(std::string_view(name.data()) == "Macmini9,1");
    std::array<char, 16> short_name{};
    assert(bridge::bplist::read_string(plist, "ReceiverComputerName", short_name));
    assert(std::string_view(short_name.data()) == "\xe5\xb7\xa5\xe4\xbd\x9c\xe5\xae\xa4 Mac ");
    auto malformed = plist;
    malformed[75] = 0;  // low surrogate replaced by an ASCII code unit
    assert(!bridge::bplist::read_string(malformed, "ReceiverComputerName", name));
    malformed = plist;
    malformed[56] = 0x6b;  // eleven code units would consume the next object
    assert(!bridge::bplist::read_string(malformed, "ReceiverComputerName", name));
    malformed = plist;
    malformed.back() = 0xff;  // offset table outside plist
    assert(!bridge::bplist::read_string(malformed, "ReceiverComputerName", name));
    malformed = plist;
    malformed[14] = 0x13;  // extended string length overruns object table
    assert(!bridge::bplist::read_string(malformed, "ReceiverComputerName", name));
}

int main() {
    reads_final_response_and_requires_complete_close_delimited_body();
    rejects_ambiguous_truncated_or_oversized_responses();
    reads_the_receiver_name_from_a_native_binary_plist();
    reads_pipelined_length_and_chunked_responses();
}
