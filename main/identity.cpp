#include "identity.hpp"

extern "C" {
extern const uint8_t _binary_bridge_certificate_der_start[];
extern const uint8_t _binary_bridge_certificate_der_end[];
extern const uint8_t _binary_bridge_private_key_der_start[];
extern const uint8_t _binary_bridge_private_key_der_end[];
extern const uint8_t _binary_bridge_discover_request_bplist_start[];
extern const uint8_t _binary_bridge_discover_request_bplist_end[];
extern const uint8_t _binary_bridge_answer_bplist_start[];
extern const uint8_t _binary_bridge_answer_bplist_end[];
}

namespace bridge::identity {

std::span<const uint8_t> certificate() {
    return {_binary_bridge_certificate_der_start, _binary_bridge_certificate_der_end};
}

std::span<const uint8_t> private_key() {
    return {_binary_bridge_private_key_der_start, _binary_bridge_private_key_der_end};
}

std::span<const uint8_t> discover() {
    return {_binary_bridge_answer_bplist_start, _binary_bridge_answer_bplist_end};
}

std::span<const uint8_t> discover_request() {
    return {_binary_bridge_discover_request_bplist_start, _binary_bridge_discover_request_bplist_end};
}

}  // namespace bridge::identity
