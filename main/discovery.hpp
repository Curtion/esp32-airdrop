#pragma once

#include "health.hpp"

namespace bridge::discovery {

// Start after awdl::init() has initialized NVS.
void init();
void open();
void close();
bool refresh(bool force_names);
void poll();

// Both directions reserve the same slot. A nonzero lease guarantees that
// browsing and any active name lookup have stopped until its owner releases it.
uint32_t acquire_transfer(health::TransferActivity activity);
void release_transfer(uint32_t lease);

}  // namespace bridge::discovery
