cmake_minimum_required(VERSION 3.22)
project(bridge_frame_tests LANGUAGES CXX)
enable_testing()
if(MSVC)
    add_compile_options(/utf-8)
endif()

add_executable(frame_tests test_frames.cpp ../../main/frame.cpp)
target_include_directories(frame_tests PRIVATE ../../main)
target_compile_features(frame_tests PRIVATE cxx_std_20)
add_test(NAME usb_frame_contract COMMAND frame_tests)

add_executable(awdl_wire_tests test_awdl_wire.cpp ../../main/awdl_wire.cpp)
target_include_directories(awdl_wire_tests PRIVATE ../../main)
target_compile_features(awdl_wire_tests PRIVATE cxx_std_20)
add_test(NAME awdl_wire_contract COMMAND awdl_wire_tests)

add_executable(awdl_schedule_tests test_awdl_schedule.cpp ../../main/awdl_schedule.cpp)
target_include_directories(awdl_schedule_tests PRIVATE ../../main)
target_compile_features(awdl_schedule_tests PRIVATE cxx_std_20)
add_test(NAME awdl_owl_schedule COMMAND awdl_schedule_tests)

add_executable(mdns_wire_tests test_mdns_wire.cpp ../../main/mdns_wire.cpp)
target_include_directories(mdns_wire_tests PRIVATE ../../main)
target_compile_features(mdns_wire_tests PRIVATE cxx_std_20)
add_test(NAME mdns_wire_contract COMMAND mdns_wire_tests)

add_executable(peer_directory_tests test_peer_directory.cpp ../../main/peer_directory.cpp ../../main/mdns_wire.cpp)
target_include_directories(peer_directory_tests PRIVATE ../../main)
target_compile_features(peer_directory_tests PRIVATE cxx_std_20)
add_test(NAME discovery_directory_contract COMMAND peer_directory_tests)

add_executable(discover_wire_tests test_discover_wire.cpp ../../main/http.cpp ../../main/bplist.cpp)
target_include_directories(discover_wire_tests PRIVATE ../../main)
target_compile_features(discover_wire_tests PRIVATE cxx_std_20)
add_test(NAME discover_http_plist_contract COMMAND discover_wire_tests)

add_executable(receive_protocol_tests test_receive_protocol.cpp ../../main/receive_protocol.cpp ../../main/frame.cpp)
target_include_directories(receive_protocol_tests PRIVATE ../../main)
target_compile_features(receive_protocol_tests PRIVATE cxx_std_20)
add_test(NAME receive_usb_contract COMMAND receive_protocol_tests)

add_executable(receive_wire_tests test_receive_wire.cpp ../../main/http.cpp ../../main/bplist.cpp)
target_include_directories(receive_wire_tests PRIVATE ../../main)
target_compile_features(receive_wire_tests PRIVATE cxx_std_20)
add_test(NAME receive_http_plist_contract COMMAND receive_wire_tests)

find_package(Python3 REQUIRED COMPONENTS Interpreter)
add_executable(send_wire_tests test_send_wire.cpp ../../main/send_wire.cpp)
target_include_directories(send_wire_tests PRIVATE ../../main)
target_compile_features(send_wire_tests PRIVATE cxx_std_20)
add_test(NAME send_wire_contract COMMAND "${Python3_EXECUTABLE}"
         "${CMAKE_CURRENT_SOURCE_DIR}/check_send_wire.py" $<TARGET_FILE:send_wire_tests>)
