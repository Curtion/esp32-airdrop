#include "name_store.hpp"

#include "business_log.hpp"
#include "nvs.h"

namespace bridge::discovery {
namespace {
constexpr char name_space[] = "airdrop_names";
constexpr char key[] = "v1";

bool write(void*, const NameImage& image) {
    nvs_handle_t handle;
    auto err = nvs_open(name_space, NVS_READWRITE, &handle);
    if (err == ESP_OK) {
        err = nvs_set_blob(handle, key, image.data(), sizeof(image));
        if (err == ESP_OK) err = nvs_commit(handle);
        nvs_close(handle);
    }
    if (err != ESP_OK) AD_LOGW(LogModule::mdns, "Saving Apple device names: %s", esp_err_to_name(err));
    return err == ESP_OK;
}
}

void restore_names(Directory& directory) {
    nvs_handle_t handle;
    auto err = nvs_open(name_space, NVS_READONLY, &handle);
    if (err == ESP_OK) {
        NameImage image;
        size_t size = sizeof(image);
        err = nvs_get_blob(handle, key, image.data(), &size);
        nvs_close(handle);
        if (err == ESP_OK && size == sizeof(image)) directory.restore(image);
    }
    if (err != ESP_OK && err != ESP_ERR_NVS_NOT_FOUND)
        AD_LOGW(LogModule::mdns, "Loading Apple device names: %s", esp_err_to_name(err));
}

void flush_names(Directory& directory, uint64_t now) {
    directory.persist(now, write, nullptr);
}

}  // namespace bridge::discovery
