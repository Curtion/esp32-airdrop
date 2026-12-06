#include "airdrop_server.hpp"
#include "awdl_net.hpp"
#include "business_log.hpp"
#include "http.hpp"
#include "identity.hpp"
#include "receive.hpp"
#include "tls.hpp"

#include <cerrno>
#include <cstring>

#include "esp_attr.h"
#include "esp_heap_caps.h"
#include "freertos/FreeRTOS.h"
#include "freertos/idf_additions.h"
#include "freertos/queue.h"
#include "freertos/task.h"
#include "lwip/sockets.h"

namespace bridge::airdrop {
namespace {

constexpr size_t worker_count = 2;
constexpr size_t max_discover_body = 64 * 1024;
constexpr unsigned port = 8770;
EXT_RAM_BSS_ATTR std::array<std::array<uint8_t, 16384>, worker_count> io_buffers;
QueueHandle_t connections;
int listener;

void serve(tls::Connection& connection, const std::array<uint8_t, 16>& peer, std::span<uint8_t> io_buffer) {
    uint32_t generation{};
    http::Reader reader(connection, io_buffer);
    http::Request request;
    while (reader.request(request)) {
        if (!request.post) {
            http::respond(connection, "405 Method Not Allowed");
            return;
        }
        if (request.route == http::Route::ask || request.route == http::Route::upload) {
            if (!receive::request(connection, reader, request, peer, generation)) return;
            continue;
        }
        if (request.route != http::Route::discover) {
            http::respond(connection, "404 Not Found");
            return;
        }
        if (request.length > max_discover_body) {
            http::respond(connection, "413 Content Too Large");
            return;
        }
        if (request.expect_continue && !connection.write("HTTP/1.1 100 Continue\r\n\r\n")) return;
        if (!reader.discard_body(request, max_discover_body)) {
            http::respond(connection, "400 Bad Request");
            return;
        }
        if (!http::respond(connection, "200 OK", request.keep_alive, identity::discover())) return;
        AD_LOGD(LogModule::airdrop, "/Discover 200");
        if (!request.keep_alive) return;
    }
}

void worker(void* arg) {
    const auto index = reinterpret_cast<uintptr_t>(arg);
    int fd;
    for (;;) {
        if (xQueueReceive(connections, &fd, portMAX_DELAY) != pdTRUE) continue;
        tls::Connection connection(fd);
        const int result = connection.accept();
        if (result != 0) {
            AD_LOGD(LogModule::airdrop, "TLS handshake ended (%d)", result);
            continue;
        }
        sockaddr_in6 remote{};
        socklen_t size = sizeof(remote);
        if (getpeername(fd, reinterpret_cast<sockaddr*>(&remote), &size) != 0) continue;
        std::array<uint8_t, 16> peer{};
        std::memcpy(peer.data(), &remote.sin6_addr, peer.size());
        serve(connection, peer, io_buffers[index]);
        connection.finish();
    }
}

void accept_connections(void*) {
    for (;;) {
        const int fd = accept(listener, nullptr, nullptr);
        if (fd < 0) {
            if (errno != EINTR) vTaskDelay(pdMS_TO_TICKS(100));
            continue;
        }
        if (xQueueSend(connections, &fd, 0) != pdTRUE) close(fd);
    }
}

}  // namespace

esp_err_t init() {
    const auto address = awdl::net::local_address();
    sockaddr_in6 local{};
    local.sin6_len = sizeof(local);
    local.sin6_family = AF_INET6;
    local.sin6_port = htons(port);
    local.sin6_scope_id = awdl::net::scope_id();
    std::memcpy(&local.sin6_addr, address.data(), address.size());
    if (!local.sin6_scope_id) return ESP_ERR_INVALID_STATE;
    const auto result = tls::init();
    if (result != ESP_OK) return result;
    listener = socket(AF_INET6, SOCK_STREAM, IPPROTO_TCP);
    if (listener < 0) return ESP_FAIL;
    if (bind(listener, reinterpret_cast<const sockaddr*>(&local), sizeof(local)) != 0 ||
        listen(listener, worker_count) != 0) {
        AD_LOGE(LogModule::airdrop, "Failed to listen on AWDL port %u (errno %d)", port, errno);
        close(listener);
        return ESP_FAIL;
    }
    connections = xQueueCreate(worker_count, sizeof(int));
    TaskHandle_t workers[worker_count]{};
    if (connections) {
        size_t i = 0;
        for (; i < worker_count; ++i) {
            if (xTaskCreateWithCaps(worker, "airdrop_http", 12 * 1024,
                                    reinterpret_cast<void*>(static_cast<uintptr_t>(i)), 5, &workers[i],
                                    MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) != pdPASS) break;
        }
        if (i == worker_count &&
            xTaskCreateWithCaps(accept_connections, "airdrop_accept", 3072, nullptr, 5, nullptr,
                                MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT) == pdPASS) {
            AD_LOGI(LogModule::airdrop, "TLS listening on AWDL port %u", port);
            return ESP_OK;
        }
        while (i) vTaskDelete(workers[--i]);
        vQueueDelete(connections);
    }
    close(listener);
    return ESP_ERR_NO_MEM;
}

}  // namespace bridge::airdrop
