idf_component_register(
    SRCS "identity.cpp" "aes_accel.cpp" "main.cpp" "frame.cpp" "session.cpp" "usb_transport.cpp" "business_log.cpp" "health.cpp"
         "receive.cpp" "receive_protocol.cpp" "send.cpp" "send_client.cpp" "send_wire.cpp" "ble_wake.cpp"
         "awdl_wire.cpp" "awdl_schedule.cpp" "awdl_net.cpp" "awdl_radio.cpp"
         "tls.cpp" "http.cpp" "http_io.cpp" "airdrop_server.cpp" "mdns.cpp" "mdns_wire.cpp"
         "bplist.cpp" "discover_client.cpp" "discovery.cpp" "peer_directory.cpp" "name_store.cpp"
    INCLUDE_DIRS "."
    PRIV_REQUIRES bt esp_driver_tsens esp_event esp_hal_usb esp_hw_support esp_netif esp_psram esp_timer esp_wifi lwip mbedtls nvs_flash
)
include(${CMAKE_CURRENT_LIST_DIR}/identity.cmake)
if(CONFIG_BRIDGE_AES_GCM_ACCEL)
    include(${CMAKE_CURRENT_LIST_DIR}/aes_accel.cmake)
    bridge_enable_aes_accel(${COMPONENT_LIB})
endif()
target_compile_features(${COMPONENT_LIB} PUBLIC cxx_std_20)
target_compile_options(${COMPONENT_LIB} PRIVATE -fno-exceptions -fno-rtti)
