# 01: USB 协议 v2、桥接器无状态 `/Ask` 接收授权与 Python 脚手架回归

**What to build:** 按 [ADR-0011](../../../docs/adr/0011-stateless-receive-authorization-v2.md) 与规格将 USB 协议升级至 `v2`，在**桥接器**固件与配套 Python 协议脚手架上完成无状态**接收授权**闭环：统一将 `READY`、`HELLO`、`HELLO_ACK` 协议版本号切为 `2`（不再维护 `v1` 降级兼容）；扩展 `/Ask` `bplist00` 只读解析，在既有 64 KiB PSRAM 缓冲与零控制路径堆分配约束下额外尽力提取 `SenderComputerName`（最长 80 字节 UTF-8）与 `Files[0].FileName`（最长 255 字节 UTF-8，按整码点截断、缺失或异常静默置空，不读取缩略图）；新增紧凑小端帧 `0x25 RECV_ASK` 与 `0x26 RECV_ASK_REPLY`，使**桥接器**收到 `/Ask` 时先占位并挂起 HTTP 响应等待**上位机**决策（最长 60 秒，同时监测**苹果设备**提前断开 TLS 连接与 15 秒心跳保活），收到允许后返回 `HTTP 200 OK` 并保留 30 秒 `/Upload` 预约，收到拒绝或超时则释放槽位并回复 `HTTP 401 Unauthorized`（`Connection: close`），且严格拒绝未经已批准 `/Ask` 的裸 `/Upload`；同步将协议文档、宿主机帧测试、Unity 测试与 Python 协议脚手架/回归测试升级至 `v2` 并全部跑通。

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] USB 协议规范文档更新至 `v2`（`proto_ver = 2`），明确定义 `0x25 RECV_ASK`（`peer_mac`、`expected_files`、`expected_size`、`sender_name`、`primary_name`）与 `0x26 RECV_ASK_REPLY`（`decision: 0=REJECT, 1=ACCEPT`）载荷格式、60 秒超时、拒裸 `/Upload` 规则及新版**接收**时序图
- [ ] **桥接器**会话握手严格要求 `proto_ver == 2`，收到 `v1` 或其他版本 `HELLO` 立即返回 `CMD_ACK(UNSUPPORTED_VERSION)`；`READY` 与 `HELLO_ACK` 均通告版本号 `2`；`transfer_id >= 0x80000001` 的 `RECV_ASK_REPLY` 正确路由至接收模块并刷新 15 秒会话保活计时器
- [ ] `/Ask` `bplist00` 解析模块能正确提取 `SenderComputerName` 与 `Files[0].FileName`（覆盖 ASCII、UTF-16BE 中文、代理对、超长整码点截断、缺字段与畸形输入静默置空），保持固定缓冲零动态堆分配且不提取 `FileIcon`
- [ ] **桥接器**收到 `POST /Ask` 且当前有活动**会话**与空闲槽位时，锁定单一**传输**槽（并发 `/Ask`、`/Upload` 返回 `503`，`SEND_START` 与 `REFRESH_PEERS` 返回 `BUSY`），发出 `RECV_ASK` 并挂起 `/Ask` HTTP 响应；期间 5 秒 `PING`/`PONG` 心跳持续畅通不阻塞
- [ ] 收到 `RECV_ASK_REPLY(ACCEPT)` 后**桥接器**回复 `HTTP 200 OK`（附 `/Discover` 身份 plist）并允许同来源同代际的 `/Upload` 以相同 `transfer_id` 继续现有流式 `RECV_BEGIN` → `RECV_DATA` → `RECV_END` / `RECV_ACK` 流程；收到 `RECV_ASK_REPLY(REJECT)` 后立即回复 `HTTP 401 Unauthorized`（`Connection: close`）并释放传输槽
- [ ] 等待 `RECV_ASK_REPLY` 超过 60 秒无人应答时，**桥接器**主动发送 `TRANSFER_ABORT(TIMEOUT)`、回复 `HTTP 401 Unauthorized` 并释放传输槽；等待期间若**苹果设备**关闭 `/Ask` 连接，**桥接器**立即感知、向**上位机**发送 `TRANSFER_ABORT(ABORTED)` 并释放传输槽；会话关闭或失活时同样优雅中止并清理
- [ ] `v2` 下未经已批准 `/Ask` 预约直接发来的裸 `/Upload` 请求被**桥接器**拒绝（不触发 `RECV_BEGIN`、不占用传输槽）
- [ ] 宿主机帧编解码测试、Unity 编解码回归测试、Python `v2` 协议脚手架与交互 CLI（含自动/手动应答 `RECV_ASK`）及全套 `MemoryCdc` 单元测试全部通过，且 ESP32-C5 固件完整编译零告警
