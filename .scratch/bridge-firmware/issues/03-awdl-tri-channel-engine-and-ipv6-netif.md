# 03: ESP32-C5 AWDL 三信道无线引擎与 IPv6 网卡桥接

**What to build:** 以纯 ESP32-C5 现代 C++ 重构 AWDL 无线引擎与自定义 lwIP IPv6 网卡桥接：实现 6/44/149 三信道跳频跟随、OWL 选举规则、空闲时隙填充（`FILL_IDLE_SLOTS`）、3 ms 跳频保护期、公开 Wi-Fi 原始帧 API 的 4 帧在途发送流水线、默认关闭的可选 `force-master` Kconfig 开关（彻底不含私有未关联 A-MPDU/BA 聚合与闭源库补丁），以及 MTU 1280 / MSS 1220 / 96 KiB TCP 窗口（启用 PSRAM 分配 Wi-Fi 与 lwIP 缓冲）和静态 ND 邻居维护；同时把当前信道、同步状态与单播 ACK 统计接入 `STATS`，烧录实机即可在存在附近**苹果设备**的环境中验证真实 AWDL 同步与内存水位。

**Blocked by:** 02: 结构化 USB 业务日志上报与健康诊断快照

**Status:** ready-for-agent

- [ ] **桥接器**在 ESP32-C5 上通过公开 Wi-Fi 原始帧 API 启动双频 AWDL，稳定派生并配置本地管理单播 MAC，在未同步时轮询 44/149/6 信道，收到附近**苹果设备** action 帧后按 OWL 选举规则收敛同步并跟随 6/44/149 动态信道序列
- [ ] 自定义 lwIP IPv6 网卡成功启用 link-local EUI-64 地址、MTU 1280 与 96 KiB TCP 收发窗口（`SPIRAM_TRY_ALLOCATE_WIFI_LWIP` 生效），支持静态 ND 邻居注入与普通/QoS/A-MSDU 入站 AWDL 数据帧解封装
- [ ] 出站数据面支持最多 4 帧在途流水线与跨信道切换等待发完约束；`force-master` 编译期开关默认关闭，且开启后可正常编译无冲突
- [ ] 无活动**会话**与活动**会话**下，底层 AWDL 同步均保持常驻；通过 Python CLI 调用 `GET_STATS` 可实机观测到 `awdl_synced=1`、真实 `awdl_channel`（6/44/149）、单播 ACK 统计接入正常，且运行期间内部 RAM 低水位保持安全余量、无看门狗复位或堆损坏
