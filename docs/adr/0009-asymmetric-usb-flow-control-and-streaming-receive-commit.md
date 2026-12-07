# 双向非对称流控与流式接收主动提交

**接收**方向（**桥接器** → **上位机**）不引入显式应用层信用帧，直接依赖 USB Full-Speed 硬件 NAK 背压与板端 128 KiB PSRAM 缓冲；**发送**方向（**上位机** → **桥接器**）采用显式滑动信用窗口（`SEND_CREDIT`）节流 `SEND_DATA`。**接收**完成判定交由**上位机**在流式解压**归档**时直接完成：对 HTTP chunked 上传，**上位机**读到合法 CPIO `TRAILER!!!` 且校验通过当前压缩块后，立即原子发布文件并主动发送 `RECV_ACK(OK)`，**桥接器**核对已转发字节的 CRC-32 后立刻结束等待并返回 HTTP `200 OK`（不再保留 `RECV_PROBE` 探测阶段）。

## Considered Options

- **发送方向同样依赖 USB 硬件 NAK 背压**：若**上位机**无额度约束地往 USB OUT 端点灌入 `SEND_DATA`，一旦板端 RX 环满触发硬件 NAK，**上位机**操作系统串口写缓冲会随之阻塞，导致 `PING` 心跳和 `TRANSFER_ABORT` 取消帧被队头阻塞在数据后方。引入 `SEND_CREDIT` 后，板端 RX 任务始终有足够 PSRAM 空间立刻排空 USB OUT，确保控制帧在**发送**期间永不阻塞。而**接收**方向走独立的 USB IN 端点，IN 端点 NAK 背压不会阻塞 OUT 方向的控制帧。
- **旧方案（已废除，原 ADR-0003）：保留 `RECV_PROBE` 与板端读超时探测**：我们曾让**上位机**先把原始压缩**归档**整份暂存到临时文件，待**桥接器**在 chunk 边界读超时后发出 `RECV_PROBE`，**上位机**只校验不发布并回 `RECV_ACK(IS_PROBE=1)`，再由**桥接器**发 `RECV_END` 触发二次解压与发布。iPhone 实机抓取证实，iOS 在 chunked `/Upload` 传完最后一个 DVZip/CPIO 数据块后本就不发 HTTP `0\r\n\r\n` 结束块；旧方案会强制空等 15 秒读超时，即使把超时缩短为启发式短静默，也仍引入定时猜测、两次全量解压与额外状态机。
- **在桥接器固件内解压归档识别 `TRAILER!!!`**：违背 [ADR-0001](0001-stateless-usb-binary-bridge.md) 的无状态透传边界，会显著增加 ESP32-C5 的内存与 CPU 开销并拉低无线接收吞吐。

## Consequences

- **桥接器**保持无状态透传，HTTP 层只需普通流式读取，无需维护 chunk 边界探测定时器或 `RECV_PROBE` / `INCOMPLETE` 状态；若**上位机**先于 `0\r\n\r\n` 主动提交，**桥接器**在返回 HTTP `200 OK` 时必须携带 `Connection: close` 关闭连接，避免残留 HTTP 帧错位。
- **上位机**边收 `RECV_DATA` 边解压并写入输出目录内的隐藏暂存目录，不再落地临时压缩包且整份**归档**只解压一次；若发送端在 chunked DVZip 的 `TRAILER!!!` 记录之后追加多余块，会被直接忽略并由**桥接器**关闭连接，而所有文件数据、路径安全、压缩校验和与原子发布回滚语义保持不变。
- 定长上传（`content_length > 0`）仍等待 `RECV_END` 核对总字节数与 CRC-32 后再发布，不提前提交。
