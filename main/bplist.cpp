#include "bplist.hpp"

#include <algorithm>
#include <cstring>

namespace bridge::bplist {
namespace {

using Bytes = std::span<const uint8_t>;

uint64_t integer(Bytes bytes) {
    uint64_t value = 0;
    for (uint8_t byte : bytes) value = (value << 8) | byte;
    return value;
}

struct Dictionary {
    Bytes objects, offsets;
    size_t offset_width, ref_width;
    size_t work_left;
    bool ordered;

    size_t object_count() const { return offsets.size() / offset_width; }
    uint64_t offset(uint64_t id) const {
        return integer(offsets.subspan(id * offset_width, offset_width));
    }

    Bytes from(uint64_t id) {
        if (id >= object_count() || !work_left) return {};
        --work_left;
        return objects.subspan(static_cast<size_t>(offset(id)));
    }

    // Offsets are indexed by ID, usually in file order. A work budget bounds
    // repeated dictionary visits and scans of an unordered offset table.
    Bytes object(uint64_t id) {
        const size_t count = object_count();
        const auto suffix = from(id);
        if (suffix.empty()) return {};
        const size_t start = objects.size() - suffix.size();
        size_t end = objects.size();
        if (ordered) {
            if (id + 1 < count) end = static_cast<size_t>(offset(id + 1));
        } else {
            if (work_left < count) return {};
            work_left -= count;
            for (size_t i = 0; i < count; ++i) {
                const size_t pos = static_cast<size_t>(offset(i));
                if (pos == start && i != id) return {};
                if (pos > start && pos < end) end = pos;
            }
        }
        return objects.subspan(start, end - start);
    }
};

// Collection/string markers count elements, including UTF-16 code units.
bool counted(Bytes object, unsigned type, size_t element_width, Bytes& data) {
    if (object.empty() || (object.front() >> 4) != type) return false;
    uint64_t count = object.front() & 15;
    object = object.subspan(1);
    if (count == 15) {
        if (object.empty() || object.front() < 0x10 || object.front() > 0x13) return false;
        const size_t width = size_t{1} << (object.front() & 15);
        object = object.subspan(1);
        if (object.size() < width) return false;
        count = integer(object.first(width));
        object = object.subspan(width);
    }
    if (count > object.size() / element_width) return false;
    data = object.first(count * element_width);
    return true;
}

bool key_matches(Bytes object, std::string_view key) {
    Bytes data;
    if (counted(object, 5, 1, data))
        return data.size() == key.size() && std::equal(data.begin(), data.end(), key.begin());
    if (!counted(object, 6, 2, data) || data.size() / 2 != key.size()) return false;
    for (size_t i = 0; i < key.size(); ++i) {
        if (data[i * 2] != 0 || data[i * 2 + 1] != static_cast<uint8_t>(key[i])) return false;
    }
    return true;
}

bool decode_string(Bytes object, std::span<char> out) {
    Bytes data;
    if (counted(object, 5, 1, data)) {
        if (std::any_of(data.begin(), data.end(), [](uint8_t c) { return !c || c > 127; })) return false;
        const auto count = std::min(data.size(), out.size() - 1);
        std::memcpy(out.data(), data.data(), count);
        out[count] = 0;
        return true;
    }
    if (!counted(object, 6, 2, data)) return false;
    size_t written = 0;
    bool fits = true;
    while (!data.empty()) {
        uint32_t code = integer(data.first(2));
        data = data.subspan(2);
        if (!code || (code >= 0xdc00 && code <= 0xdfff)) return false;
        if (code >= 0xd800 && code <= 0xdbff) {
            if (data.size() < 2) return false;
            const auto low = integer(data.first(2));
            if (low < 0xdc00 || low > 0xdfff) return false;
            data = data.subspan(2);
            code = 0x10000 + ((code - 0xd800) << 10) + (low - 0xdc00);
        }
        const unsigned size = code < 0x80 ? 1 : code < 0x800 ? 2 : code < 0x10000 ? 3 : 4;
        fits &= size < out.size() - written;
        if (fits) {
            static constexpr uint8_t prefix[]{0, 0, 0xc0, 0xe0, 0xf0};
            for (unsigned i = size; i > 1; --i) {
                out[written + i - 1] = static_cast<char>(0x80 | (code & 0x3f));
                code >>= 6;
            }
            out[written] = static_cast<char>(prefix[size] | code);
            written += size;
        }
    }
    out[written] = 0;
    return true;
}

bool open_dictionary(Bytes plist, Dictionary& dict, Bytes& root_object, size_t work_budget) {
    if (plist.size() < 8 + 32 || std::memcmp(plist.data(), "bplist00", 8)) return false;
    const auto trailer = plist.last(32);
    const size_t offset_width = trailer[6], ref_width = trailer[7];
    const auto count = integer(trailer.subspan(8, 8));
    const auto root = integer(trailer.subspan(16, 8));
    const auto table = integer(trailer.subspan(24, 8));
    if (!offset_width || offset_width > 8 || !ref_width || ref_width > 8 ||
        root >= count || table < 8 || table > plist.size() - 32 ||
        count > (plist.size() - 32 - table) / offset_width) return false;
    dict = {plist.first(table), plist.subspan(table, count * offset_width), offset_width, ref_width,
            work_budget, true};
    uint64_t previous = 0;
    for (size_t i = 0; i < count; ++i) {
        const auto pos = dict.offset(i);
        if (pos < 8 || pos >= table) return false;
        dict.ordered &= pos > previous;
        previous = pos;
    }
    root_object = dict.object(root);
    return !root_object.empty();
}

Bytes field_value(Dictionary& dict, Bytes object, std::string_view key) {
    Bytes pairs;
    const auto ref_width = dict.ref_width;
    if (!counted(object, 13, 2 * ref_width, pairs)) return {};
    const size_t keys_size = pairs.size() / 2;
    Bytes result;
    for (size_t i = 0; i < keys_size; i += ref_width) {
        const auto key_id = integer(pairs.subspan(i, ref_width));
        const auto field = dict.from(key_id);
        const auto value_id = integer(pairs.subspan(keys_size + i, ref_width));
        if (field.empty() || value_id >= dict.object_count()) return {};
        if (key_matches(field, key)) {
            // Only matched keys need an extent scan in an unordered table.
            if (!result.empty() || !key_matches(dict.object(key_id), key)) return {};
            result = dict.object(value_id);
            if (result.empty()) return {};
        }
    }
    return result;
}

bool add_file_size(Bytes size, uint64_t& total) {
    if (size.empty() || size.front() < 0x10 || size.front() > 0x13) return false;
    const size_t width = size_t{1} << (size.front() & 15);
    if (size.size() <= width) return false;
    const auto value = integer(size.subspan(1, width));
    if ((width == 8 && (value >> 63)) || value > UINT64_MAX - total) return false;
    total += value;
    return true;
}

}  // namespace

bool read_string(Bytes plist, std::string_view key, std::span<char> out) {
    Dictionary dict{};
    Bytes root;
    return !out.empty() && open_dictionary(plist, dict, root, SIZE_MAX) &&
           decode_string(field_value(dict, root, key), out);
}

AskMetadata read_ask(Bytes plist) {
    Dictionary dict{};
    Bytes root, files;
    AskMetadata meta{};
    if (plist.size() > max_ask_bytes || !open_dictionary(plist, dict, root, 8 * plist.size())) return meta;
    if (!decode_string(field_value(dict, root, "SenderComputerName"), meta.sender_name))
        meta.sender_name[0] = 0;
    if (!counted(field_value(dict, root, "Files"), 10, dict.ref_width, files)) return meta;
    const size_t count = files.size() / dict.ref_width;
    if (count > UINT16_MAX) return meta;
    uint64_t total = 0;
    bool known_size = true;
    while (!files.empty()) {
        const auto id = integer(files.first(dict.ref_width));
        const auto file = dict.object(id);
        Bytes pairs;
        if (!counted(file, 13, 2 * dict.ref_width, pairs)) return meta;
        if (files.size() == count * dict.ref_width &&
            !decode_string(field_value(dict, file, "FileName"), meta.primary_name))
            meta.primary_name[0] = 0;
        files = files.subspan(dict.ref_width);
        if (known_size) known_size = add_file_size(field_value(dict, file, "FileSize"), total);
    }
    meta.expected_files = static_cast<uint16_t>(count);
    meta.expected_size = known_size ? total : 0;
    return meta;
}

}  // namespace bridge::bplist
