#include "send_wire.hpp"

#include <algorithm>
#include <charconv>
#include <cstring>
#include <initializer_list>
#include <utility>

namespace bridge::send_wire {
namespace {

constexpr uint32_t max_file_size = 1u << 30;
constexpr uint32_t invalid_code_point = UINT32_MAX;

// Consume one Unicode scalar. Reject incomplete, overlong and surrogate encodings.
uint32_t next_code_point(std::string_view& text) {
    const auto first = static_cast<uint8_t>(text.front());
    text.remove_prefix(1);
    if (first < 0x80) return first;
    if (first < 0xc2 || first > 0xf4) return invalid_code_point;
    const unsigned trailing = first < 0xe0 ? 1 : first < 0xf0 ? 2 : 3;
    if (text.size() < trailing) return invalid_code_point;
    uint32_t code = first & (0x7f >> (trailing + 1));
    for (unsigned i = 0; i < trailing; ++i) {
        const auto byte = static_cast<uint8_t>(text[i]);
        if ((byte & 0xc0) != 0x80) return invalid_code_point;
        code = (code << 6) | (byte & 63);
    }
    text.remove_prefix(trailing);
    constexpr uint32_t minimum[]{0, 0x80, 0x800, 0x10000};
    if (code < minimum[trailing] || code > 0x10ffff || (code >= 0xd800 && code <= 0xdfff))
        return invalid_code_point;
    return code;
}

bool valid_basename(std::string_view name) {
    if (name.empty() || name.size() > 255 || name == "." || name == "..") return false;
    while (!name.empty()) {
        const auto code = next_code_point(name);
        if (!code || code == '/' || code == '\\' || code == invalid_code_point) return false;
    }
    return true;
}

uint64_t little_endian(std::span<const uint8_t> field) {
    uint64_t value = 0;
    for (size_t i = 0; i < field.size(); ++i) value |= uint64_t{field[i]} << (8 * i);
    return value;
}

std::string_view filename(const Start& start) {
    const auto end = std::find(start.filename.begin(), start.filename.end(), '\0');
    return {start.filename.data(), static_cast<size_t>(end - start.filename.begin())};
}

bool valid_file(const Start& start, std::string_view name) {
    return start.file_size && start.file_size <= max_file_size && valid_basename(name);
}

std::string_view file_type(std::string_view name) {
    const auto dot = name.rfind('.');
    if (dot == name.npos || name.size() - dot > 5) return "public.data";
    char lower[5]{};
    const auto extension = name.substr(dot + 1);
    for (size_t i = 0; i < extension.size(); ++i) {
        char ch = extension[i];
        lower[i] = ch >= 'A' && ch <= 'Z' ? static_cast<char>(ch + ('a' - 'A')) : ch;
    }
    const std::string_view ext(lower);
    if (ext == "txt") return "public.plain-text";
    if (ext == "pdf") return "com.adobe.pdf";
    if (ext == "png") return "public.png";
    if (ext == "jpg" || ext == "jpeg") return "public.jpeg";
    return "public.data";
}

// A single-file /Ask has fewer than 48 objects and fits 16-bit object offsets.
class Plist {
public:
    explicit Plist(std::span<uint8_t> out) : out_(out) { bytes("bplist00"); }

    uint8_t string(std::string_view text) {
        const auto ref = object();
        size_t units = 0;
        bool ascii = true;
        for (auto rest = text; !rest.empty();) {
            const auto code = next_code_point(rest);
            if (!code || code == invalid_code_point) {
                failed_ = true;
                return ref;
            }
            units += code > 0xffff ? 2 : 1;
            ascii &= code < 128;
        }
        counted(ascii ? 0x50 : 0x60, units);
        if (ascii) {
            bytes(text);
        } else {
            while (!text.empty()) {
                uint32_t code = next_code_point(text);
                if (code > 0xffff) {
                    code -= 0x10000;
                    number(0xd800 + (code >> 10), 2);
                    code = 0xdc00 + (code & 0x3ff);
                }
                number(code, 2);
            }
        }
        return ref;
    }

    uint8_t integer(uint32_t value) {
        const auto ref = object();
        byte(0x12);
        number(value, 4);
        return ref;
    }

