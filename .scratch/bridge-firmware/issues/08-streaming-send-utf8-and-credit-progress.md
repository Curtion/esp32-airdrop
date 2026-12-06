# 08: 流式文件发送全链路（UTF-8 文件名、信用窗口与真实无线进度）

**What to build:** 打通 Python 模拟**上位机** → **桥接器** → **苹果设备**的流式单文件**发送**全链路：实现 `SEND_START` 同步校验（**会话**、互斥、`1..1 GiB` 大小及 `1..255` 字节含中文与空格的 UTF-8 basename）、UTF-8 到 `bplist00` `0x60` UTF-16BE / odc CPIO / DVZip stored / HTTP chunked 流式编码、TLS `/Discover` → 新连接 `/Ask`（90 秒等待接受）→ `/Upload` 发送通路、128 KiB PSRAM 流缓冲与 16 字节 `SEND_CREDIT(allow_offset, consumed_bytes)` 滑动窗口流控（含排空最后 64 KiB 无线数据期间持续推送真实消费进度）、`SEND_DATA`/`SEND_END` 整文件 IEEE CRC-32 核验与 `SEND_STATE` 状态推送；同步扩展 Python 交互 CLI 实现按信用窗口流式发送及真实无线速度/进度展示，并完成向真实已就绪**苹果设备**的实机发送验收。

**Blocked by:** 05: 按会话主动发现苹果设备、NVS 名称缓存与 `PEER_LIST` 推送

**Status:** resolved

- [x] `SEND_START` 同步校验**会话**状态、活动**传输**互斥、`file_size`（`1..1 GiB`）与 `1..255` 字节 UTF-8 basename（拒绝空名、超长及含 `/`、`\`、`\0`、`.`、`..` 的非法名），失败立即回复对应 `CMD_ACK`（`NO_SESSION`/`BUSY`/`INVALID_ARG`），成功回复 `CMD_ACK(OK)` 并与后续帧全程共用同一 `transfer_id`
- [x] **发送**期间自动暂停主动 mDNS 浏览与查名避让，并发的 `REFRESH_PEERS` 返回 `CMD_ACK(BUSY)`、并发来自**苹果设备**的 `/Ask` 与 `/Upload` 返回 HTTP 503，结束后自动恢复
- [x] **桥接器**依次建立加密免强制证书 pin 的 TLS `/Discover` 与独立连接的 `/Ask`（支持 UTF-8 中文/空格文件名编码为 `bplist00` UTF-16BE，等待接受上限 90 秒，拒收返回 `SEND_STATE(FAILED, PEER_REJECTED)`，超时返回 `TIMEOUT`），按序推送 `CONNECTING` → `WAITING_ACCEPT` → `TRANSFERRING`
- [x] 进入 `TRANSFERRING` 后按 64 KiB 初始窗口、每消费 32 KiB 补发步长推送 16 字节 `SEND_CREDIT(allow_offset, consumed_bytes)`，并在 `allow_offset` 达到 `file_size` 后排空最后 64 KiB 无线数据时继续更新 `consumed_bytes`；同时保证 USB OUT 在**发送**期间永不阻塞 `PING` 保活
- [x] **桥接器**边流式封装 odc CPIO + DVZip stored + HTTP chunked 边计算源文件 IEEE CRC-32，收到 `SEND_END` 核验字节数与 CRC-32 一致且远端返回 HTTP 200 OK 后才推送 `SEND_STATE(DONE)`（CRC 不一致返回 `FAILED, CRC_ERROR` 且不发结束块）
- [x] 实机验收：使用 Python CLI 向已就绪真实**苹果设备**分别发送小文件（≤ 64 KiB，验证无线进度平滑不秒跳卡死）、含中文/空格文件名文件及多 MB 随机不可压缩文件，对方接受后落盘文件名与 CRC-32 / SHA-256 完全一致

## Answer

- 工单 07 固件在活动会话中对目标 Mac 的合法 `SEND_START` 回复 `UNKNOWN_TYPE`。工单 08 验收镜像为 1,062,960 字节，SHA-256 为 `b70f7fa7b32108080d79d7e183b1ae3ce19e1e7d2beace0dce0b0d5438e7ea2d`。ESP-IDF 6.1 构建通过，主机 CTest 9/9、Python 56/56 通过。
- 同一台 Mac mini 原生隔空投送接受两份含中文与空格的随机文件。49,153 字节文件 CRC-32 为 `22a381bf`，SHA-256 为 `5a9c290fbb8a50f479cbfae2983b9b0d1a40cb8269b4920adeb5232107d36299`，传输速率 80.7 KiB/s。3,145,741 字节文件 CRC-32 为 `bbb70a94`，SHA-256 为 `27cc2c8a9620724ebfd185a053c311425396ad7d7c53165ae900b16e178dd4a1`，传输速率 87.6 KiB/s。两端文件名、大小及两种摘要逐项一致。
- 两次实机观测均按序收到 `CONNECTING`、`WAITING_ACCEPT`、`TRANSFERRING`、`DONE`。最后 64 KiB 无线排空期间继续收到中间进度和最终净字节数。在发送期间，并发入站 `/Ask` 和 `/Upload` 均返回 HTTP 503，主动刷新返回 `BUSY`。传输后内部堆空闲 110,795 字节，低水位 60,384 字节，日志丢弃和 USB 帧 CRC 错误均为零。
- Mac 侧可控 TLS 接收端确认 `/Discover` 与 `/Ask` 分属不同连接，拒收得到 `FAILED, PEER_REJECTED`。错误的源文件 CRC 得到 `FAILED, CRC_ERROR`，Mac 已收到 98,489 个 DVZip 载荷字节，直至连接关闭均未收到 CPIO trailer 或 HTTP 结束块。
- 同一块桥接器的 USB 准入回归验证无会话时返回 `NO_SESSION`，十组非法文件大小或名称均返回 `INVALID_ARG`，等待接收方接受时又发起一笔有效发送得到 `BUSY`。可控 Mac 接收端保持连接并扣留 `/Ask` 回复，桥接器在 90.01 秒后返回 `FAILED, TIMEOUT`，释放连接并恢复主动发现。
- Windows 交互 CLI 重跑带引号的中文、空格路径，按无线已消费字节显示累计平均速率 83.9–265.6 KiB/s。32,768/32,783 字节时显示 99.9%，32,783/32,783 时显示 100.0%，收到 `DONE` 后在 Mac 核对 SHA-256 为 `8fd98816f330d6e7a5631ead70a97c5eaa47552f08c03226e5d6459edb2c30c8`。[实机复现命令](../../../docs/testing-env.md#36-原生文件发送及失败恢复)。
