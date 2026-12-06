file(MAKE_DIRECTORY "${BRIDGE_ASSETS_DIR}")
file(LOCK "${BRIDGE_ASSETS_DIR}/generation.lock" GUARD PROCESS TIMEOUT 60)
execute_process(COMMAND "${PYTHON}" "${CMAKE_CURRENT_LIST_DIR}/generate_assets.py"
                "${BRIDGE_ASSETS_DIR}" "${SDKCONFIG_JSON}"
                COMMAND_ERROR_IS_FATAL ANY)
