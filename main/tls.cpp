#include "tls.hpp"
#include "awdl_net.hpp"
#include "business_log.hpp"
#include "identity.hpp"

#include <algorithm>
#include <cerrno>
#include <cstring>
#include <fcntl.h>

#include "esp_netif.h"
#include "esp_timer.h"
#include "lwip/sockets.h"
#include "mbedtls/net_sockets.h"
#include "mbedtls/pk.h"
#include "mbedtls/x509_crt.h"
#include "psa/crypto.h"

namespace bridge::tls {
namespace {

mbedtls_x509_crt certificate;
mbedtls_pk_context key;
mbedtls_ssl_config server_config, client_config;

int configure(mbedtls_ssl_config& config, int role) {
    int result = mbedtls_ssl_config_defaults(&config, role, MBEDTLS_SSL_TRANSPORT_STREAM, MBEDTLS_SSL_PRESET_DEFAULT);
    if (result != 0) return result;
    // AirDrop accepts build-local self-signed identities for discovery.
    if (role == MBEDTLS_SSL_IS_CLIENT) mbedtls_ssl_conf_authmode(&config, MBEDTLS_SSL_VERIFY_NONE);
    // Server (Receive) prefers AES-128-GCM so macOS doesn't trigger mbedTLS's
    // constant-time MAC-then-Encrypt decryption loop; Client (Send) prefers
    // AES-128-CBC + HMAC-SHA1 where both AES and SHA run in ESP32-C5 GDMA hardware.
    static constexpr int server_suites[]{
#if defined(MBEDTLS_SSL_PROTO_TLS1_3)
        MBEDTLS_TLS1_3_AES_128_GCM_SHA256, MBEDTLS_TLS1_3_AES_256_GCM_SHA384,
#endif
        MBEDTLS_TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256, MBEDTLS_TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
        MBEDTLS_TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384, MBEDTLS_TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
        MBEDTLS_TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256, MBEDTLS_TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256, 0
    };
    static constexpr int client_suites[]{
        MBEDTLS_TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA, MBEDTLS_TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA,
#if defined(MBEDTLS_SSL_PROTO_TLS1_3)
        MBEDTLS_TLS1_3_AES_128_GCM_SHA256, MBEDTLS_TLS1_3_AES_256_GCM_SHA384,
#endif
        MBEDTLS_TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256, MBEDTLS_TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
        MBEDTLS_TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384, MBEDTLS_TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
        MBEDTLS_TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256, MBEDTLS_TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256, 0
    };
    mbedtls_ssl_conf_ciphersuites(&config, role == MBEDTLS_SSL_IS_CLIENT ? client_suites : server_suites);
    return mbedtls_ssl_conf_own_cert(&config, &certificate, &key);
}

sockaddr_in6 scoped(const std::array<uint8_t, 16>& bytes, unsigned scope, uint16_t port) {
    sockaddr_in6 address{};
    address.sin6_len = sizeof(address);
    address.sin6_family = AF_INET6;
    address.sin6_port = htons(port);
    address.sin6_scope_id = scope;
    std::memcpy(&address.sin6_addr, bytes.data(), bytes.size());
    return address;
}

int io_error(int want, int failure, bool nonblocking) {
    if (errno == EINTR) return want;
    if (errno == EAGAIN || errno == EWOULDBLOCK) return nonblocking ? want : MBEDTLS_ERR_SSL_TIMEOUT;
    return errno == ETIMEDOUT ? MBEDTLS_ERR_SSL_TIMEOUT : failure;
}

}  // namespace

esp_err_t init() {
    if (psa_crypto_init() != PSA_SUCCESS) return ESP_FAIL;
    mbedtls_x509_crt_init(&certificate);
    mbedtls_pk_init(&key);
    mbedtls_ssl_config_init(&server_config);
    mbedtls_ssl_config_init(&client_config);
    const auto der = identity::certificate();
    const auto secret = identity::private_key();
    int result = mbedtls_x509_crt_parse_der_nocopy(&certificate, der.data(), der.size());
    if (result == 0) result = mbedtls_pk_parse_key(&key, secret.data(), secret.size(), nullptr, 0);
    if (result == 0) result = configure(server_config, MBEDTLS_SSL_IS_SERVER);
    if (result == 0) result = configure(client_config, MBEDTLS_SSL_IS_CLIENT);
    if (result != 0) {
        AD_LOGE(LogModule::airdrop, "TLS identity/configuration error %d", result);
        mbedtls_ssl_config_free(&client_config);
        mbedtls_ssl_config_free(&server_config);
        mbedtls_pk_free(&key);
        mbedtls_x509_crt_free(&certificate);
        return ESP_FAIL;
    }
    return ESP_OK;
}

Connection::Connection() : Connection(-1) {}
Connection::Connection(int socket) : socket_(socket) { mbedtls_ssl_init(&ssl_); }

Connection::~Connection() {
    mbedtls_ssl_free(&ssl_);
    if (socket_ >= 0) close(socket_);
}

bool Connection::stopped() const {
    return cancelled_ && (cancelled_->load() || timed_out());
}

bool Connection::timed_out() const {
    return deadline_us_ && esp_timer_get_time() >= deadline_us_;
}

bool Connection::retry(int& result) {
    const bool write = result == MBEDTLS_ERR_SSL_WANT_WRITE;
    if (!write && result != MBEDTLS_ERR_SSL_WANT_READ) return false;
    if (!cancelled_) return true;
    while (!stopped()) {
        fd_set fds;
        FD_ZERO(&fds);
        FD_SET(socket_, &fds);
        fd_set errors = fds;
        timeval timeout{0, 50000};
        const int ready = select(socket_ + 1, write ? nullptr : &fds, write ? &fds : nullptr, &errors, &timeout);
        if (ready > 0 && !stopped()) return true;
        if (ready < 0 && errno != EINTR) {
            result = write ? MBEDTLS_ERR_NET_SEND_FAILED : MBEDTLS_ERR_NET_RECV_FAILED;
            return false;
        }
    }
    result = MBEDTLS_ERR_SSL_TIMEOUT;
    return false;
}

int Connection::send_bytes(void* context, const unsigned char* bytes, size_t size) {
    auto& self = *static_cast<Connection*>(context);
    if (self.stopped()) return MBEDTLS_ERR_SSL_TIMEOUT;
    const int n = send(self.socket_, bytes, size, 0);
    return n >= 0 ? n : io_error(MBEDTLS_ERR_SSL_WANT_WRITE, MBEDTLS_ERR_NET_SEND_FAILED, self.cancelled_ != nullptr);
}

int Connection::receive_bytes(void* context, unsigned char* bytes, size_t size) {
    auto& self = *static_cast<Connection*>(context);
    if (self.stopped()) return MBEDTLS_ERR_SSL_TIMEOUT;
    const int n = recv(self.socket_, bytes, size, 0);
    return n >= 0 ? n : io_error(MBEDTLS_ERR_SSL_WANT_READ, MBEDTLS_ERR_NET_RECV_FAILED, self.cancelled_ != nullptr);
}

bool Connection::set_timeout(unsigned seconds) {
    if (cancelled_) {
        deadline_us_ = esp_timer_get_time() + seconds * INT64_C(1000000);
        return true;
    }
    const timeval timeout{static_cast<time_t>(seconds), 0};
    return setsockopt(socket_, SOL_SOCKET, SO_RCVTIMEO, &timeout, sizeof(timeout)) == 0 &&
           setsockopt(socket_, SOL_SOCKET, SO_SNDTIMEO, &timeout, sizeof(timeout)) == 0;
}

int Connection::accept() {
    if (!set_timeout(15)) return MBEDTLS_ERR_NET_SOCKET_FAILED;
    return handshake(server_config);
}

int Connection::open_tcp(const std::array<uint8_t, 16>& address, uint16_t port,
                         int64_t deadline_us, const std::atomic_bool& cancelled) {
    const unsigned scope = awdl::net::scope_id();
    if (socket_ >= 0 || !port || !scope || address[0] != 0xfe || (address[1] & 0xc0) != 0x80)
        return EINVAL;
    cancelled_ = &cancelled;
    deadline_us_ = deadline_us;
    if (stopped()) return cancelled.load() ? ECANCELED : ETIMEDOUT;
    socket_ = socket(AF_INET6, SOCK_STREAM, IPPROTO_TCP);
    if (socket_ < 0 || fcntl(socket_, F_SETFL, O_NONBLOCK) < 0) return errno;
    ifreq device{};
    const auto local = scoped(awdl::net::local_address(), scope, 0);
    if (esp_netif_get_netif_impl_name(awdl::net::interface(), device.ifr_name) != ESP_OK) return ENODEV;
    if (setsockopt(socket_, SOL_SOCKET, SO_BINDTODEVICE, &device, sizeof(device)) != 0 ||
        bind(socket_, reinterpret_cast<const sockaddr*>(&local), sizeof(local)) != 0)
        return errno;
    // Bound the lwIP FIN allocation retry on close in low-memory conditions.
    const timeval close_timeout{0, 50000};
    if (setsockopt(socket_, SOL_SOCKET, SO_SNDTIMEO, &close_timeout, sizeof(close_timeout)) != 0)
        return errno;
    const auto peer = scoped(address, scope, port);
    if (::connect(socket_, reinterpret_cast<const sockaddr*>(&peer), sizeof(peer)) != 0) {
        if (errno != EINPROGRESS) return errno;
        int pending = MBEDTLS_ERR_SSL_WANT_WRITE;
        if (!retry(pending)) {
            if (cancelled.load()) return ECANCELED;
            return timed_out() ? ETIMEDOUT : EIO;
        }
        int error;
        socklen_t length = sizeof(error);
        if (getsockopt(socket_, SOL_SOCKET, SO_ERROR, &error, &length) != 0) return errno;
        return error;
    }
    return 0;
}

PortStatus Connection::probe(const std::array<uint8_t, 16>& address, uint16_t port,
                             int64_t deadline_us, const std::atomic_bool& cancelled) {
    Connection connection;
    const auto error = connection.open_tcp(address, port, deadline_us, cancelled);
    if (!error) return PortStatus::ready;
    // lwIP reports a reset during SYN_SENT as ECONNRESET (peer port closed).
    if (error == ECONNREFUSED || error == ECONNRESET || error == ETIMEDOUT)
        return PortStatus::refused_or_timed_out;
    return PortStatus::failed;
}

int Connection::connect(const std::array<uint8_t, 16>& address, uint16_t port,
                        unsigned seconds, const std::atomic_bool& cancelled) {
    const int error = open_tcp(address, port, esp_timer_get_time() + seconds * INT64_C(1000000), cancelled);
    if (error) return error == ETIMEDOUT ? MBEDTLS_ERR_SSL_TIMEOUT : MBEDTLS_ERR_NET_CONNECT_FAILED;
    return handshake(client_config);
}

int Connection::handshake(const mbedtls_ssl_config& config) {
    int result = mbedtls_ssl_setup(&ssl_, &config);
    if (result != 0) return result;
    mbedtls_ssl_set_bio(&ssl_, this, send_bytes, receive_bytes, nullptr);
    do { result = mbedtls_ssl_handshake(&ssl_); } while (retry(result));
    return result;
}

bool Connection::watch(const std::atomic_bool* cancel) {
    cancelled_ = cancel;
    server_watch_ = cancel != nullptr;
    if (fcntl(socket_, F_SETFL, cancel ? O_NONBLOCK : 0) < 0) return false;
    return set_timeout(15);
}

bool Connection::poll_open() {
    // watch() has made the descriptor nonblocking. Process at most one read
    // attempt, including encrypted close_notify, without consuming HTTP bytes.
    set_timeout(15);
    uint8_t unused{};
    const int n = mbedtls_ssl_read(&ssl_, &unused, 0);
    return n == MBEDTLS_ERR_SSL_WANT_READ || n == MBEDTLS_ERR_SSL_WANT_WRITE ||
           (n == 0 && mbedtls_ssl_get_bytes_avail(&ssl_) != 0);
}

int Connection::read(std::span<uint8_t> buffer) {
    if (server_watch_) set_timeout(15);
    if (stopped()) return MBEDTLS_ERR_SSL_TIMEOUT;
    int n;
    do { n = mbedtls_ssl_read(&ssl_, buffer.data(), buffer.size()); } while (retry(n));
    // Only an authenticated TLS close_notify completes a close-delimited HTTP
    // response. A bare TCP FIN may truncate a TLS stream at any record boundary.
    if (n == MBEDTLS_ERR_SSL_PEER_CLOSE_NOTIFY) return 0;
    return n == 0 ? MBEDTLS_ERR_NET_CONN_RESET : n;
}

bool Connection::write(std::span<const uint8_t> data) {
    if (server_watch_) set_timeout(15);
    while (!data.empty() && !stopped()) {
        const auto size = std::min<size_t>(data.size(), MBEDTLS_SSL_OUT_CONTENT_LEN);
        int n;
        do { n = mbedtls_ssl_write(&ssl_, data.data(), size); } while (retry(n));
        if (n <= 0) return false;
        data = data.subspan(n);
    }
    return data.empty();
}

bool Connection::write(std::string_view data) {
    return write({reinterpret_cast<const uint8_t*>(data.data()), data.size()});
}

void Connection::finish() {
    int result;
    do { result = mbedtls_ssl_close_notify(&ssl_); } while (retry(result));
}

}  // namespace bridge::tls
