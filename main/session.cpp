#include "session.hpp"
#include "receive.hpp"
#include "send.hpp"
#include "awdl_radio.hpp"
#include "business_log.hpp"
#include "health.hpp"
#include "discovery.hpp"
#include "usb_transport.hpp"

#include <algorithm>
#include <cinttypes>
#include <string_view>

#include "esp_system.h"
#include "sdkconfig.h"

namespace bridge {
namespace {

constexpr uint8_t version = 3;
constexpr uint32_t inactivity_ms = 15'000;
constexpr uint64_t max_file_size = 1ull << 30;
constexpr std::string_view firmware_version = CONFIG_BRIDGE_FIRMWARE_VERSION;
constexpr std::string_view display_name = CONFIG_BRIDGE_DISPLAY_NAME;
static_assert(firmware_version.size() <= 32 && display_name.size() <= 64);
constexpr size_t hello_ack_size = 20 + firmware_version.size() + display_name.size();

bool reply(Type type, uint32_t id, std::span<const uint8_t> payload) {
    std::array<uint8_t, header_size + std::max<size_t>(hello_ack_size, 40)> bytes;
    const size_t size = encode_frame({type, id, payload}, bytes);
    return size != 0 && usb::write_frame(std::span(bytes).first(size), pdMS_TO_TICKS(100));
}

bool acknowledge(uint32_t id, Status status) {
    const uint8_t payload[]{static_cast<uint8_t>(status), 0};
    return reply(Type::cmd_ack, id, payload);
}

}  // namespace

void Session::start() {
    const uint8_t payload[]{version, static_cast<uint8_t>(esp_reset_reason())};
    reply(Type::ready, 0, payload);
}

void Session::close(bool replacing) {
    active_ = false;
    send::close_session();
    receive::close_session(replacing);
    business_log::reset_session();
    last_activity_ms_ = 0;
}

void Session::expire(uint32_t now_ms) {
    receive::expire();
    send::expire();
    if (active_ && now_ms - last_activity_ms_ >= inactivity_ms) {
        close();
    }
}

void Session::reject_bad_frame() {
    ++usb_crc_errors_;
    send::bad_usb_frame();
    receive::bad_usb_frame();
    AD_LOGW(LogModule::usb, "Discarding malformed frame (total %" PRIu32 ")", usb_crc_errors_);
}

void Session::hello(Frame frame, uint32_t now_ms) {
    const auto data = frame.payload;
    if (data.size() != 4) {
        acknowledge(frame.id, Status::invalid_arg);
        return;
    }
    if (data[0] != version) {
        acknowledge(frame.id, Status::unsupported_version);
        return;
    }
    if (data[1] > 1 || data[3] != 0 || (data[1] == 1 && data[2] > 4)) {
        acknowledge(frame.id, Status::invalid_arg);
        return;
    }
    const bool open = data[1] == 1;
    if (open) {
        close(true);
        active_ = true;
        business_log::reset_session(static_cast<LogLevel>(data[2]));
        last_activity_ms_ = now_ms;
    }

    std::array<uint8_t, hello_ack_size> ack{};
    ack[0] = version;
    ack[1] = active_;
    ack[2] = static_cast<uint8_t>(max_payload);
    ack[3] = static_cast<uint8_t>(max_payload >> 8);
    for (size_t i = 0; i < 8; ++i) {
        ack[4 + i] = static_cast<uint8_t>(max_file_size >> (8 * i));
    }
    const auto& mac = awdl::local_mac();
    std::copy(mac.begin(), mac.end(), ack.begin() + 12);
    ack[18] = firmware_version.size();
    auto name = std::copy(firmware_version.begin(), firmware_version.end(), ack.begin() + 19);
    *name++ = display_name.size();
    std::copy(display_name.begin(), display_name.end(), name);
    const bool sent = reply(Type::hello_ack, frame.id, ack);
    if (open) {
        if (!sent) {
            close();
            return;
        }
        receive::open_session();
        AD_LOGI(LogModule::sys, "Session opened");
    }
}

void Session::dispatch(Frame frame, uint32_t now_ms) {
    if (frame.type != Type::send_data) {
        expire(now_ms);
    }
    if (frame.type == Type::recv_ack || frame.type == Type::recv_ask_reply || frame.type == Type::recv_credit ||
        (frame.type == Type::transfer_abort && frame.id >= 0x80000001)) {
        if (active_ && frame.id >= 0x80000001 && receive::dispatch(frame)) last_activity_ms_ = now_ms;
        return;
    }
    // Host control request IDs occupy only the lower, nonzero half.
    if (frame.id == 0 || frame.id > 0x7fffffffu) {
        return;
    }
    switch (frame.type) {
    case Type::hello:
        hello(frame, now_ms);
        break;
    case Type::goodbye:
        if (frame.payload.empty()) {
            close();
        } else {
            acknowledge(frame.id, Status::invalid_arg);
        }
        break;
    case Type::ping:
        if (!active_) {
            acknowledge(frame.id, Status::no_session);
        } else if (frame.payload.size() != 4) {
            acknowledge(frame.id, Status::invalid_arg);
        } else {
            last_activity_ms_ = now_ms;
            reply(Type::pong, frame.id, frame.payload);
            AD_LOGD(LogModule::usb, "PING id=%" PRIu32, frame.id);
        }
        break;
    case Type::set_log_level:
        if (!active_) {
            acknowledge(frame.id, Status::no_session);
        } else if (frame.payload.size() != 1 || frame.payload[0] > static_cast<uint8_t>(LogLevel::debug)) {
            acknowledge(frame.id, Status::invalid_arg);
        } else {
            last_activity_ms_ = now_ms;
            business_log::set_level(static_cast<LogLevel>(frame.payload[0]));
            acknowledge(frame.id, Status::ok);
        }
        break;
    case Type::refresh_peers:
        if (!active_) {
            acknowledge(frame.id, Status::no_session);
        } else if (frame.payload.size() != 1 || frame.payload[0] > 1) {
            acknowledge(frame.id, Status::invalid_arg);
        } else {
            last_activity_ms_ = now_ms;
            acknowledge(frame.id, discovery::refresh(frame.payload[0] != 0) ? Status::ok : Status::busy);
        }
        break;
    case Type::send_start: {
        const Status status = active_ ? send::reserve(frame) : Status::no_session;
        const bool replied = acknowledge(frame.id, status);
        if (status == Status::ok) {
            last_activity_ms_ = now_ms;
            if (replied) send::launch();
            else send::close_session();
        }
        break;
    }
    case Type::send_data:
    case Type::send_end:
    case Type::transfer_abort:
        if (active_ && send::dispatch(frame)) last_activity_ms_ = now_ms;
        break;
    case Type::get_stats:
        if (!frame.payload.empty()) {
            acknowledge(frame.id, Status::invalid_arg);
        } else {
            if (active_) {
                last_activity_ms_ = now_ms;
            }
            reply(Type::stats, frame.id, health::snapshot(now_ms, business_log::dropped(), usb_crc_errors_));
        }
        break;
    default:
        acknowledge(frame.id, Status::unknown_type);
        break;
    }
}

}  // namespace bridge
