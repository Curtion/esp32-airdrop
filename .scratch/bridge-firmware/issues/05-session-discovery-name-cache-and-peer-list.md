# 05: 按会话主动发现苹果设备、NVS 名称缓存与 `PEER_LIST` 推送

**What to build:** 在活动**会话**期间开启**苹果设备**主动发现：同时浏览解析传统 `_airdrop._tcp` 与带 `sn=com.apple.sharingd.AirDrop` 精确标识 TXT 的 `_appsvcprepair._tcp`（支持 TTL 刷新与 1 秒 goodbye 宽限），维护最多 16 项按最近使用淘汰且空闲延迟合并持久化到 NVS 的 MAC→可读名缓存（自动过滤随机 UUID 主机名，保留更高优先级真实名称），对未命中缓存的传统服务候选按需创建并释放短生命周期 TLS `/Discover` 查名工作线程，并实现 `REFRESH_PEERS`（含 `force_names`）与仅在建连、可见集合增删或有效可读名变化时推送的 `PEER_LIST`（关联 AWDL 最近 RSSI）；同步扩展 Python 交互 CLI 与实机回归验证发现、缓存恢复及无**会话**停查行为。

**Blocked by:** 04: 本机 mDNS 通告、独立 TLS 身份与 `/Discover` 可见性闭环

**Status:** resolved

- [x] 仅在活动**会话**期间执行主动 mDNS 浏览查询与按需 TLS `/Discover` 查名；收到 `GOODBYE` 或 15 秒失活超时关闭**会话**后立刻停止主动浏览与查名，本机 mDNS 通告不受影响
- [x] 可同时发现并区分传统 `_airdrop._tcp`（`flags bit0`）与预配对 `_appsvcprepair._tcp`（`flags bit1`，优先读取 `dnm` 可读名）的**苹果设备**，同一 MAC 多实例正确合并，收到 goodbye 后遵循 1 秒宽限再移除；UUID 主机名被过滤不作为有效可读名输出
- [x] `PEER_LIST` 携带最新 AWDL 观测 RSSI，但仅在 `HELLO(OPEN)` 建连后、可见集合增删或可读名变更时推送，不因 RSSI 波动或固定定时器刷屏；`STATS.peer_count` 与当前可见**苹果设备**数量一致
- [x] 最多 16 项 MAC→可读名缓存经独立 NVS 命名空间空闲延迟持久化，重复公告或读访问不触发写盘；重启**桥接器**后已知**苹果设备**重新上线无需再次建连查名即可展示原可读名，且多轮 `REFRESH_PEERS(force_names=1)` 后内部 RAM 空闲量稳定无泄漏
- [x] Python 交互 CLI 支持展示与手动刷新附近真实**苹果设备**列表（含中文可读名与能力标记），实机验证重启缓存恢复与关闭**会话**后无冗余查名/推送

## Answer

- 2026-12-05，工单 04 镜像 `c41c40b` 对真实 USB `REFRESH_PEERS` 返回 `UNKNOWN_TYPE`。新实现随 `HELLO(OPEN)` 启动两种服务的浏览，手动刷新返回 `CMD_ACK`，列表仅因建连、成员增删和可读名变化而更新。
- ESP-IDF v6.1 验收镜像为 1,045,200 字节，SHA-256 为 `17b56efdc685f6aec423c575a2352c67968e9b321800d6822c25354e4dfb540f`。主机 CTest 6/6、ESP-IDF 环境 Python 20/20。纯编解码回归覆盖同 MAC 多实例、精确 TXT 标识、压缩名称、TTL 续订、1 秒 goodbye 宽限、UTF-8 名称优先级、UUID 过滤、16 项 LRU 和写入失败后重试。
- 首轮 Mac mini 实机回归显示 `野草的Mac mini`、服务标志 `3` 和 RSSI −51 dBm，三次强制 TLS 查名后内部空闲堆均为 128,187 字节。Mac 的 `awdl0` 在开启会话时观察到两种 PTR 查询，`GOODBYE` 后的观察窗口内为零。对比烧录前后只读获取的 24 KiB NVS 分区，新增的 `airdrop_names` 命名空间中保存了该 MAC 对应的 UTF-8 名称。
- 最终镜像复位后，上位机经 USB 收到同一可读名，AWDL MAC 为当次读取的 `5e:e3:91:e4:4e:37`，RSSI −64 dBm，服务标志 `3`。首次展示名称时出现 `Name cache hit`，直至显式强制刷新才出现查名记录。随后三次 `REFRESH_PEERS(force_names=1)` 都完成 TLS 查名，每次完成后的内部空闲堆均为 128,199 字节。`PEER_LIST` 数量与 `STATS.peer_count` 一致，关闭会话后的 USB 记录中有零次列表推送，空口记录中有零次主动浏览查询。
- 在最终镜像上，上位机完成心跳和 15 秒失活关闭回归。Mac 分别在失活后及 `GOODBYE` 后监听，两个窗口内主动浏览查询均为零。交互 CLI 的 `peers` 和 `refresh names` 可显示中文名称及两种服务标志。无会话、活动会话和关闭会话后三种状态下，Mac 的 IPv6 回显均为 3/3；双连接 TLS `/Discover` 及空闲时 `/Ask`、`/Upload` 的 503 回归通过。复现命令见[实机开发与自动化测试环境说明](../../../docs/testing-env.md)。
- 诊断回归在开启发现的同时收到全部 256 个 `PONG`，163 条 `PING` 日志与 93 条丢弃计数之和为 256，注入的五个坏 CRC 均被计数。实机观测的内部堆低水位为 72,432 字节。
