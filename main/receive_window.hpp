#pragma once

#include <cstdint>
#include <span>

namespace bridge {

// Cumulative RECV_DATA frame numbers, scoped to a single transfer. Even with
// one-byte frames the 1 GiB archive limit keeps both counters below UINT32_MAX.
class ReceiveWindow {
public:
    bool available() const { return sent_ - consumed_ < window_frames; }

    bool credit(std::span<const uint8_t> payload, bool writing = false) {
        if (payload.size() != 4) return false;
        const uint32_t next = uint32_t(payload[0]) | uint32_t(payload[1]) << 8 |
                              uint32_t(payload[2]) << 16 | uint32_t(payload[3]) << 24;
        if (next <= consumed_) return false;
        if (next > sent_) {
            // USB writes run outside the slot lock. The host may have read the
            // current frame before the writer reacquires it to record success.
            if (!writing || pending_ || next != sent_ + 1 || !available()) return false;
            pending_ = true;
        } else {
            consumed_ = next;
        }
        return true;
    }

    void published() {
        ++sent_;
        if (pending_) {
            consumed_ = sent_;
            pending_ = false;
        }
    }

    void write_failed() { pending_ = false; }

private:
    static constexpr uint32_t window_frames = 4;
    uint32_t sent_{}, consumed_{};
    bool pending_{};
};

}  // namespace bridge
