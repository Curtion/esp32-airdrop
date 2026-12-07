#pragma once

#include <array>
#include <atomic>
#include <cstdint>
#include <span>
#include <string_view>

#include "esp_err.h"
#include "mbedtls/ssl.h"

namespace bridge::tls {

// Both roles share the build-local parsed identity. Initialize once at startup.
esp_err_t init();

enum class PortStatus { ready, refused_or_timed_out, failed };

class Connection {
public:
    Connection();
    // Takes ownership of the connected socket, including on handshake failure.
    explicit Connection(int socket);
    ~Connection();
    Connection(const Connection&) = delete;
    Connection& operator=(const Connection&) = delete;

    int accept();
    // A client is bound to the AWDL interface for its entire lifetime. Its
    // absolute time budget covers handshake, reads and writes until rearmed.
    int connect(const std::array<uint8_t, 16>& address, uint16_t port,
                unsigned seconds, const std::atomic_bool& cancelled);
    // Open and close TCP without a TLS handshake, using the same AWDL binding.
    static PortStatus probe(const std::array<uint8_t, 16>& address, uint16_t port,
                            int64_t deadline_us, const std::atomic_bool& cancelled);
    // For an admitted incoming request, poll cancellation between socket waits.
    // A server read keeps its ordinary per-operation inactivity timeout.
    bool watch(const std::atomic_bool* cancel);
    // Nonblocking check while waiting for an incoming request's host decision.
    // Leaves any pipelined application bytes buffered for the HTTP reader.
    bool poll_open();
    int read(std::span<uint8_t> buffer);
    bool write(std::span<const uint8_t> data);
    bool write(std::string_view data);
    bool set_timeout(unsigned seconds);
    bool timed_out() const;
    void finish();

private:
    int open_tcp(const std::array<uint8_t, 16>& address, uint16_t port,
                 int64_t deadline_us, const std::atomic_bool& cancelled);
    int handshake(const mbedtls_ssl_config& config);
    bool retry(int& result);
    bool stopped() const;
    static int send_bytes(void* context, const unsigned char* bytes, size_t size);
    static int receive_bytes(void* context, unsigned char* bytes, size_t size);

    mbedtls_ssl_context ssl_;
    int socket_;
    int64_t deadline_us_{};
    bool server_watch_{};
    const std::atomic_bool* cancelled_{};
};

}  // namespace bridge::tls
