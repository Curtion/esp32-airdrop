function(bridge_enable_aes_accel target)
    set(source "${CMAKE_CURRENT_FUNCTION_LIST_DIR}/aes_accel.cpp")
    target_sources(${target} PRIVATE "${source}")
    # The byte-at-a-time GHASH multiply is in the TLS record hot path.
    set_source_files_properties("${source}" PROPERTIES COMPILE_OPTIONS "-O2")
    # Extract the wrapper object from libmain before the linker sees the PSA driver.
    target_link_options(${target} INTERFACE
        "LINKER:--require-defined=__wrap_esp_aes_gcm_crypt_and_tag"
        "LINKER:--wrap=esp_aes_gcm_crypt_and_tag"
        "LINKER:--wrap=esp_aes_gcm_auth_decrypt"
        "LINKER:--wrap=esp_aes_crypt_cbc")
endfunction()
