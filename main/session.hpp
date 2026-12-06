#pragma once

#include "frame.hpp"

#include <atomic>

namespace bridge {

// The USB task owns transitions. Network workers may read active().
class Session {
public:
    void start();
    void dispatch(Frame frame, uint32_t now_ms);
    void expire(uint32_t now_ms);
    void reject_bad_frame();
    bool active() const { return active_.load(); }

private:
    void hello(Frame frame, uint32_t now_ms);
    void close(bool replacing = false);

    std::atomic<bool> active_{false};
    uint32_t last_activity_ms_ = 0;
    uint32_t usb_crc_errors_ = 0;
};

}  // namespace bridge
