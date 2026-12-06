#pragma once

#include "peer_directory.hpp"

namespace bridge::discovery {

// Called only on the directory owner's task, after nvs_flash_init().
void restore_names(Directory& directory);
void flush_names(Directory& directory, uint64_t now_ms);

}  // namespace bridge::discovery
