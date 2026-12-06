#pragma once

#include "frame.hpp"
#include "esp_err.h"

namespace bridge::send {

esp_err_t init();
// The USB owner launches the reserved transfer only after CMD_ACK is queued.
Status reserve(Frame start);
void launch();
void close_session();
void bad_usb_frame();
void expire();
bool dispatch(Frame frame);

}  // namespace bridge::send
