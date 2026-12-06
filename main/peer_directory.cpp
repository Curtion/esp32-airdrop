#include "peer_directory.hpp"

#include <algorithm>

namespace bridge::discovery {
namespace {

bool equal_label(std::string_view a, std::string_view b) {
    auto fold = [](char c) { return c >= 'A' && c <= 'Z' ? c + ('a' - 'A') : int(c); };
    return a.size() == b.size() && std::equal(a.begin(), a.end(), b.begin(),
                                              [&](char x, char y) { return fold(x) == fold(y); });
}

bool uuid(std::string_view text) {
    if (text.size() == 42 && equal_label(text.substr(36), ".local")) text.remove_suffix(6);
    if (text.size() != 36) return false;
    for (size_t i = 0; i < text.size(); ++i) {
        const char c = text[i];
        if (i == 8 || i == 13 || i == 18 || i == 23) {
            if (c != '-') return false;
        } else if (!(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f') && !(c >= 'A' && c <= 'F')) {
            return false;
        }
    }
    return true;
}

std::string_view readable(std::string_view name) {
    if (uuid(name)) return {};
    bool visible = false;
    size_t length = 0;
    for (size_t i = 0; i < name.size();) {
        const auto lead = static_cast<uint8_t>(name[i++]);
        if (lead < 0x80) {
            if (lead < 0x20 || lead == 0x7f) return {};
            if (i <= 80) {
                visible |= lead != ' ';
                length = i;
            }
            continue;
        }
        if (lead < 0xc2 || lead > 0xf4) return {};
        unsigned count = lead < 0xe0 ? 1 : (lead < 0xf0 ? 2 : 3);
        if (count > name.size() - i) return {};
        const auto second = static_cast<uint8_t>(name[i]);
        // Exclude overlong sequences, UTF-16 surrogates and values past U+10FFFF.
        if ((lead == 0xe0 && second < 0xa0) || (lead == 0xed && second >= 0xa0) ||
            (lead == 0xf0 && second < 0x90) || (lead == 0xf4 && second >= 0x90) ||
            (lead == 0xc2 && second < 0xa0)) return {}; // U+0080..009F are controls.
        while (count--) {
            if ((static_cast<uint8_t>(name[i++]) & 0xc0) != 0x80) return {};
        }
        if (i <= 80) {
            length = i;
            visible = true;
        }
    }
    return visible ? name.substr(0, length) : std::string_view{};
}
}  // namespace

bool Directory::observe(const Mac& mac, std::span<const uint8_t> packet, uint64_t now,
                        Resolve resolve, void* context) {
    struct Batch { Directory& directory; const Mac& mac; uint64_t now; } batch{*this, mac, now};
    bool valid = mdns::wire::read_response(packet, [](void* opaque, const mdns::wire::Observation& rr) {
        auto& batch = *static_cast<Batch*>(opaque);
        batch.directory.record(batch.mac, rr, batch.now);
    }, &batch);
    if (valid && resolve) {
        for (auto& item : instances_) {
            if (item.mac == mac) resolve_missing(item, now, resolve, context);
        }
    }
    return valid;
}

void Directory::record(const Mac& mac, const mdns::wire::Observation& rr, uint64_t now) {
    using mdns::wire::Kind;
    Instance* slot = nullptr;
    Instance* vacant = nullptr;
    Instance* unqualified = nullptr;
    for (auto& item : instances_) {
        if (std::max({item.expires, item.ptr_until, item.detail_until}) <= now) {
            if (!vacant) vacant = &item;
        } else if (item.mac == mac && rr.flags == item.flags && rr.instance.size() == item.length &&
                   equal_label(rr.instance, {item.label.data(), item.length})) {
            slot = &item;
            break;
        } else if (item.expires <= now && !unqualified) {
            unqualified = &item;
        }
    }
    const bool presence = (rr.kind == Kind::ptr && rr.flags == 1) || (rr.kind == Kind::txt && rr.airdrop);
    if (!slot) {
        if (!rr.ttl || (rr.kind == Kind::txt && !rr.airdrop)) return;
        slot = vacant ? vacant : (presence ? unqualified : nullptr);
        if (!slot) return;
        *slot = {};
        slot->mac = mac;
        slot->flags = rr.flags;
        slot->length = static_cast<uint8_t>(rr.instance.size());
        std::copy(rr.instance.begin(), rr.instance.end(), slot->label.begin());
    }
    const uint64_t until = now + uint64_t(std::max<uint32_t>(1, rr.ttl)) * 1000;
    auto& record_until = rr.kind == Kind::ptr ? slot->ptr_until : slot->detail_until;
    record_until = rr.ttl ? until : std::min(record_until, until);
    if (rr.kind == Kind::ptr) {
        if (!rr.ttl) slot->ptr_until = 0;
        else if (slot->attempts == 4 && now >= slot->next_resolve) slot->attempts = 0;
        if (rr.ttl && rr.flags == 2 && slot->marked && slot->detail_until > slot->expires) {
            slot->expires = slot->detail_until;
            slot->refresh_percent = 80;
        }
    } else {
        slot->attempts = 0;
        slot->next_resolve = 0;
    }
    if (rr.kind == Kind::srv && rr.ttl) {
        slot->port = rr.port;
        remember(mac, rr.name, 1, now);
    }
    if (rr.kind == Kind::txt) {
        slot->marked = rr.ttl && rr.airdrop;
        if (slot->marked) remember(mac, rr.name, 3, now);
    }
    if (presence && rr.ttl) {
        const size_t cached = find_name(mac);
        if (cached < names_.size()) last_used_[cached] = ++use_order_;
        slot->expires = until;
        slot->ttl = rr.ttl;
        slot->refresh_percent = 80;
    } else if (rr.kind != Kind::srv && (!rr.ttl || rr.kind == Kind::txt)) {
        slot->expires = std::min(slot->expires, now + 1000);
        slot->refresh_percent = 100;
    }
}

void Directory::resolve_missing(Instance& item, uint64_t now, Resolve resolve, void* context) {
    if (!resolve || item.ptr_until <= now || item.detail_until > now ||
        item.attempts >= 4 || item.next_resolve > now) return;
    item.next_resolve = now + (1000u << item.attempts++);
    resolve(context, {item.label.data(), item.length}, item.flags);
}

bool Directory::refresh_due(uint64_t now, Resolve resolve, void* context) {
    bool due = false;
    for (auto& item : instances_) {
        resolve_missing(item, now, resolve, context);
        if (item.expires <= now) continue;
        const auto previous = item.refresh_percent;
        while (item.refresh_percent < 100 &&
               item.expires - now <= uint64_t(item.ttl) * 10 * (100 - item.refresh_percent)) {
            item.refresh_percent += 5;
            due = true;
        }
        if (item.flags == 2 && resolve && previous != item.refresh_percent) {
            resolve(context, {item.label.data(), item.length}, item.flags);
        }
    }
    return due;
}

void Directory::remember(const Mac& mac, std::string_view name, uint64_t now) {
    remember(mac, name, 2, now);
}

size_t Directory::find_name(const Mac& mac) const {
    for (size_t i = 0; i < names_.size(); ++i) {
        if (names_[i].quality && names_[i].mac == mac) return i;
    }
    return names_.size();
}

void Directory::remember(const Mac& mac, std::string_view name, uint8_t quality, uint64_t now) {
    name = readable(name);
    if (name.empty()) return;
    size_t slot = find_name(mac);
    if (slot < names_.size()) {
        last_used_[slot] = ++use_order_;
        const auto& old = names_[slot];
        if (quality < old.quality || (quality == old.quality && name == old.name.data())) return;
    } else {
        slot = 0;
        for (size_t i = 0; i < names_.size(); ++i) {
            if (!names_[i].quality) { slot = i; break; }
            if (last_used_[i] < last_used_[slot]) slot = i;
        }
    }
    names_[slot] = {mac, quality, {}};
    std::copy(name.begin(), name.end(), names_[slot].name.begin());
    last_used_[slot] = ++use_order_;
    save_after_ = now + 5000;
}

void Directory::restore(const NameImage& image) {
    names_ = {};
    last_used_ = {};
    use_order_ = 0;
    size_t slot = 0;
    for (const auto& entry : image) {
        if (!entry.quality || entry.quality > 3 || entry.name.back() ||
            readable(entry.name.data()).empty() || find_name(entry.mac) != names_.size()) continue;
        names_[slot++] = entry;
    }
    save_after_ = retry_after_ = 0;
}

bool Directory::persist(uint64_t now, SaveNames save, void* context) {
    if (!save_after_ || now < save_after_ || now < retry_after_) return false;
    if (!save(context, names_)) {
        retry_after_ = now + 30000;
        return false;
    }
    save_after_ = retry_after_ = 0;
    return true;
}

size_t Directory::snapshot(std::span<Peer> out, uint64_t now) const {
    size_t count = 0;
    for (const auto& item : instances_) {
        if (item.expires <= now) continue;
        auto peers = out.first(count);
        auto it = std::find_if(peers.begin(), peers.end(), [&](const Peer& p) { return p.mac == item.mac; });
        if (it != peers.end()) {
            it->flags |= item.flags;
            if (item.flags == 1 && item.port && item.detail_until > now) it->port = item.port;
        } else if (count < std::min<size_t>(16, out.size())) {
            auto& peer = out[count++];
            peer = {item.mac,item.flags, item.port && item.detail_until > now ? item.port : uint16_t{8770}};
            const size_t slot = find_name(item.mac);
            if (slot < names_.size()) {
                peer.name = names_[slot].name;
                peer.resolved = names_[slot].quality >= 2;
            }
        }
    }
    std::sort(out.begin(), out.begin() + count, [](const Peer& a, const Peer& b) { return a.mac < b.mac; });
    return count;
}

}  // namespace bridge::discovery
