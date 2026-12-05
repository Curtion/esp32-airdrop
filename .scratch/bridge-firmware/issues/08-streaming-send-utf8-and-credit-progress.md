# 08: 流式文件发送全链路（UTF-8 文件名、信用窗口与真实无线进度）

**What to build:** 打通 Python 模拟**上位机** → **桥接器** → **苹果设备**的流式单文件**发送**全链路：实现 `SEND_START` 同步校验（**会话**、互斥、`1..1 GiB` 大小及 `1..255` 字节含中文与空格的 UTF-8 basename）、UTF-8 到 `bplist00` `0x60` UTF-16BE / odc CPIO / DVZip stored / HTTP chunked 流式编码、TLS `/Discover` → 新连接 `/Ask`（90 秒等待接受）→ `/Upload` 发送通路、128 KiB PSRAM 流缓冲与 16 字节 `SEND_CREDIT(allow_offset, consumed_bytes)` 滑动窗口流控（含排空最后 64 KiB 无线数据期间持续推送真实消费进度）、`SEND_DATA`/`SEND_END` 整文件 IEEE CRC-32 核验与 `SEND_STATE` 状态推送；同步扩展 Python 交互 CLI 实现按信用窗口流式发送及真实无线速度/进度展示，并完成向真实已就绪**苹果设备**的实机发送验收。

**Blocked by:** 05: 按会话主动发现苹果设备、NVS 名称缓存与 `PEER_LIST` 推送

**Status:** ready-for-agent

- [ ] `SEND_START` 同步校验**会话**状态、活动**传输**互斥、`file_size`（`1..1 GiB`）与 `1..255` 字节 UTF-8 basename（拒绝空名、超长及含 `/`、`\`、`\0`、`.`、`..` 的非法名），失败立即回复对应 `CMD_ACK`（`NO_SESSION`/`BUSY`/`INVALID_ARG`），成功回复 `CMD_ACK(OK)` 并与后续帧全程共用同一 `transfer_id`
- [ ] **发送**期间自动暂停主动 mDNS 浏览与查名避让，并发的 `REFRESH_PEERS` 返回 `CMD_ACK(BUSY)`、并发来自**苹果设备**的 `/Ask` 与 `/Upload` 返回 HTTP 503，结束后自动恢复
- [ ] **桥接器**依次建立加密免强制证书 pin 的 TLS `/Discover` 与独立连接的 `/Ask`（支持 UTF-8 中文/空格文件名编码为 `bplist00` UTF-16BE，等待接受上限 90 秒，拒收返回 `SEND_STATE(FAILED, PEER_REJECTED)`，超时返回 `TIMEOUT`），按序推送 `CONNECTING` → `WAITING_ACCEPT` → `TRANSFERRING`
- [ ] 进入 `TRANSFERRING` 后按 64 KiB 初始窗口、每消费 32 KiB 补发步长推送 16 字节 `SEND_CREDIT(allow_offset, consumed_bytes)`，并在 `allow_offset` 达到 `file_size` 后排空最后 64 KiB 无线数据时继续更新 `consumed_bytes`；同时保证 USB OUT 在**发送**期间永不阻塞 `PING` 保活
- [ ] **桥接器**边流式封装 odc CPIO + DVZip stored + HTTP chunked 边计算源文件 IEEE CRC-32，收到 `SEND_END` 核验字节数与 CRC-32 一致且远端返回 HTTP 200 OK 后才推送 `SEND_STATE(DONE)`（CRC 不一致返回 `FAILED, CRC_ERROR` 且不发结束块）
- [ ] 实机验收：使用 Python CLI 向已就绪真实**苹果设备**分别发送小文件（≤ 64 KiB，验证无线进度平滑不秒跳卡死）、含中文/空格文件名文件及多 MB 随机不可压缩文件，对方接受后落盘文件名与 CRC-32 / SHA-256 完全一致
