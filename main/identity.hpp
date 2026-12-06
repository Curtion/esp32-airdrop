#pragma once

#include <cstdint>
#include <span>

namespace bridge::identity {

// All views have static lifetime. Both TLS roles use the same build-local DER identity.
std::span<const uint8_t> certificate();
std::span<const uint8_t> private_key();

// Binary plist returned for /Discover and an accepted /Ask.
std::span<const uint8_t> discover();

// Binary plist sent to a traditional service on /Discover.
std::span<const uint8_t> discover_request();

}  // namespace bridge::identity
