#pragma once

#include "frame.hpp"
#include "send_wire.hpp"
#include <atomic>

namespace bridge::tls { class Connection; }

namespace bridge::send {

enum class State : uint8_t { waking = 1, connecting, waiting_accept, transferring, done, failed };

// The network worker owns this copy for the whole TLS exchange. The USB owner
// can cancel it without changing its manifest or invalidating its socket's watch.
struct Job {
    send_wire::Start start;
    uint32_t lease{};
    std::atomic_bool cancelled{};
    bool state(State phase);
    Status stream_archive(tls::Connection& connection);
};

Status send_file(Job& job);

}  // namespace bridge::send
