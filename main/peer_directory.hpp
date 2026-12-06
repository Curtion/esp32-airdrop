#pragma once

#include "awdl_wire.hpp"
#include "mdns_wire.hpp"

namespace bridge::discovery {

using Mac = awdl::Mac;
using Label = std::array<char, 81>;
struct Peer {
    Mac mac{};
    uint8_t flags{};
    uint16_t port{};
    Label name{};
    bool resolved{};
};

using Resolve = void (*)(void*, std::string_view instance_label, uint8_t flags);

// Fixed on-flash v1 layout. LRU and service lifetimes are boot-local.
struct StoredName {
    Mac mac{};
    uint8_t quality{}; // 0 = empty, 1 = hostname, 2 = /Discover, 3 = dnm
    Label name{};
};
static_assert(sizeof(StoredName) == 88);
using NameImage = std::array<StoredName,16>;
using SaveNames = bool (*)(void*, const NameImage&);

class Directory {
public:
    bool observe(const Mac& mac, std::span<const uint8_t> packet, uint64_t now_ms,
                 Resolve resolve = nullptr, void* context = nullptr);
    size_t snapshot(std::span<Peer> out, uint64_t now_ms) const;
    void remember(const Mac& mac, std::string_view name, uint64_t now_ms);
    bool refresh_due(uint64_t now_ms, Resolve resolve = nullptr, void* context = nullptr);
    void restore(const NameImage& image);
    bool persist(uint64_t now_ms, SaveNames save, void* context);

private:
    struct Instance {
        Mac mac{};
        uint8_t flags{};
        std::array<char,63> label{};
        uint8_t length{};
        uint16_t port{};
        uint64_t ptr_until{}, detail_until{}, next_resolve{};
        uint64_t expires{};
        uint32_t ttl{};
        uint8_t refresh_percent{};
        uint8_t attempts{};
        bool marked{};
    };
    std::array<Instance,32> instances_{};
    NameImage names_{};
    std::array<uint64_t,16> last_used_{};
    uint64_t use_order_{};
    uint64_t save_after_{}, retry_after_{};
    size_t find_name(const Mac& mac) const;
    void remember(const Mac& mac, std::string_view name, uint8_t quality, uint64_t now);
    void record(const Mac& mac, const mdns::wire::Observation& rr, uint64_t now);
    static void resolve_missing(Instance& item, uint64_t now, Resolve resolve, void* context);
};

}  // namespace bridge::discovery
