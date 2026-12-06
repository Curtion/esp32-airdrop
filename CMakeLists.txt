cmake_minimum_required(VERSION 3.22)

include($ENV{IDF_PATH}/tools/cmake/project.cmake)
if(NOT IDF_TARGET STREQUAL "esp32c5")
    message(FATAL_ERROR "The AirDrop bridge requires an ESP32-C5")
endif()
idf_build_set_property(MINIMAL_BUILD ON)
project(esp32-airdrop)
