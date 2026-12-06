idf_build_get_property(asset_python PYTHON)
idf_build_get_property(asset_config SDKCONFIG_JSON)
set(asset_dir "${CMAKE_CURRENT_BINARY_DIR}/bridge_airdrop_assets")
set(asset_files "${asset_dir}/bridge_certificate.der"
               "${asset_dir}/bridge_private_key.der"
               "${asset_dir}/bridge_answer.bplist"
               "${asset_dir}/bridge_discover_request.bplist")

add_custom_command(
    OUTPUT ${asset_files}
    COMMAND "${CMAKE_COMMAND}" "-DBRIDGE_ASSETS_DIR=${asset_dir}"
            "-DPYTHON=${asset_python}" "-DSDKCONFIG_JSON=${asset_config}"
            -P "${CMAKE_CURRENT_LIST_DIR}/generate_assets.cmake"
    DEPENDS "${CMAKE_CURRENT_LIST_DIR}/generate_assets.cmake"
            "${CMAKE_CURRENT_LIST_DIR}/generate_assets.py" "${asset_config}"
    VERBATIM
)
target_sources(${COMPONENT_LIB} PRIVATE "${CMAKE_CURRENT_LIST_DIR}/identity.cpp")
foreach(asset_file IN LISTS asset_files)
    target_add_binary_data(${COMPONENT_LIB} "${asset_file}" BINARY)
endforeach()