    uint8_t boolean_false() {
        const auto ref = object();
        byte(0x08);
        return ref;
    }

    uint8_t array(std::initializer_list<uint8_t> values) {
        const auto ref = object();
        counted(0xa0, values.size());
        for (auto value : values) byte(value);
        return ref;
    }

    uint8_t dict(std::initializer_list<std::pair<std::string_view, uint8_t>> fields) {
        const uint8_t first_key = count_;
        for (const auto& field : fields) string(field.first);
        const auto ref = object();
        counted(0xd0, fields.size());
        for (size_t i = 0; i < fields.size(); ++i) byte(static_cast<uint8_t>(first_key + i));
        for (const auto& field : fields) byte(field.second);
        return ref;
    }

    size_t finish(uint8_t root) {
        const size_t table = pos_;
        for (size_t i = 0; i < count_; ++i) number(offsets_[i], 2);
        number(0, 6);
        byte(2); // offset width
        byte(1); // object reference width
        number(count_, 8);
        number(root, 8);
        number(table, 8);
        return failed_ ? 0 : pos_;
    }

private:
    std::span<uint8_t> out_;
    std::array<uint16_t, 48> offsets_{};
    size_t pos_{};
    uint8_t count_{};
    bool failed_{};

    uint8_t object() {
        if (count_ == offsets_.size() || pos_ > UINT16_MAX) {
            failed_ = true;
            return 0;
        }
        offsets_[count_] = static_cast<uint16_t>(pos_);
        return count_++;
    }

    void byte(uint8_t value) {
        if (pos_ < out_.size()) out_[pos_++] = value;
        else failed_ = true;
    }

    void bytes(std::string_view text) {
        if (text.size() > out_.size() - pos_) {
            failed_ = true;
            return;
        }
        std::copy(text.begin(), text.end(), out_.begin() + pos_);
        pos_ += text.size();
    }

    void number(uint64_t value, unsigned width) {
        while (width) byte(static_cast<uint8_t>(value >> (8 * --width)));
    }

