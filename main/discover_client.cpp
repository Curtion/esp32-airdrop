#include "discover_client.hpp"
#include "bplist.hpp"
#include "http.hpp"
#include "tls.hpp"

#include <cstring>
#include <memory>

#include "esp_heap_caps.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "lwip/sockets.h"

namespace bridge::discover_client {
namespace {

struct Lookup {
    Result result;
    std::array<uint8_t, 16> address;
    uint16_t port;
    bool active;                        // Owner task, never touched by worker.
    std::atomic_bool cancelled, done;   // done publishes result after TLS cleanup.
};

Lookup lookup;
constexpr size_t max_body = 64 * 1024;

bool read_name() {
    tls::Connection connection;
    if (connection.connect(lookup.address, lookup.port, 10, lookup.cancelled) != 0) return false;

    char host[INET6_ADDRSTRLEN];
    in6_addr address{};
    std::memcpy(&address, lookup.address.data(), lookup.address.size());
    if (!inet_ntop(AF_INET6, &address, host, sizeof(host))) return false;
    http::Reader reader(connection);
    http::Response response;
    if (!http::post_discover(connection, reader, host, lookup.port, response) ||
        response.status != 200 || response.length > max_body) return false;
    const size_t capacity = response.has_length ? response.length : max_body;
    if (!capacity) return false;
    using Buffer = std::unique_ptr<uint8_t, decltype(&heap_caps_free)>;
    Buffer body(static_cast<uint8_t*>(heap_caps_malloc(capacity, MALLOC_CAP_SPIRAM | MALLOC_CAP_8BIT)), heap_caps_free);
    size_t size{};
    if (!body || !reader.read_body(response, {body.get(), capacity}, size) ||
        !bplist::read_string({body.get(), size}, "ReceiverComputerName", lookup.result.name)) return false;
    connection.finish();
    return true;
}

void run(void*) {
    if (!read_name()) lookup.result.name[0] = 0;
    lookup.done.store(true);
    vTaskDelete(nullptr);
}

}  // namespace

bool start(const std::array<uint8_t, 6>& mac, const std::array<uint8_t, 16>& address, uint16_t port) {
    if (lookup.active) return false;
    lookup.result = {mac, {}};
    lookup.address = address;
    lookup.port = port;
    lookup.done.store(false);
    lookup.cancelled.store(false);
    lookup.active = xTaskCreate(run, "airdrop_name", 12 * 1024, nullptr, 4, nullptr) == pdPASS;
    return lookup.active;
}

bool poll(Result& result) {
    if (!lookup.active || !lookup.done.load()) return false;
    result = lookup.result;
    lookup.active = false;
    return true;
}

void cancel() {
    if (!lookup.active) return;
    lookup.cancelled.store(true);
    while (!lookup.done.load()) vTaskDelay(1);
    lookup.active = false;
}

}  // namespace bridge::discover_client
