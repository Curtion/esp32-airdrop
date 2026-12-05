# 06: 流式文件接收全链路（`/Ask` 预计大小提取至上位机解包发布）

**What to build:** 打通**苹果设备** → **桥接器** → Python 模拟**上位机**的完整无状态流式**接收**通路：在活动**会话**且**桥接器**空闲时自动接受 `/Ask` 并尽力从其 `bplist00` 偏移表只读提取预计文件数与预计原始总大小（超限或解析异常静默置 `0` 绝不阻塞），在 `/Upload` 期间通过 128 KiB PSRAM 流缓冲与 USB IN 硬件 NAK 背压按序转发 `RECV_BEGIN`（24 字节含 `expected_files`/`expected_size`/`content_length`）、`RECV_DATA`、`RECV_END` 与 `TRANSFER_ABORT`，**传输**期间自动暂停主动发现/查名并拒绝并发第二个 `/Ask`、`/Upload`（HTTP 503）及 `REFRESH_PEERS`（`CMD_ACK(BUSY)`）；Python 侧实现暂存、dvzip/gzip + odc CPIO 校验解包、`name (1).ext` 防覆盖发布、回传 `RECV_ACK` 以及实时已收大小/预计进度/速率展示，完成真实**苹果设备**单文件与多文件端到端**接收**验证。

**Blocked by:** 05: 按会话主动发现苹果设备、NVS 名称缓存与 `PEER_LIST` 推送

**Status:** ready-for-agent

- [ ] 活动**会话**空闲时，**桥接器**自动接受 `/Ask`（200 OK）并按 `bplist00` 偏移表尽力提取 `expected_files` 与 `expected_size` 填入 24 字节 `RECV_BEGIN`；当 `/Ask` 体超限、格式畸形或缺失 `FileSize` 时安全回退为 `0` 且不影响正常**接收**
- [ ] **接收**期间分配高位空间单调递增的 `transfer_id`（`0x80000001..0xFFFFFFFF`），通过 128 KiB PSRAM 缓冲流式发送不超过 4096 字节的 `RECV_DATA` 帧并实时计算整份**归档** IEEE CRC-32；同一时刻并发的第二个 `/Ask` 或 `/Upload` 返回 HTTP 503，`REFRESH_PEERS` 返回 `CMD_ACK(BUSY)`，主动浏览与查名自动暂停并在**接收**结束后恢复
- [ ] Python 模拟**上位机**边收 `RECV_DATA` 边实时显示已接收大小、实时速率与预计进度（有 `content_length` 或 `expected_size` 时封顶 99% 显示参考进度，均为 0 时显示不定进度），收到 `RECV_END` 后完整核验字节数与 CRC-32、解压 dvzip/gzip + odc CPIO（防御路径穿越与非法成员）、按 `name (1).ext` 防覆盖编号发布文件并回复 `RECV_ACK(IS_PROBE=0, OK, file_count, crc32)`
- [ ] **桥接器**仅在收到成功的最终 `RECV_ACK` 后向**苹果设备**返回 HTTP 200 OK；支持多文件同批**接收**与重名不覆盖保留原文件
- [ ] 实机验收：使用真实**苹果设备**向**桥接器**发送单文件（含多 MB 随机不可压缩文件）与多文件批次，落盘文件数量与 CRC-32 / SHA-256 与源端完全一致，且 `STATS.active_transfer` 状态变化及内存低水位正常
