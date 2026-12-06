#pragma once

#include <array>
#include <cstdint>
#include <span>
#include <string_view>

namespace bridge::tls { class Connection; }

namespace bridge::http {

enum class Route { discover, ask, upload, unknown };
struct Entity {
    uint64_t length{};
    bool has_length{}, chunked{}, keep_alive{}, expect_continue{}, close_delimited{};
};
struct Request : Entity {
    Route route = Route::unknown;
    bool post{};
};
struct Response : Entity {
    unsigned status{};
};

enum class ChunkDecision { abort, resume, verified };
enum class BodyResult { failed, complete, verified };

// Retains bytes read past a CRLF or entity boundary across HTTP messages.
class Reader {
public:
    template<typename Stream>
    explicit Reader(Stream& stream, std::span<uint8_t> io_buffer = {})
        : stream_(&stream),
          read_([](void* s, std::span<uint8_t> out) { return static_cast<Stream*>(s)->read(out); }),
          io_buffer_(io_buffer.empty() ? std::span<uint8_t>(buffer_) : io_buffer) {}
    Reader(const Reader&) = delete;
    Reader& operator=(const Reader&) = delete;
    bool request(Request& out);
    // Read the final response to a POST, consuming informational responses.
    bool response(Response& out);
    bool discard_body(const Entity& entity, size_t limit);
    bool read_body(const Entity& entity, std::span<uint8_t> out, size_t& size);
    using Sink = bool (*)(void*, std::span<const uint8_t>);
    using RetryRead = bool (*)(void*, int);
    // A sink consumes each fragment synchronously. Returning false stops the read.
    // On a negative stream read, retry_read may request another read in place.
    bool stream_body(const Entity& entity, uint64_t limit, Sink sink, void* context,
                     RetryRead retry_read = nullptr);
    using MissingChunk = ChunkDecision (*)(void*, int);
    // Only at a complete nonempty chunk boundary can an upload finish without
    // a zero chunk. A verified result requires closing the HTTP connection.
    BodyResult stream_upload(const Entity& entity, uint64_t limit, Sink sink, void* context,
                             MissingChunk missing_chunk);

private:
    struct Callbacks { Sink sink; void* context; RetryRead retry; };
    BodyResult stream(const Entity& entity, uint64_t limit, const Callbacks& callbacks,
                      MissingChunk missing_chunk);
    bool refill(const Callbacks* callbacks, int* error = nullptr);
    bool line(std::string_view& out, const Callbacks* callbacks = nullptr);
    bool headers(Entity& out, size_t total);
    bool response_head(Response& out);
    bool consume(uint64_t count, const Callbacks& callbacks);
    void* stream_;
    int (*read_)(void*, std::span<uint8_t>);
    std::array<uint8_t, 1024> buffer_;
    std::span<uint8_t> io_buffer_;
    std::array<char, 1024> line_;
    std::span<const uint8_t> pending_;
};

bool respond(tls::Connection& connection, const char* status, bool keep_alive = false,
             std::span<const uint8_t> body = {});

bool post_plist(tls::Connection& connection, Reader& reader, const char* ipv6, uint16_t port,
                const char* path, std::span<const uint8_t> body, bool keep_alive, Response& response);
bool post_discover(tls::Connection& connection, Reader& reader, const char* ipv6, uint16_t port,
                   Response& response);

}  // namespace bridge::http
