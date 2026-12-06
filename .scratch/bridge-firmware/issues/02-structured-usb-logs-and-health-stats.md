# 02: 结构化 USB 业务日志上报与健康诊断快照

**What to build:** 在**桥接器**内落地单入口结构化业务日志机制与健康遥测快照：业务代码通过统一日志宏同时向 UART0 输出原始日志并按当前级别非阻塞投入有界 USB 日志队列上报 `LOG` 帧（默认 `WARN`，队列满时仅递增 `log_dropped` 绝不阻塞），支持**上位机**经 `SET_LOG_LEVEL` 动态切级并经 `GET_STATS` 拉取实时堆水位、PSRAM、芯片温度与错误计数 `STATS` 快照；同步扩展 Python 交互 CLI 的实时日志订阅、动态切级与健康查询，并完成实机回归。

**Blocked by:** 01: USB 二进制帧骨架、会话保活与最小 Python 探测脚手架

**Status:** resolved

- [x] 业务模块统一通过单入口日志宏记录日志，UART0 持续输出原始日志，而 USB 侧仅以纯 UTF-8 结构化 `LOG` 帧（含 `level`、`module`、`uptime_ms`、无 ANSI 转义与末尾换行）上报，且默认级别 `WARN` 下空闲运行与保活期间零周期刷屏
- [x] 活动**会话**下发 `SET_LOG_LEVEL`（`OFF`/`ERROR`/`WARN`/`INFO`/`DEBUG`）返回 `CMD_ACK(OK)` 并立即生效，非法级别返回 `CMD_ACK(INVALID_ARG)`，无**会话**返回 `CMD_ACK(NO_SESSION)`
- [x] 短时突发大量 `DEBUG` 日志超过有界队列容量时，**桥接器**不阻塞、不崩溃且 `STATS.log_dropped` 准确递增
- [x] `GET_STATS` 返回完整 40 字节 `STATS` 帧，准确反映 `uptime_ms`、`free_internal_heap`、`min_internal_heap`、`free_psram`（非零且已启用 QUAD PSRAM）、有效 `die_temp_c_x10`（或不可用时 `-32768`）、`log_dropped` 及坏帧注入后的 `usb_crc_errors` 增量
- [x] Python 交互 CLI 与实机回归脚本可按需调级观察结构化 `LOG` 帧、拉取并格式化展示 `STATS` 快照，并验证坏 CRC 注入后 `usb_crc_errors` 计数精确增加

## Comments

- 2026-12-05，在 COM9（ESP32-C5，序列号 `10:BD:A3:DC:62:FC`）上先用 01 的镜像验证协议基线。`SET_LOG_LEVEL(DEBUG)` 与 `GET_STATS` 均返回 `CMD_ACK(UNKNOWN_TYPE)`。
- ESP-IDF 6.1 编译通过。应用镜像大小为 `0x2b0c0`，生成配置启用了 QUAD PSRAM、UART0 主控制台并关闭次控制台。本机通过 C++ 帧协议 CTest 和 ESP-IDF Python 环境的 11 项上位机测试。
- 该镜像烧录到 COM9 后两套回归均通过。会话回归捕获 READY、完成保活及失活超时验证。诊断回归在空闲会话和 5 秒心跳期间观察到默认 WARN 静默，逐级验证 OFF 至 DEBUG 的过滤、非法参数和无会话拒绝。五次单帧 CRC 注入使计数恰好增加 5。
- 40 字节 STATS 实测内部堆 315419 字节、历史低水位 283388 字节、PSRAM 空闲 8386028 字节、芯片温度 51.1°C。GOODBYE 后可独立拉取快照，随后只读探测仍显示无会话。
- 首轮 256 个突发 PING 全部按编号和载荷收到 PONG，实收 169 条 DEBUG，丢弃计数增加 87；复测为 170 条与 86 条。将两条旧会话 DEBUG 心跳与新会话 OPEN(OFF) 拼在一个 60 字节写入中，新 HELLO_ACK 后收到初始 PEER_LIST，继续 PING 正常且没有旧日志。原生 USB 会话期间帧外字节增量为 0。
- 实机交互 CLI 完成 `log DEBUG`、`ping`、`stats`、`quit`，在等待输入时收到实时 USB DEBUG 日志。UART0 输出通过 ESP-IDF 配置和业务宏核对，本次未接入独立 UART0 采集器。
