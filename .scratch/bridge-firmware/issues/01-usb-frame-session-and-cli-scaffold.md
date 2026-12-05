# 01: USB 二进制帧骨架、会话保活与最小 Python 探测脚手架

**What to build:** 建立纯 ESP32-C5 现代 C++（禁用异常与 RTTI、零隐式堆分配）构建基线、无 FATFS 精简分区表及 UART0 主/次控制台隔离，实现独占直驱高速 USB 传输、v1 二进制帧封装与 1 字节游标坏帧重同步恢复，以及唯一活动**会话**生命周期（上电 `READY`、多串口并行 `HELLO(PROBE)`、`HELLO(OPEN)` 接管清理、`GOODBYE`、`PING`/`PONG` 与 15 秒失活超时）；同时在仓库内落地运行于 ESP-IDF 内置 Python 环境的轻量 v1 协议库、独立心跳线程、最小交互 CLI 与实机边界回归脚本，使真实 ESP32-C5 上电插口后即可端到端跑通探测、建连、保活与异常恢复闭环。

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] 固件仅面向 ESP32-C5、全部以禁用异常与 RTTI 的现代 C++ 构建并通过 ESP-IDF 6.1 编译，精简分区表不含 FATFS，原生 USB Serial/JTAG 无任何 `ESP_LOG`、启动文本或 panic 裸输出（全部隔离至 UART0），且不依赖链接器劫持 ESP-IDF USB 驱动
- [ ] **桥接器**上电就绪后通过 USB 发出合法 `READY` 帧（`proto_ver=1` 与真实复位原因）；协议解析器能跳过魔数前的 ROM 上电噪声并保持串口不断连
- [ ] Python 脚手架保持 `DTR=false, RTS=false` 并行探测串口时，`HELLO(PROBE)` 返回包含版本、会话标志、`max_payload=4096`、`max_file_size=1 GiB`、AWDL MAC、固件版本与显示名的 `HELLO_ACK`，且不改动现有**会话**状态；协议版本不匹配时返回 `CMD_ACK(UNSUPPORTED_VERSION)`
- [ ] `HELLO(OPEN)` 可建立或接管唯一活动**会话**、重置任何残留状态、返回 `HELLO_ACK(session_active=1)` 并立即推送一份初始 `PEER_LIST`；后续 `PING` 每 5 秒由独立线程发送并收到原样回显时间戳的 `PONG`
- [ ] 发送 `GOODBYE` 或故意停止心跳超过 15 秒后，**桥接器**自动关闭**会话**，再次发送 `PING` 立刻返回 `CMD_ACK(NO_SESSION)`
- [ ] 向真实**桥接器**注入前置垃圾字节、超长 `length` 帧头与损坏 IEEE CRC-32 帧时，**桥接器**按 1 字节游标重同步恢复且不断连，后续合法 `PING`/`HELLO` 持续正常应答
