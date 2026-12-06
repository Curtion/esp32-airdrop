#include "http.hpp"
#include "bplist.hpp"

#include <algorithm>
#ifdef NDEBUG
#undef NDEBUG
#endif
#include <cassert>
#include <cstring>
#include <string>
#include <vector>

namespace {

struct Stream {
    std::string wire;
    size_t fragment;
    size_t offset{};
    size_t timeout_at{std::string::npos};

    int read(std::span<uint8_t> out) {
        if (offset == timeout_at) {
            timeout_at = std::string::npos;
            return -123;
        }
        const size_t count = std::min({out.size(), wire.size() - offset, fragment});
        std::memcpy(out.data(), wire.data() + offset, count);
        offset += count;
        return static_cast<int>(count);
    }
};

bool append(void* context, std::span<const uint8_t> bytes) {
    static_cast<std::string*>(context)->append(reinterpret_cast<const char*>(bytes.data()), bytes.size());
    return true;
}

void stream_content_length_stops_before_the_next_request() {
    using namespace bridge::http;
    for (size_t fragment : {1, 1024}) {
        const std::string body(5003, 'a');
        Stream stream{"POST /Upload HTTP/1.1\r\nContent-Length: 5003\r\n\r\n" + body +
                      "POST /Discover HTTP/1.1\r\n\r\n", fragment};
        Reader reader(stream);
        Request request;
        std::string archive;
        assert(reader.request(request) && request.route == Route::upload);
        assert(reader.stream_body(request, 5003, append, &archive));
        assert(archive == body);
        assert(reader.request(request) && request.route == Route::discover);
    }
}

void stream_chunked_upload_accepts_long_sequences_and_preserves_pipeline() {
    using namespace bridge::http;
    Stream stream{"POST /Upload HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n", 17};
    for (int i = 0; i < 4096; ++i) stream.wire += "1;v=1\r\na\r\n";
    stream.wire += "2\r\nbc\r\n0\r\nX-Done: yes\r\n\r\nPOST /Ask HTTP/1.1\r\n\r\n";
    Reader reader(stream);
    Request request;
    std::string archive;
    assert(reader.request(request) && request.chunked);
    assert(reader.stream_body(request, 4098, append, &archive));
    assert(archive == std::string(4096, 'a') + "bc");
    assert(reader.request(request) && request.route == Route::ask);
}

void stream_stops_before_delivering_oversized_or_cancelled_data() {
    using namespace bridge::http;
    for (std::string wire : {"Content-Length: 1073741825\r\n\r\na",
                             "Transfer-Encoding: chunked\r\n\r\n40000001\r\na"}) {
        Stream stream{"POST /Upload HTTP/1.1\r\n" + wire, 1};
        Reader reader(stream);
        Request request;
        std::string archive;
        assert(reader.request(request));
        assert(!reader.stream_body(request, 1ull << 30, append, &archive));
        assert(archive.empty());
    }
    const std::string chunks = "POST /Upload HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n"
                               "3\r\none\r\n3\r\ntwo\r\n0\r\n\r\n";
    Stream limited{chunks, 1};
    Reader bounded(limited);
    Request request;
    std::string archive;
    assert(bounded.request(request));
    assert(!bounded.stream_body(request, 5, append, &archive) && archive == "one");

    Stream cancelled{chunks, 1};
    Reader interrupted(cancelled);
    assert(interrupted.request(request));
    assert(!interrupted.stream_body(request, 6, [](void*, std::span<const uint8_t>) { return false; }, nullptr));
    assert(cancelled.offset < chunks.find("two"));
}

void retrying_a_timed_out_read_keeps_partial_chunk_lines_data_and_trailers() {
    using namespace bridge::http;
    const std::string header = "POST /Upload HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n";
    const std::string chunks = "3;a=1\r\nabc\r\n2\r\nde\r\n0\r\nX-Final: 1\r\n\r\n";
    for (size_t pause = 0; pause < chunks.size(); ++pause) {
        Stream stream{header + chunks, 1, 0, header.size() + pause};
        Reader reader(stream);
        Request request;
        std::string archive;
        assert(reader.request(request));
        assert(reader.stream_body(request, 5, append, &archive,
                                  [](void*, int error) { return error == -123; }));
        assert(archive == "abcde");
    }
}

void only_an_absent_next_chunk_can_finish_a_verified_archive() {
    using namespace bridge::http;
    const std::string header = "POST /Upload HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n";
    const std::string chunks = "3\r\nabc\r\n2\r\nde\r\n0\r\nX-Final: 1\r\n\r\n";
    for (size_t pause = 0; pause < chunks.size(); ++pause) {
        Stream stream{header + chunks, 1, 0, header.size() + pause};
        Reader reader(stream);
        Request request;
        std::string archive;
        assert(reader.request(request));
        const auto outcome = reader.stream_upload(request, 5, append, &archive, [](void*, int error) {
            assert(error == -123);
            return ChunkDecision::verified;
        });
        if (pause == 8 || pause == 15) {
            assert(outcome == BodyResult::verified && archive == (pause == 8 ? "abc" : "abcde"));
        } else {
            assert(outcome == BodyResult::failed);
        }
    }
}

void an_incomplete_probe_resumes_with_the_same_archive_and_http_reader() {
    using namespace bridge::http;
    const std::string first = "POST /Upload HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n";
    Stream stream{first + "2\r\nde\r\n0\r\n\r\nPOST /Discover HTTP/1.1\r\n\r\n", 1, 0, first.size()};
    Reader reader(stream);
    Request request;
    std::string archive;
    assert(reader.request(request));
    const auto result = reader.stream_upload(request, 5, append, &archive, [](void* context, int) {
        assert(*static_cast<std::string*>(context) == "abc");
        return ChunkDecision::resume;
    });
    assert(result == BodyResult::complete && archive == "abcde");
    assert(reader.request(request) && request.route == Route::discover);
}

void content_length_timeout_and_eof_between_chunks_never_probe() {
    using namespace bridge::http;
    const auto unexpected = [](void*, int) { assert(false); return ChunkDecision::verified; };
    std::string archive;
    Stream fixed{"ab", 1, 0, 1};
    Reader first(fixed);
    Entity known;
    known.has_length = true;
    known.length = 2;
    assert(first.stream_upload(known, 2, append, &archive, unexpected) == BodyResult::failed);
    assert(archive == "a");

    archive.clear();
    Stream ended{"1\r\nz\r\n", 1};
    Reader second(ended);
    Entity chunked;
    chunked.chunked = true;
    assert(second.stream_upload(chunked, 1, append, &archive, unexpected) == BodyResult::failed);
    assert(archive == "z");
}

// Generated by Python plistlib from Files=[{FileName:"i.txt", FileSize:123},
// {FileName:"雪", FileSize:200000}].
const std::vector<uint8_t> two_files{
    0x62,0x70,0x6c,0x69,0x73,0x74,0x30,0x30,0xd1,0x01,0x02,0x55,0x46,0x69,0x6c,0x65,
    0x73,0xa2,0x03,0x08,0xd2,0x04,0x05,0x06,0x07,0x58,0x46,0x69,0x6c,0x65,0x4e,0x61,
    0x6d,0x65,0x58,0x46,0x69,0x6c,0x65,0x53,0x69,0x7a,0x65,0x55,0x69,0x2e,0x74,0x78,
    0x74,0x10,0x7b,0xd2,0x04,0x05,0x09,0x0a,0x61,0x96,0xea,0x12,0x00,0x03,0x0d,0x40,
    0x08,0x0b,0x11,0x14,0x19,0x22,0x2b,0x31,0x33,0x38,0x3b,0x00,0x00,0x00,0x00,0x00,
    0x00,0x01,0x01,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x0b,0x00,0x00,0x00,0x00,0x00,
    0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x40
};

void ask_extracts_file_count_and_total_uncompressed_bytes() {
    const auto estimate = bridge::bplist::read_ask(two_files);
    assert(estimate.expected_files == 2 && estimate.expected_size == 200123);
    // Remap IDs 7 and 10 and their references while keeping the object data in place.
    auto unordered = two_files;
    std::swap(unordered[64 + 7], unordered[64 + 10]);
    std::swap(unordered[24], unordered[55]);
    const auto remapped = bridge::bplist::read_ask(unordered);
    assert(remapped.expected_files == 2 && remapped.expected_size == 200123);
}

void ask_discards_the_whole_estimate_when_metadata_is_unknown() {
    auto unknown = [](const std::vector<uint8_t>& bytes) {
        const auto estimate = bridge::bplist::read_ask(bytes);
        assert(estimate.expected_files == 0 && estimate.expected_size == 0);
    };
    auto invalid = two_files;
    invalid[53] = 4;  // second file has no FileSize key
    unknown(invalid);
    invalid = two_files;
    invalid[59] = 0x13;  // claims eight integer bytes, only four fit
    unknown(invalid);
    invalid = two_files;
    invalid[73] = 0xff;  // out-of-range offset for the second FileName value
    unknown(invalid);
    invalid = two_files;
    invalid[19] = 0xff;  // Files references a missing object
    unknown(invalid);
    invalid = two_files;
    invalid.back() = 0xff;  // table beyond trailer
    unknown(invalid);
    invalid = two_files;
    invalid.insert(invalid.begin() + 75, 65536 - invalid.size() + 1, 0);
    unknown(invalid);
    // Python plistlib, FileSize list [INT64_MAX, INT64_MAX, 2].
    unknown({
        0x62,0x70,0x6c,0x69,0x73,0x74,0x30,0x30,0xd1,0x01,0x02,0x55,0x46,0x69,0x6c,0x65,
        0x73,0xa3,0x03,0x06,0x07,0xd1,0x04,0x05,0x58,0x46,0x69,0x6c,0x65,0x53,0x69,0x7a,
        0x65,0x13,0x7f,0xff,0xff,0xff,0xff,0xff,0xff,0xff,0xd1,0x04,0x05,0xd1,0x04,0x08,
        0x10,0x02,0x08,0x0b,0x11,0x15,0x18,0x21,0x2a,0x2d,0x30,0x00,0x00,0x00,0x00,0x00,
        0x00,0x01,0x01,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x09,0x00,0x00,0x00,0x00,0x00,
        0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x32
    });
}

}  // namespace

int main() {
    stream_content_length_stops_before_the_next_request();
    stream_chunked_upload_accepts_long_sequences_and_preserves_pipeline();
    stream_stops_before_delivering_oversized_or_cancelled_data();
    retrying_a_timed_out_read_keeps_partial_chunk_lines_data_and_trailers();
    only_an_absent_next_chunk_can_finish_a_verified_archive();
    an_incomplete_probe_resumes_with_the_same_archive_and_http_reader();
    content_length_timeout_and_eof_between_chunks_never_probe();
    ask_extracts_file_count_and_total_uncompressed_bytes();
    ask_discards_the_whole_estimate_when_metadata_is_unknown();
}
