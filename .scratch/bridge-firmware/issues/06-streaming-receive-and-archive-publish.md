# 06: 流式文件接收全链路（`/Ask` 预计大小提取至上位机解包发布）

**What to build:** 打通**苹果设备** → **桥接器** → Python 模拟**上位机**的完整无状态流式**接收**通路：在活动**会话**且**桥接器**空闲时自动接受 `/Ask` 并尽力从其 `bplist00` 偏移表只读提取预计文件数与预计原始总大小（超限或解析异常静默置 `0` 绝不阻塞），在 `/Upload` 期间通过 128 KiB PSRAM 流缓冲与 USB IN 硬件 NAK 背压按序转发 `RECV_BEGIN`（24 字节含 `expected_files`/`expected_size`/`content_length`）、`RECV_DATA`、`RECV_END` 与 `TRANSFER_ABORT`，**传输**期间自动暂停主动发现/查名并拒绝并发第二个 `/Ask`、`/Upload`（HTTP 503）及 `REFRESH_PEERS`（`CMD_ACK(BUSY)`）；Python 侧实现暂存、dvzip/gzip + odc CPIO 校验解包、`name (1).ext` 防覆盖发布、回传 `RECV_ACK` 以及实时已收大小/预计进度/速率展示，完成真实**苹果设备**单文件与多文件端到端**接收**验证。

**Blocked by:** 05: 按会话主动发现苹果设备、NVS 名称缓存与 `PEER_LIST` 推送

**Status:** resolved

- [x] 活动**会话**空闲时，**桥接器**自动接受 `/Ask`（200 OK）并按 `bplist00` 偏移表尽力提取 `expected_files` 与 `expected_size` 填入 24 字节 `RECV_BEGIN`；当 `/Ask` 体超限、格式畸形或缺失 `FileSize` 时安全回退为 `0` 且不影响正常**接收**
- [x] **接收**期间分配高位空间单调递增的 `transfer_id`（`0x80000001..0xFFFFFFFF`），通过 128 KiB PSRAM 缓冲流式发送不超过 4096 字节的 `RECV_DATA` 帧并实时计算整份**归档** IEEE CRC-32；同一时刻并发的第二个 `/Ask` 或 `/Upload` 返回 HTTP 503，`REFRESH_PEERS` 返回 `CMD_ACK(BUSY)`，主动浏览与查名自动暂停并在**接收**结束后恢复
- [x] Python 模拟**上位机**边收 `RECV_DATA` 边实时显示已接收大小、实时速率与预计进度（有 `content_length` 或 `expected_size` 时封顶 99% 显示参考进度，均为 0 时显示不定进度），收到 `RECV_END` 后完整核验字节数与 CRC-32、解压 dvzip/gzip + odc CPIO（防御路径穿越与非法成员）、按 `name (1).ext` 防覆盖编号发布文件并回复 `RECV_ACK(IS_PROBE=0, OK, file_count, crc32)`
- [x] **桥接器**仅在收到成功的最终 `RECV_ACK` 后向**苹果设备**返回 HTTP 200 OK；支持多文件同批**接收**与重名不覆盖保留原文件
- [x] 实机验收：使用真实**苹果设备**向**桥接器**发送单文件（含多 MB 随机不可压缩文件）与多文件批次，落盘文件数量与 CRC-32 / SHA-256 与源端完全一致，且 `STATS.active_transfer` 状态变化及内存低水位正常

## Answer

- 2026-12-05，先在工单 05 固件上建立 USB 会话，由 Mac 经 `awdl0` 向 `/Ask` 发送有效的二进制 plist，实测 HTTP 503。最终工单 06 镜像为 1,050,880 字节，SHA-256 为 `c414be9d6e3d21849b580c8766b6c3036b781f02fe1c75f76ab74b3c148ce503`。主机 CTest 8/8 和 ESP-IDF Python 34/34 通过。
- Mac 原生隔空投送通过 `NSSharingService` 回报发送完成。单个随机文件为 3,145,741 字节，CRC-32 为 `9cbc041d`，SHA-256 为 `e4a2bb0b4494356bf8aec146221f8624c8b8a3cce7d0c6a3d9afb43059bcc593`。另一批两个文件分别为 8,193 和 3,145,739 字节，CRC-32 为 `c176d62e`、`069402c1`，SHA-256 为 `a5f8fdf680a817ed965c63ce6b6be6f6d0d7a32648c620d89403fe1622bffc6c`、`ebc2f95f8db68441eab0fa100181a57bdb3c4f8bc9811a3063219bf0e635276a`。Windows 发布后的数量、含中文和空格的文件名及内容摘要均与源端一致。
- 可控 AWDL/TLS 回归分别用独立连接执行 `/Ask` 和 `/Upload`。正常、缺失 `FileSize`、包含超过 64 KiB 附带数据的三种合法请求均获接受，预计文件数和原始大小依次为 `(2, 7)`、`(0, 0)`、`(0, 0)`。接收期间的第二个 `/Ask`、`/Upload` 均在请求体发送前得到 HTTP 503，USB 刷新返回 `BUSY`。收到 `RECV_END` 后暂缓最终确认 1.25 秒，输出目录保持为空，Mac 未收到 HTTP 响应；完成校验和发布、发送最终 `RECV_ACK` 后，Mac 收到 HTTP 200。
- 传输期间实测 `STATS.active_transfer=1`，最终恢复空闲且可再次刷新。Mac 在暂缓提交期间观察到零次桥接器主动浏览，提交后重新观察到两种服务的浏览查询。原生批次结束后内部堆空闲 123,163 字节，历史低水位 80,056 字节，PSRAM 空闲 7,843,380 字节，USB CRC 错误与日志丢弃均为零。主机回归另覆盖 DVZip/gzip、路径和成员校验、重名编号与失败回滚。复现命令见[实机开发与自动化测试环境说明](../../../docs/testing-env.md)。
