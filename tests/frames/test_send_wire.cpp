#include "send_wire.hpp"

#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <string>
#include <vector>

using namespace bridge::send_wire;

namespace {

std::vector<uint8_t> request(std::string_view name) {
    std::vector<uint8_t> payload{1,2,3,4,5,6, 0,0, 1,0,0,0x40,0,0,0,0,
                                 static_cast<uint8_t>(name.size()), static_cast<uint8_t>(name.size() >> 8)};
    payload.insert(payload.end(), name.begin(), name.end());
    return payload;
}

void start_fields_and_boundaries() {
    auto payload = request("中文 🐕.txt");
    assert(!decode_start(payload)); // 1 GiB + 1
    payload[8] = 0;
    const auto maximum = decode_start(payload);
    assert(maximum && maximum->file_size == (1u << 30));
    assert(maximum->port == 8770 && maximum->mac == (std::array<uint8_t,6>{1,2,3,4,5,6}));
    assert(std::strcmp(maximum->filename.data(), "中文 🐕.txt") == 0);
    payload[11] = 0;
    assert(!decode_start(payload));
    payload[8] = 1;
    payload[6] = 0x34;
    payload[7] = 0x12;
    assert(decode_start(payload)->port == 0x1234);
    payload[12] = 1; // Do not truncate the 64-bit size before checking it.
    assert(!decode_start(payload));
    payload[12] = 0;
    payload.push_back('x');
    assert(!decode_start(payload));
    payload.resize(17);
    assert(!decode_start(payload));

    for (const std::string name : {"", ".", "..", "a/b", "a\\b", "\xc0\xaf", "\xe0\x9f\x80",
                                   "\xed\xa0\x80", "\xf4\x90\x80\x80", "\x80", "\xf0\x9f", "\xe2x\xa1"}) {
        auto invalid = request(name);
        invalid[11] = 0;
        assert(!decode_start(invalid));
    }
    for (const auto& name : {std::string("a\0b", 3), std::string(256, 'a')}) {
        auto invalid = request(name);
        invalid[11] = 0;
        assert(!decode_start(invalid));
    }
    auto longest = request(std::string(255, 'a'));
    longest[11] = 0;
    assert(std::strlen(decode_start(longest)->filename.data()) == 255);
}

constexpr auto uuid = "a61fcec2-6f38-4a8f-be57-600101000008";

void write_ask(const std::filesystem::path& path, std::string_view name) {
    auto payload = request(name);
    payload[11] = 0;
    auto start = decode_start(payload);
    assert(start);
    std::array<uint8_t, 2048> out;
    const size_t size = ask(*start, "桥接器 🐕", "123456abcdef", uuid, out);
    assert(size);
    std::ofstream file(path, std::ios::binary);
    file.write(reinterpret_cast<const char*>(out.data()), size);
    assert(file.good());
    assert(!ask(*start, "桥接器 🐕", "123456abcdef", uuid, std::span(out).first(size - 1)));
}

void write_upload(const std::filesystem::path& path) {
    auto payload = request("中文 🐕.TXT");
    payload[8] = 3;
    payload[10] = 1;
    payload[11] = 0;
    auto start = decode_start(payload);
    assert(start && start->file_size == 65539);
    std::array<uint8_t, 65536> plain;
    std::array<uint8_t, 65552> wire;
    std::ofstream file(path, std::ios::binary);
    auto chunk = [&](size_t count) {
        const auto size = stored_chunk(std::span(plain).first(count), wire);
        assert(size);
        file.write(reinterpret_cast<const char*>(wire.data()), size);
    };
    chunk(cpio_prefix(*start, plain));
    for (size_t i = 0; i < plain.size(); ++i) plain[i] = static_cast<uint8_t>(i);
    chunk(plain.size());
    chunk(3);
    chunk(cpio_suffix(*start, plain));
    file.write("0\r\n\r\n", 5);
    assert(file.good());

    const std::array<uint8_t, 1> byte{0xff};
    std::array<uint8_t, 10> small{};
    assert(stored_chunk(byte, small) == small.size());
    assert((small == std::array<uint8_t,10>{'5','\r','\n',0x80,0,0,1,0xff,'\r','\n'}));
    assert(!stored_chunk(byte, std::span(small).first(9)) && !stored_chunk({}, small));
    assert(!cpio_prefix(*start, small) && !cpio_suffix(*start, small));
}

}  // namespace

int main(int argc, char** argv) {
    start_fields_and_boundaries();
    assert((credit(0x0102030405060708, 0x1020) == std::array<uint8_t,16>{
        8,7,6,5,4,3,2,1, 0x20,0x10,0,0,0,0,0,0}));
    if (argc == 2) {
        const std::filesystem::path dir(argv[1]);
        write_ask(dir / "unicode.plist", "中文 🐕.TXT");
        write_ask(dir / "longest.plist", std::string(255, 'a'));
        write_upload(dir / "upload.http");
    }
}
