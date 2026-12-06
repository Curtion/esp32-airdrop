#include "send_client.hpp"
#include "awdl_net.hpp"
#include "awdl_radio.hpp"
#include "ble_wake.hpp"
#include "business_log.hpp"
#include "http.hpp"
#include "tls.hpp"

#include <algorithm>
#include <cstdio>
#include <cstring>

#include "esp_attr.h"
#include "esp_random.h"
#include "esp_timer.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "lwip/sockets.h"
#include "sdkconfig.h"

namespace bridge::send {
namespace {

EXT_RAM_BSS_ATTR std::array<uint8_t, 4096> ask_plist;

Status io_failure(const tls::Connection& connection) {
    return connection.timed_out() ? Status::timeout : Status::peer_unreachable;
}

Status finish_response(tls::Connection& connection, http::Reader& reader, const http::Response& result) {
    if (result.status != 200) {
        AD_LOGI(LogModule::airdrop, "Apple device returned HTTP %u", result.status);
        return Status::peer_rejected;
    }
    return reader.discard_body(result, 64 * 1024) ? Status::ok : io_failure(connection);
}

struct Destination {
    awdl::net::IPv6Address address;
    char host[INET6_ADDRSTRLEN];
    uint16_t port;
};

Status await_port(Job& job, const Destination& peer) {
    constexpr int64_t probe_us = 1'500'000, wake_us = 30'000'000;
    const auto probe = [&](int64_t deadline) {
        return tls::Connection::probe(peer.address, peer.port, deadline, job.cancelled);
    };
    const auto initial = probe(esp_timer_get_time() + probe_us);
    if (initial == tls::PortStatus::ready) return Status::ok;
    if (initial == tls::PortStatus::failed) return Status::peer_unreachable;
    if (!job.state(State::waking)) return Status::aborted;

    const auto deadline = esp_timer_get_time() + wake_us;
    ble_wake::Advertisement advertisement;
    if (advertisement.start(job.cancelled) != ESP_OK) return Status::peer_unreachable;
    while (!job.cancelled.load() && esp_timer_get_time() < deadline) {
        const auto now = esp_timer_get_time();
        const auto port = probe(std::min(now + probe_us, deadline));
        if (port == tls::PortStatus::ready)
            return advertisement.stop() == ESP_OK ? Status::ok : Status::peer_unreachable;
        if (port == tls::PortStatus::failed) break;
        // Refused connections may return immediately. Limit this transfer to
        // one poll per second while still responding promptly to cancellation.
        const auto next_poll = std::min(now + INT64_C(1000000), deadline);
        while (!job.cancelled.load() && esp_timer_get_time() < next_poll) vTaskDelay(pdMS_TO_TICKS(25));
    }
    return job.cancelled.load() ? Status::aborted : Status::peer_unreachable;
}

Status discover(Job& job, const Destination& peer) {
    tls::Connection connection;
    if (connection.connect(peer.address, peer.port, 10, job.cancelled)) return Status::peer_unreachable;
    http::Reader reader(connection);
    connection.set_timeout(15);
    http::Response response;
    if (!http::post_discover(connection, reader, peer.host, peer.port, response)) return io_failure(connection);
    const Status result = finish_response(connection, reader, response);
    if (result == Status::ok) connection.finish();
    return result;
}

void transfer_uuid(char (&uuid)[37]) {
    uint8_t bytes[16];
    esp_fill_random(bytes, sizeof(bytes));
    bytes[6] = (bytes[6] & 0x0f) | 0x40;
    bytes[8] = (bytes[8] & 0x3f) | 0x80;
    std::snprintf(uuid, sizeof(uuid),
        "%02X%02X%02X%02X-%02X%02X-%02X%02X-%02X%02X-%02X%02X%02X%02X%02X%02X",
        bytes[0], bytes[1], bytes[2], bytes[3], bytes[4], bytes[5], bytes[6], bytes[7],
        bytes[8], bytes[9], bytes[10], bytes[11], bytes[12], bytes[13], bytes[14], bytes[15]);
}

Status ask(Job& job, const Destination& peer, tls::Connection& connection, http::Reader& reader,
           const char* uuid, bool& keep_alive) {
    char sender_id[13];
    const auto& mac = awdl::local_mac();
    std::snprintf(sender_id, sizeof(sender_id), "%02x%02x%02x%02x%02x%02x",
                  mac[0], mac[1], mac[2], mac[3], mac[4], mac[5]);
    const auto size = send_wire::ask(job.start, CONFIG_BRIDGE_DISPLAY_NAME, sender_id, uuid, ask_plist);
    if (!size) return Status::internal;
    if (!job.state(State::waiting_accept)) return Status::aborted;
    connection.set_timeout(90);
    http::Response response;
    if (!http::post_plist(connection, reader, peer.host, peer.port, "/Ask", std::span(ask_plist).first(size),
                          true, response)) return io_failure(connection);
    keep_alive = response.keep_alive;
    return finish_response(connection, reader, response);
}

Status upload(Job& job, const Destination& peer, tls::Connection& connection, http::Reader& reader,
              const char* uuid) {
    char header[384];
    int n = std::snprintf(header, sizeof(header),
        "POST /Upload HTTP/1.1\r\nHost: [%s]:%u\r\nUser-Agent: AirDrop/1.0\r\n"
        "Content-Type: application/x-dvzip\r\nTransfer-Encoding: chunked\r\n"
        "TransferID: %s\r\nTotalBytes: %lu\r\nConnection: close\r\n\r\n",
        peer.host, static_cast<unsigned>(peer.port), uuid, static_cast<unsigned long>(job.start.file_size));
    if (n <= 0 || static_cast<size_t>(n) >= sizeof(header)) return Status::internal;
    connection.set_timeout(15);
    if (!connection.write(std::string_view(header, n))) return io_failure(connection);
    if (!job.state(State::transferring)) return Status::aborted;
    const auto result = job.stream_archive(connection);
    if (result != Status::ok) return result;
    connection.set_timeout(30);
    http::Response response;
    if (!reader.response(response)) return io_failure(connection);
    return finish_response(connection, reader, response);
}

Status ask_and_upload(Job& job, const Destination& peer) {
    char uuid[37];
    transfer_uuid(uuid);
    {
        tls::Connection connection;
        if (connection.connect(peer.address, peer.port, 10, job.cancelled)) return Status::peer_unreachable;
        http::Reader reader(connection);
        bool keep_alive{};
        const Status result = ask(job, peer, connection, reader, uuid, keep_alive);
        if (result != Status::ok) return result;
        if (keep_alive) return upload(job, peer, connection, reader, uuid);
    }
    tls::Connection connection;
    if (connection.connect(peer.address, peer.port, 10, job.cancelled)) return Status::peer_unreachable;
    http::Reader reader(connection);
    return upload(job, peer, connection, reader, uuid);
}

}  // namespace

Status send_file(Job& job) {
    Destination peer{awdl::net::link_local(job.start.mac), {}, job.start.port};
    in6_addr address{};
    std::memcpy(&address, peer.address.data(), peer.address.size());
    if (!inet_ntop(AF_INET6, &address, peer.host, sizeof(peer.host))) return Status::internal;
    auto result = await_port(job, peer);
    if (result != Status::ok) return result;
    if (!job.state(State::connecting)) return Status::aborted;
    result = discover(job, peer);
    if (result != Status::ok) return result;
    // sharingd expects a fresh TLS connection after /Discover.
    return ask_and_upload(job, peer);
}

}  // namespace bridge::send
