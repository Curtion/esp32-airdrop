# 05: 按会话主动发现苹果设备、NVS 名称缓存与 `PEER_LIST` 推送

**What to build:** 在活动**会话**期间开启**苹果设备**主动发现：同时浏览解析传统 `_airdrop._tcp` 与带 `sn=com.apple.sharingd.AirDrop` 精确标识 TXT 的 `_appsvcprepair._tcp`（支持 TTL 刷新与 1 秒 goodbye 宽限），维护最多 16 项按最近使用淘汰且空闲延迟合并持久化到 NVS 的 MAC→可读名缓存（自动过滤随机 UUID 主机名，保留更高优先级真实名称），对未命中缓存的传统服务候选按需创建并释放短生命周期 TLS `/Discover` 查名工作线程，并实现 `REFRESH_PEERS`（含 `force_names`）与仅在建连、可见集合增删或有效可读名变化时推送的 `PEER_LIST`（关联 AWDL 最近 RSSI）；同步扩展 Python 交互 CLI 与实机回归验证发现、缓存恢复及无**会话**停查行为。

**Blocked by:** 04: 本机 mDNS 通告、独立 TLS 身份与 `/Discover` 可见性闭环

**Status:** ready-for-agent

- [ ] 仅在活动**会话**期间执行主动 mDNS 浏览查询与按需 TLS `/Discover` 查名；收到 `GOODBYE` 或 15 秒失活超时关闭**会话**后立刻停止主动浏览与查名，本机 mDNS 通告不受影响
- [ ] 可同时发现并区分传统 `_airdrop._tcp`（`flags bit0`）与预配对 `_appsvcprepair._tcp`（`flags bit1`，优先读取 `dnm` 可读名）的**苹果设备**，同一 MAC 多实例正确合并，收到 goodbye 后遵循 1 秒宽限再移除；UUID 主机名被过滤不作为有效可读名输出
- [ ] `PEER_LIST` 携带最新 AWDL 观测 RSSI，但仅在 `HELLO(OPEN)` 建连后、可见集合增删或可读名变更时推送，不因 RSSI 波动或固定定时器刷屏；`STATS.peer_count` 与当前可见**苹果设备**数量一致
- [ ] 最多 16 项 MAC→可读名缓存经独立 NVS 命名空间空闲延迟持久化，重复公告或读访问不触发写盘；重启**桥接器**后已知**苹果设备**重新上线无需再次建连查名即可展示原可读名，且多轮 `REFRESH_PEERS(force_names=1)` 后内部 RAM 空闲量稳定无泄漏
- [ ] Python 交互 CLI 支持展示与手动刷新附近真实**苹果设备**列表（含中文可读名与能力标记），实机验证重启缓存恢复与关闭**会话**后无冗余查名/推送
