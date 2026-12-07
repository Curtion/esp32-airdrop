set(bridge_main "${CMAKE_CURRENT_LIST_DIR}/../../../main")
idf_component_register(
    SRCS "runner.cpp" "test_protocol.cpp" "test_aes.cpp"
         "${bridge_main}/fast_memcpy.cpp"
         "${bridge_main}/frame.cpp" "${bridge_main}/usb_transport.cpp"
         "${bridge_main}/receive_protocol.cpp"
         "${bridge_main}/awdl_schedule.cpp" "${bridge_main}/mdns_wire.cpp"
         "${bridge_main}/peer_directory.cpp" "${bridge_main}/bplist.cpp" "${bridge_main}/send_wire.cpp"
    INCLUDE_DIRS "." "${bridge_main}"
    # The C5 clock tree keeps the USB Serial/JTAG source clock on through this component's Kconfig.
    PRIV_REQUIRES unity esp_driver_usb_serial_jtag esp_hal_usb esp_hw_support esp_timer esp_psram mbedtls
)
target_compile_features(${COMPONENT_LIB} PUBLIC cxx_std_20)
include("${bridge_main}/aes_accel.cmake")
bridge_enable_aes_accel(${COMPONENT_LIB})
set_source_files_properties("${bridge_main}/fast_memcpy.cpp" PROPERTIES COMPILE_OPTIONS "-O3")
target_link_options(${COMPONENT_LIB} INTERFACE
    "LINKER:--require-defined=__wrap_memcpy"
    "LINKER:--wrap=memcpy"
    "LINKER:--wrap=unity_putc")
