cmake_minimum_required(VERSION 3.22)

set(IDF_TARGET esp32c5)
include($ENV{IDF_PATH}/tools/cmake/project.cmake)
idf_build_set_property(MINIMAL_BUILD ON)
project(bridge_unity)
