# 公开无线流水线、独占直驱高速 USB 与全固件现代 C++ 重构

**桥接器**固件全部采用无异常、无 RTTI、固定缓冲零隐式堆分配的现代 C++ 干净重构（旧仓库 `esp32-awdl` 仅作协议常量与无线时序参考）。无线数据面彻底放弃依赖特定 ESP-IDF 二进制库哈希的私有未关联 A-MPDU/BA 聚合，坚持使用公开 Wi-Fi API 搭配 4 帧在途流水线与空闲时隙填充（`force-master` 保留为默认关闭的 Kconfig 开关）；USB 侧直接独占操作 EP1 FIFO 实现高速中断驱动，不再通过链接器 `--wrap` 劫持 ESP-IDF 控制台驱动；TLS 加密侧保留独立可开关的硬件 AES-GCM 查表加速，并按需通过极简 VHCI 控制器执行 BLE 匿名唤醒。

## Considered Options

- **移植旧仓库 `awdl_private_burst.c` 私有未关联聚合以追求更高无线峰值**：虽在特定实验室环境下可将 TCP 吞吐提升至约 500–700 KiB/s，但强绑定 ESP-IDF 闭源 `libnet80211.a`/`libpp.a` 精确哈希，升级 SDK 即失效，且旧实机记录存在未解决的 prime 挂起问题。
- **使用 ESP-IDF 默认 `usb_serial_jtag` 驱动，或延续旧版 `-Wl,--wrap=usb_serial_jtag_*` 劫持**：默认驱动逐字节轮询吞吐受限；而按 ADR-0001 将主/次控制台完全隔离到 UART0 后，**桥接器**已独占 USB Serial/JTAG 外设，无需再用链接器劫持绕过 VFS。
- **直接复用旧仓库 C 源码并与新 C++ 模块混编**：旧仓库核心无线文件包含数十处 ESP32-S3 与私有聚合条件编译，且缺乏 RAII 资源托管（曾导致 TLS 探测资源泄漏）；统一为纯 C5 现代 C++ 重构可消除历史宏包袱与语言边界割裂。

## Consequences

- 无线吞吐以稳定性和 ESP-IDF 版本可升级性为优先（公开 API 4 帧在途 + 96 KiB lwIP 窗口），不再依赖私密 Wi-Fi 符号或二进制补丁。
- 编译配置必须保持 `CONFIG_ESP_CONSOLE_UART_DEFAULT=y` 与 `CONFIG_ESP_CONSOLE_SECONDARY_NONE=y`，确保 USB Serial/JTAG 外设仅由固件自研直驱模块接管。
- 硬件 AES-GCM 加速保持为独立、可经 Kconfig 一键关闭的模块（仅在启用时对 3 个 `esp_aes_*` 入口做 `--wrap`），不侵入核心协议逻辑。