    void counted(uint8_t marker, size_t count) {
        if (count < 15) {
            byte(static_cast<uint8_t>(marker | count));
            return;
        }
        byte(marker | 15);
        const unsigned width = count > UINT8_MAX ? 2 : 1; // "./" can grow a 255-unit basename.
        byte(width == 2 ? 0x11 : 0x10);
        number(count, width);
    }
};

constexpr size_t odc_header_size = 76;
constexpr std::string_view trailer_name = "TRAILER!!!";

void octal(std::span<uint8_t> field, uint32_t value) {
    for (size_t i = field.size(); i; --i) {
        field[i - 1] = static_cast<uint8_t>('0' + (value & 7));
        value >>= 3;
    }
}

void odc_header(std::span<uint8_t> out, uint32_t mode, size_t namesize, uint32_t size) {
    std::fill_n(out.begin(), odc_header_size, '0');
    std::copy_n("070707", 6, out.begin());
    octal(out.subspan(18, 6), mode);
    octal(out.subspan(36, 6), 1); // c_nlink
    octal(out.subspan(59, 6), static_cast<uint32_t>(namesize));
    octal(out.subspan(65, 11), size);
}

}  // namespace

std::optional<Start> decode_start(std::span<const uint8_t> payload) {
    if (payload.size() < 18 || little_endian(payload.subspan(16, 2)) != payload.size() - 18) return {};
    const uint64_t size = little_endian(payload.subspan(8, 8));
    const std::string_view name(reinterpret_cast<const char*>(payload.data() + 18), payload.size() - 18);
    if (!size || size > max_file_size || !valid_basename(name)) return {};
    Start start{};
    std::copy_n(payload.begin(), 6, start.mac.begin());
    const auto port = static_cast<uint16_t>(little_endian(payload.subspan(6, 2)));
    start.port = port ? port : 8770;
    start.file_size = static_cast<uint32_t>(size);
    std::copy(name.begin(), name.end(), start.filename.begin());
    return start;
}

std::array<uint8_t, 16> credit(uint64_t allow_offset, uint64_t consumed_bytes) {
    std::array<uint8_t, 16> out;
    for (unsigned i = 0; i < 8; ++i) {
        out[i] = static_cast<uint8_t>(allow_offset >> (8 * i));
        out[8 + i] = static_cast<uint8_t>(consumed_bytes >> (8 * i));
    }
    return out;
}

size_t ask(const Start& start, std::string_view sender_name, std::string_view sender_id,
           std::string_view uuid, std::span<uint8_t> out) {
    const auto name = filename(start);
    if (!valid_file(start, name) || sender_name.empty() || sender_name.size() > 255 ||
        sender_id.size() != 12 || uuid.size() != 36) return 0;
    std::array<char, 257> path{'.', '/'};
    std::copy(name.begin(), name.end(), path.begin() + 2);

    Plist plist(out);
    const auto no = plist.boolean_false();
    const auto file = plist.dict({
        {"FileName", plist.string(name)}, {"FileType", plist.string(file_type(name))},
        {"FileSize", plist.integer(start.file_size)}, {"FileBomPath", plist.string({path.data(), name.size() + 2})},
        {"FileIsDirectory", no}, {"ConvertMediaFormats", no},
    });
    const auto root = plist.dict({
        {"TransferID", plist.dict({{"id", plist.string(uuid)}})},
        {"TransferType", plist.dict({{"files", plist.dict({})}})},
        {"SenderID", plist.string(sender_id)}, {"BundleID", plist.string("com.apple.finder")},
        {"SenderComputerName", plist.string(sender_name)}, {"SenderModelName", plist.string("MacBookPro18,3")},
        {"Items", plist.array({})}, {"Files", plist.array({file})}, {"ConvertMediaFormats", no},
    });
    return plist.finish(root);
}

size_t cpio_prefix(const Start& start, std::span<uint8_t> out) {
    const auto name = filename(start);
    const size_t namesize = name.size() + 3; // "./" and the NUL
    const size_t size = odc_header_size + namesize;
    if (!valid_file(start, name) || out.size() < size) return 0;
    odc_header(out, 0100644, namesize, start.file_size);
    out[odc_header_size] = '.';
    out[odc_header_size + 1] = '/';
    std::copy(name.begin(), name.end(), out.begin() + odc_header_size + 2);
    out[size - 1] = 0;
    return size;
}

size_t cpio_suffix(const Start& start, std::span<uint8_t> out) {
    const auto name = filename(start);
    if (!valid_file(start, name)) return 0;
    constexpr size_t trailer_size = odc_header_size + trailer_name.size() + 1;
    const size_t total = odc_header_size + name.size() + 3 + start.file_size + trailer_size;
    const size_t padding = (512 - total % 512) % 512;
    if (out.size() < trailer_size + padding) return 0;
    odc_header(out, 0, trailer_name.size() + 1, 0);
    std::copy(trailer_name.begin(), trailer_name.end(), out.begin() + odc_header_size);
    std::fill_n(out.begin() + trailer_size - 1, padding + 1, uint8_t{0});
    return trailer_size + padding;
}

size_t stored_chunk(std::span<const uint8_t> plain, std::span<uint8_t> out) {
    if (plain.empty() || plain.size() > 65536) return 0;
    const uint32_t size = static_cast<uint32_t>(plain.size());
    char hex[5]; // 65536 stored bytes plus the 4-byte DVZip length
    const auto end = std::to_chars(hex, hex + sizeof(hex), size + 4, 16).ptr;
    const size_t digits = end - hex;
    const size_t total = digits + 2 + 4 + size + 2;
    if (out.size() < total) return 0;
    std::memmove(out.data() + digits + 6, plain.data(), size);
    std::copy_n(hex, digits, out.begin());
    out[digits] = '\r';
    out[digits + 1] = '\n';
    out[digits + 2] = 0x80; // DVZip stored bit and 31-bit big-endian length
    out[digits + 3] = static_cast<uint8_t>(size >> 16);
    out[digits + 4] = static_cast<uint8_t>(size >> 8);
    out[digits + 5] = static_cast<uint8_t>(size);
    out[total - 2] = '\r';
    out[total - 1] = '\n';
    return total;
}

}  // namespace bridge::send_wire
