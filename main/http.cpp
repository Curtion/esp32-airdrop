#include "http.hpp"

#include <algorithm>
#include <charconv>
#include <cstring>

namespace bridge::http {
namespace {

constexpr size_t max_header_bytes = 16 * 1024;

bool equal_ci(std::string_view a, std::string_view b) {
    if (a.size() != b.size()) return false;
    return std::equal(a.begin(), a.end(), b.begin(), [](char x, char y) {
        return (x >= 'A' && x <= 'Z' ? x + ('a' - 'A') : x) == y;
    });
}

std::string_view trim(std::string_view s) {
    const auto first = s.find_first_not_of(" \t");
    if (first == s.npos) return {};
    return s.substr(first, s.find_last_not_of(" \t") + 1 - first);
}

bool has_token(std::string_view value, std::string_view token) {
    while (!value.empty()) {
        const auto comma = value.find(',');
        if (equal_ci(trim(value.substr(0, comma)), token)) return true;
        if (comma == value.npos) break;
        value.remove_prefix(comma + 1);
    }
    return false;
}

bool field_name(std::string_view line, std::string_view& key) {
    const auto colon = line.find(':');
    if (colon == line.npos || !colon) return false;
    key = line.substr(0, colon);
    constexpr std::string_view punct = "!#$%&'*+-.^_`|~";
    return std::all_of(key.begin(), key.end(), [&](char c) {
        return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
               punct.find(c) != punct.npos;
    });
}

bool number(std::string_view s, uint64_t& out, int base) {
    if (s.empty()) return false;
    const auto end = s.data() + s.size();
    const auto parsed = std::from_chars(s.data(), end, out, base);
    return parsed.ec == std::errc{} && parsed.ptr == end;
}

}  // namespace

bool Reader::refill(const Callbacks* callbacks, int* error) {
    if (!pending_.empty()) return true;
    for (;;) {
        const int size = read_(stream_, buffer_);
        if (size > 0 && static_cast<size_t>(size) <= buffer_.size()) {
            pending_ = std::span(buffer_).first(size);
            return true;
        }
        if (size >= 0 || !callbacks || !callbacks->retry ||
            !callbacks->retry(callbacks->context, size)) {
            if (error) *error = size;
            return false;
        }
    }
}

bool Reader::line(std::string_view& out, const Callbacks* callbacks) {
    size_t size = 0;
    while (refill(callbacks)) {
        const auto it = std::find(pending_.begin(), pending_.end(), '\n');
        const size_t count = it - pending_.begin();
        if (count > line_.size() - size) return false;
        std::memcpy(line_.data() + size, pending_.data(), count);
        size += count;
        const bool end = it != pending_.end();
        pending_ = pending_.subspan(count + end);
        if (end) {
            if (size == 0 || line_[size - 1] != '\r') return false;
            out = {line_.data(), size - 1};
            return out.find_first_of("\r\0", 0, 2) == out.npos;
        }
    }
    return false;
}

bool Reader::request(Request& out) {
    out = {};
    std::string_view s;
    if (!line(s)) return false;
    const auto first = s.find(' ');
    const auto second = s.find(' ', first == s.npos ? 0 : first + 1);
    if (first == s.npos || second == s.npos) return false;
    out.post = s.substr(0, first) == "POST";
    const auto path = s.substr(first + 1, second - first - 1);
    if (path == "/Discover") out.route = Route::discover;
    if (path == "/Ask") out.route = Route::ask;
    if (path == "/Upload") out.route = Route::upload;
    const auto version = s.substr(second + 1);
    if (version != "HTTP/1.0" && version != "HTTP/1.1") return false;
    out.keep_alive = version == "HTTP/1.1";
    return headers(out, s.size() + 2);
}

bool Reader::response(Response& out) {
    for (unsigned interim = 0; interim <= 8; ++interim) {
        if (!response_head(out) || out.status == 101) return false;
        if (out.status >= 200) return true;
    }
    return false;
}

bool Reader::response_head(Response& out) {
    out = {};
    std::string_view s;
    if (!line(s) || s.size() < 12) return false;
    const auto version = s.substr(0, 9);
    if (version != "HTTP/1.0 " && version != "HTTP/1.1 ") return false;
    uint64_t status{};
    if (!number(s.substr(9, 3), status, 10) || status < 100 || status > 599 ||
        (s.size() > 12 && s[12] != ' ')) return false;
    out.status = static_cast<unsigned>(status);
    out.keep_alive = version == "HTTP/1.1 ";
    if (!headers(out, s.size() + 2)) return false;
    if (status < 200 || status == 204 || status == 304) {
        out.length = 0;
        out.chunked = false;
        return true;
    }
    if (!out.has_length && !out.chunked) {
        out.close_delimited = true;
        out.keep_alive = false;
    }
    return true;
}

bool Reader::headers(Entity& out, size_t total) {
    std::string_view s;
    bool close = false;
    while (line(s)) {
        total += s.size() + 2;
        if (total > max_header_bytes) return false;
        if (s.empty()) {
            out.keep_alive &= !close;
            return !(out.chunked && out.has_length);
        }
        std::string_view key;
        if (!field_name(s, key)) return false;
        const auto value = trim(s.substr(key.size() + 1));
        if (equal_ci(key, "content-length")) {
            if (out.has_length || !number(value, out.length, 10)) return false;
            out.has_length = true;
        } else if (equal_ci(key, "transfer-encoding")) {
            if (out.chunked || !equal_ci(value, "chunked")) return false;
            out.chunked = true;
        } else if (equal_ci(key, "connection")) {
            close |= has_token(value, "close");
            out.keep_alive |= has_token(value, "keep-alive");
        } else if (equal_ci(key, "expect")) {
            if (!equal_ci(value, "100-continue")) return false;
            out.expect_continue = true;
        }
    }
    return false;
}

bool Reader::consume(uint64_t count, const Callbacks& callbacks) {
    while (count) {
        if (!refill(&callbacks)) return false;
        const size_t size = static_cast<size_t>(std::min<uint64_t>(count, pending_.size()));
        if (callbacks.sink && !callbacks.sink(callbacks.context, pending_.first(size))) return false;
        pending_ = pending_.subspan(size);
        count -= size;
    }
    return true;
}

bool Reader::discard_body(const Entity& entity, size_t limit) {
    return stream_body(entity, limit, nullptr, nullptr);
}

bool Reader::read_body(const Entity& entity, std::span<uint8_t> out, size_t& size) {
    auto remaining = out;
    const bool complete = stream_body(entity, out.size(), [](void* context, std::span<const uint8_t> bytes) {
        auto& destination = *static_cast<std::span<uint8_t>*>(context);
        std::memcpy(destination.data(), bytes.data(), bytes.size());
        destination = destination.subspan(bytes.size());
        return true;
    }, &remaining);
    size = out.size() - remaining.size();
    return complete;
}

bool Reader::stream_body(const Entity& entity, uint64_t limit, Sink sink, void* context, RetryRead retry_read) {
    return stream(entity, limit, {sink, context, retry_read}, nullptr) == BodyResult::complete;
}

BodyResult Reader::stream_upload(const Entity& entity, uint64_t limit, Sink sink, void* context,
                                 MissingChunk missing_chunk) {
    return stream(entity, limit, {sink, context, nullptr}, missing_chunk);
}

BodyResult Reader::stream(const Entity& entity, uint64_t limit, const Callbacks& callbacks,
                         MissingChunk missing_chunk) {
    if (entity.close_delimited) {
        int end;
        while (refill(&callbacks, &end)) {
            const size_t count = pending_.size();
            if (count > limit || !consume(count, callbacks)) return BodyResult::failed;
            limit -= count;
        }
        return end == 0 ? BodyResult::complete : BodyResult::failed;
    }
    if (!entity.chunked) {
        return entity.length <= limit && consume(entity.length, callbacks) ? BodyResult::complete : BodyResult::failed;
    }
    std::string_view s;
    while (line(s, &callbacks)) {
        uint64_t size;
        if (!number(s.substr(0, s.find(';')), size, 16) || size > limit) return BodyResult::failed;
        if (!size) {
            // The last chunk is followed by zero or more trailer fields.
            size_t metadata = 0;
            while (line(s, &callbacks)) {
                metadata += s.size() + 2;
                if (metadata > max_header_bytes) return BodyResult::failed;
                if (s.empty()) return BodyResult::complete;
                std::string_view key;
                if (!field_name(s, key) || equal_ci(key, "content-length") || equal_ci(key, "transfer-encoding"))
                    return BodyResult::failed;
            }
            return BodyResult::failed;
        }
        if (!consume(size, callbacks) || !line(s, &callbacks) || !s.empty()) return BodyResult::failed;
        limit -= size;
        if (missing_chunk) {
            int error;
            while (!refill(nullptr, &error)) {
                if (error >= 0) return BodyResult::failed;
                switch (missing_chunk(callbacks.context, error)) {
                case ChunkDecision::verified: return BodyResult::verified;
                case ChunkDecision::abort: return BodyResult::failed;
                case ChunkDecision::resume: break;
                }
            }
        }
    }
    return BodyResult::failed;
}

}  // namespace bridge::http
