#pragma once

#include "frame.hpp"
#include "http.hpp"

#include <array>
#include "esp_err.h"

namespace bridge::receive {

esp_err_t init();
void open_session();
void close_session(bool replacing);
void expire();
void bad_usb_frame();
bool dispatch(Frame frame);

// A connection keeps its session generation once it has participated in a transfer.
bool request(tls::Connection& connection, http::Reader& reader, const http::Request& request,
             const std::array<uint8_t, 16>& peer, uint32_t& generation);

}  // namespace bridge::receive
