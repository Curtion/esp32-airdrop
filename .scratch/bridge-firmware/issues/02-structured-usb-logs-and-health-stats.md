# 02: 结构化 USB 业务日志上报与健康诊断快照

**What to build:** 在**桥接器**内落地单入口结构化业务日志机制与健康遥测快照：业务代码通过统一日志宏同时向 UART0 输出原始日志并按当前级别非阻塞投入有界 USB 日志队列上报 `LOG` 帧（默认 `WARN`，队列满时仅递增 `log_dropped` 绝不阻塞），支持**上位机**经 `SET_LOG_LEVEL` 动态切级并经 `GET_STATS` 拉取实时堆水位、PSRAM、芯片温度与错误计数 `STATS` 快照；同步扩展 Python 交互 CLI 的实时日志订阅、动态切级与健康查询，并完成实机回归。

**Blocked by:** 01: USB 二进制帧骨架、会话保活与最小 Python 探测脚手架

**Status:** ready-for-agent

- [ ] 业务模块统一通过单入口日志宏记录日志，UART0 持续输出原始日志，而 USB 侧仅以纯 UTF-8 结构化 `LOG` 帧（含 `level`、`module`、`uptime_ms`、无 ANSI 转义与末尾换行）上报，且默认级别 `WARN` 下空闲运行与保活期间零周期刷屏
- [ ] 活动**会话**下发 `SET_LOG_LEVEL`（`OFF`/`ERROR`/`WARN`/`INFO`/`DEBUG`）返回 `CMD_ACK(OK)` 并立即生效，非法级别返回 `CMD_ACK(INVALID_ARG)`，无**会话**返回 `CMD_ACK(NO_SESSION)`
- [ ] 短时突发大量 `DEBUG` 日志超过有界队列容量时，**桥接器**不阻塞、不崩溃且 `STATS.log_dropped` 准确递增
- [ ] `GET_STATS` 返回完整 40 字节 `STATS` 帧，准确反映 `uptime_ms`、`free_internal_heap`、`min_internal_heap`、`free_psram`（非零且已启用 QUAD PSRAM）、有效 `die_temp_c_x10`（或不可用时 `-32768`）、`log_dropped` 及坏帧注入后的 `usb_crc_errors` 增量
- [ ] Python 交互 CLI 与实机回归脚本可按需调级观察结构化 `LOG` 帧、拉取并格式化展示 `STATS` 快照，并验证坏 CRC 注入后 `usb_crc_errors` 计数精确增加
