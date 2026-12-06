#include "http.hpp"
#include "identity.hpp"
#include "tls.hpp"

#include <cstdio>

namespace bridge::http {

bool post_plist(tls::Connection& connection, Reader& reader, const char* ipv6, uint16_t port,
                const char* path, std::span<const uint8_t> body, bool keep_alive, Response& response) {
    char header[320];
    const int n = std::snprintf(header, sizeof(header),
        "POST %s HTTP/1.1\r\nHost: [%s]:%u\r\nUser-Agent: AirDrop/1.0\r\n"
        "Content-Type: application/octet-stream\r\nContent-Length: %zu\r\n"
        "Connection: %s\r\nAccept: */*\r\nAccept-Encoding: identity\r\n\r\n",
        path, ipv6, static_cast<unsigned>(port), body.size(), keep_alive ? "keep-alive" : "close");
    return n > 0 && static_cast<size_t>(n) < sizeof(header) &&
           connection.write(std::string_view(header, n)) && connection.write(body) && reader.response(response);
}

bool post_discover(tls::Connection& connection, Reader& reader, const char* ipv6, uint16_t port,
                   Response& response) {
    return post_plist(connection, reader, ipv6, port, "/Discover", identity::discover_request(), false, response);
}

bool respond(tls::Connection& connection, const char* status, bool keep_alive,
             std::span<const uint8_t> body) {
    char header[192];
    const int n = std::snprintf(header, sizeof(header),
            "HTTP/1.1 %s\r\nContent-Type: application/octet-stream\r\n"
            "Content-Length: %zu\r\nConnection: %s\r\n\r\n",
            status, body.size(), keep_alive ? "keep-alive" : "close");
    return n > 0 && static_cast<size_t>(n) < sizeof(header) &&
           connection.write(std::string_view(header, n)) && connection.write(body);
}

}  // namespace bridge::http
