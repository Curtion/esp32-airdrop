# 上位机-桥接器通信协议规范（v3）

本文档定义 **上位机** 与 ESP32-C5 **桥接器** 之间通过原生 USB Serial/JTAG 通信的 v3 二进制帧协议。两端只支持 v3，必须同步更新。每笔接收都使用固定的 4 帧滑动窗口。

所有领域术语均以仓库根目录 [GLOSSARY.md](../GLOSSARY.md) 为准；关键架构权衡见 [docs/adr/](adr/)。

---

## 1. 传输通道与基本约定

- **物理接口**：ESP32-C5 原生 USB Serial/JTAG（`VID=303A`、`PID=1001`，USB Full-Speed Bulk EP1 IN/OUT）。
- **串口打开参数**：**上位机**打开串口时必须保持 `DTR=false, RTS=false`，避免探测或连接触发 ESP32-C5 复位。
- **控制台隔离**：ESP-IDF 原始 `ESP_LOG`、启动信息与 panic 栈隔离到 UART0，不向 USB 裸写文本。ROM 上电阶段仍可能向 USB 输出少量启动字符，接收端通过帧魔数自动重同步跳过。
- **字节序**：所有多字节整数均为 **小端（Little-Endian, LE）**。MAC 地址按常规网络字节序存放 6 字节（`mac[0..5]`）。
- **字符串编码**：全部采用 **不带末尾 `\0` 的 UTF-8**，前置 `u8` 或 `u16` 字节长度。
- **并发约束**：**桥接器**同一时刻只允许存在一个活动**会话**，且同一时刻最多进行一笔活动**传输**（**接收**或**发送**二选一）。

---

## 2. 帧封装与重同步

双向所有控制命令、应答、事件、文件数据块与日志均封装为统一定长头帧：

```text
 0   1   2   3   4      5      6       7   8   9  10  11  12  13  14  15  16 ...
+---+---+---+---+------+------+-----------+---------------+---------------+-------------+
|00 |'A'|'D'|FF | type |flags |  length   |      id       |     crc32     |   payload   |
+---+---+---+---+------+------+-----------+---------------+---------------+-------------+
|<-------------- 16 字节定长帧头 (LE) ----------------------------------->| 0..max_payload
```

| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 4 | `magic` | `u8[4]` | 固定魔数 `{0x00, 0x41, 0x44, 0xFF}`（`\x00AD\xff`） |
| 4 | 1 | `type` | `u8` | 消息类型 ID（见第 4 节） |
| 5 | 1 | `flags` | `u8` | 保留字段，发送端必须置 `0` |
| 6 | 2 | `length` | `u16` | 载荷字节数，`0 .. max_payload`（默认 `max_payload = 4096`） |
| 8 | 4 | `id` | `u32` | 关联编号或传输编号（见下方空间划分） |
| 12 | 4 | `crc32` | `u32` | IEEE 802.3 CRC-32，覆盖 `header[0..12]` 拼接 `payload[0..length]` |
| 16 | `length` | `payload` | `u8[]` | 消息载荷 |

### 2.1 CRC-32 规范

采用标准 IEEE 802.3 CRC-32（多项式 `0xEDB88320`，初值 `0xFFFFFFFF`，终值异或 `0xFFFFFFFF`；测试向量 `"123456789"` → `0xCBF43926`），与 Go `hash/crc32.IEEETable`、Python `zlib.crc32`、ESP-IDF `esp_rom_crc32_le(0, ...)` 一致。

### 2.2 `header.id` 编号空间划分

| 数值范围 | 分配方 | 用途 |
| --- | --- | --- |
| `0x00000000` | 桥接器 | 无归属异步事件（`READY`、`LOG`、`PEER_LIST`） |
| `0x00000001 .. 0x7FFFFFFF` | 上位机 | 控制请求序号 `req_id`，以及**发送**的 `transfer_id`（单调递增，回绕跳过 `0`） |
| `0x80000001 .. 0xFFFFFFFF` | 桥接器 | **接收**的 `transfer_id`（单调递增，回绕跳过 `0x80000000`） |

> **发送**时 `SEND_START` 与其后的 `CMD_ACK`、`SEND_STATE`、`SEND_CREDIT`、`SEND_DATA`、`SEND_END`、`TRANSFER_ABORT` 全程共用同一个 `header.id = transfer_id`。

### 2.3 流解析与坏帧恢复规则

1. **帧外噪声跳过**：解析器在字节流中搜索 `magic`，`magic` 之前的所有字节直接丢弃（自然吸收 ROM 启动横幅或串口残余噪声），不报错、不断连。
2. **帧头合法性检查**：收满 16 字节帧头后校验 `length <= max_payload`。长度越界时，接收端把本地 `usb_crc_errors` 加一，记录告警并将缓冲游标前进 **1 字节**（跳过当前 `magic[0]`）继续搜索。若有活动**传输**，按下一条的 `CRC_ERROR` 流程中止。上位机与桥接器各自统计所收的坏帧。
3. **CRC 校验失败处理**：收满 `16 + length` 字节后校验 `crc32`；不匹配时：
   - 缓冲游标前进 **1 字节** 重新扫描下一个合法魔数，**保持串口会话不断开**；
   - 本地累加 `usb_crc_errors` 计数并记录告警日志；
   - 若此刻存在活动**传输**，立刻向对端发送 `TRANSFER_ABORT(id=active_transfer_id, reason=CRC_ERROR)` 并清理本地半成品状态，绝不发布坏数据。

---

## 3. 通用状态码与枚举

### 3.1 错误/状态码 `Status`（`u8`）

| 值 | 名称 | 含义 |
| ---: | --- | --- |
| `0x00` | `OK` | 成功 |
| `0x01` | `UNKNOWN_TYPE` | 未识别的消息类型 |
| `0x02` | `UNSUPPORTED_VERSION` | 协议版本不兼容 |
| `0x03` | `INVALID_ARG` | 参数非法（长度越界、文件名非法、日志级别非法等） |
| `0x04` | `NO_SESSION` | 当前无活动**会话** |
| `0x05` | `BUSY` | 已有活动**传输**进行中，拒绝并发操作 |
| `0x06` | `TIMEOUT` | 等待响应、唤醒或对端操作超时 |
| `0x07` | `CRC_ERROR` | 帧级或文件/归档级 CRC-32 校验失败 |
| `0x09` | `STORAGE_ERROR` | **上位机**磁盘写入、解压或发布失败 |
| `0x0A` | `PEER_UNREACHABLE` | 无法唤醒或连接目标**苹果设备**（BLE/TCP/TLS 失败） |
| `0x0B` | `PEER_REJECTED` | **苹果设备**拒绝 `/Ask` 或 `/Upload` 返回非 HTTP 200 |
| `0x0C` | `ABORTED` | 被用户或对端主动中止 |
| `0x0D` | `INTERNAL` | 内部错误（如内存分配失败） |

### 3.2 USB 日志级别 `LogLevel`（`u8`）

| 值 | 名称 | 说明 |
| ---: | --- | --- |
| `0` | `OFF` | 关闭 USB `LOG` 事件上报 |
| `1` | `ERROR` | 仅上报错误 |
| `2` | `WARN` | 默认级别：上报错误与告警 |
| `3` | `INFO` | 上报关键业务流转信息 |
| `4` | `DEBUG` | 上报详细排障日志 |

### 3.3 业务日志模块 `LogModule`（`u8`）

| 值 | 名称 | 覆盖范围 |
| ---: | --- | --- |
| `0` | `SYS` | 启动、会话状态机、系统健康 |
| `1` | `AWDL` | AWDL 同步、选举、跳频与数据面 |
| `2` | `MDNS` | 服务通告、浏览、名称解析与 NVS 缓存 |
| `3` | `AIRDROP` | HTTP/TLS 接收服务端与发送客户端 |
| `4` | `BLE` | 蓝牙匿名 AirDrop 唤醒 |
| `5` | `USB` | USB 驱动与二进制协议收发 |

---

## 4. 消息类型总览（共 26 条）

| Type | 名称 | 方向 | `header.id` | 说明 |
| ---: | --- | --- | --- | --- |
| `0x01` | `READY` | 桥接器 → 上位机 | `0` | 桥接器启动就绪事件 |
| `0x02` | `HELLO` | 上位机 → 桥接器 | `req_id` | 探测端口或开启**会话** |
| `0x03` | `HELLO_ACK` | 桥接器 → 上位机 | `req_id` | 握手响应与能力通告 |
| `0x04` | `GOODBYE` | 上位机 → 桥接器 | `req_id` | 优雅关闭**会话** |
| `0x05` | `PING` | 上位机 → 桥接器 | `req_id` | 心跳保活请求 |
| `0x06` | `PONG` | 桥接器 → 上位机 | `req_id` | 心跳保活应答 |
| `0x07` | `CMD_ACK` | 桥接器 → 上位机 | `req_id` / `transfer_id` | 通用命令确认或错误应答 |
| `0x08` | `SET_LOG_LEVEL` | 上位机 → 桥接器 | `req_id` | 设置 USB 日志上报级别 |
| `0x09` | `LOG` | 桥接器 → 上位机 | `0` | 非阻塞结构化业务日志事件 |
| `0x0A` | `GET_STATS` | 上位机 → 桥接器 | `req_id` | 按需拉取健康与射频快照 |
| `0x0B` | `STATS` | 桥接器 → 上位机 | `req_id` | 健康与射频快照应答 |
| `0x10` | `REFRESH_PEERS` | 上位机 → 桥接器 | `req_id` | 手动刷新**苹果设备**列表/重新查名 |
| `0x11` | `PEER_LIST` | 桥接器 → 上位机 | `0` | 可见**苹果设备**列表全量快照 |
| `0x20` | `RECV_BEGIN` | 桥接器 → 上位机 | `transfer_id` | 开始**接收**一份**归档** |
| `0x21` | `RECV_DATA` | 桥接器 → 上位机 | `transfer_id` | **归档**原始数据块 |
| `0x23` | `RECV_END` | 桥接器 → 上位机 | `transfer_id` | HTTP 上传体结束，请求核验提交 |
| `0x24` | `RECV_ACK` | 上位机 → 桥接器 | `transfer_id` | 接收提交或失败确认结果 |
| `0x25` | `RECV_ASK` | 桥接器 → 上位机 | `transfer_id` | 挂起入站 `/Ask`，请求接收授权 |
| `0x26` | `RECV_ASK_REPLY` | 上位机 → 桥接器 | `transfer_id` | 允许或拒绝此次接收 |
| `0x27` | `RECV_CREDIT` | 上位机 → 桥接器 | `transfer_id` | 累计已入队的接收数据帧数 |
| `0x30` | `SEND_START` | 上位机 → 桥接器 | `transfer_id` | 发起单文件**发送** |
| `0x31` | `SEND_STATE` | 桥接器 → 上位机 | `transfer_id` | **发送**阶段变化与终态通知 |
| `0x32` | `SEND_CREDIT` | 桥接器 → 上位机 | `transfer_id` | 累积可发送偏移窗口授权 |
| `0x33` | `SEND_DATA` | 上位机 → 桥接器 | `transfer_id` | 源文件数据块 |
| `0x34` | `SEND_END` | 上位机 → 桥接器 | `transfer_id` | 源文件数据发送完成 |
| `0x40` | `TRANSFER_ABORT` | 双向 | `transfer_id` | 中止活动**传输**（幂等） |

---

## 5. 逐消息载荷定义

### 5.1 会话与诊断（`0x01 .. 0x0B`）

#### `0x01 READY`（桥接器 → 上位机，2 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `proto_ver` | `u8` | 协议版本号，固定 `3` |
| 1 | 1 | `reset_reason` | `u8` | ESP-IDF `esp_reset_reason_t` 枚举值 |

#### `0x02 HELLO`（上位机 → 桥接器，4 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `proto_ver` | `u8` | 请求协议版本，固定 `3` |
| 1 | 1 | `mode` | `u8` | `0 = PROBE`（只读探测），`1 = OPEN`（建立/接管**会话**） |
| 2 | 1 | `log_level` | `u8` | `mode=OPEN` 时的初始 USB `LogLevel`（默认 `2=WARN`）；`PROBE` 时忽略 |
| 3 | 1 | `reserved` | `u8` | 置 `0` |

- 桥接器收到其他版本的 `HELLO` 时回 `CMD_ACK(UNSUPPORTED_VERSION)`，不建立会话。上位机收到其他版本的 `READY`、`HELLO_ACK` 或版本不支持应答时，停止连接并提示同时更新上位机和桥接器固件。版本检查依据 `proto_ver`，与固件发布版本字符串无关。
- `mode=PROBE` 不改动当前**会话**、**传输**或日志级别。
- `mode=OPEN` 重置任何残留旧会话（若有陈旧**传输**则中止清理），设定日志级别、开启**苹果设备**自动发现并重置保活计时器，回 `HELLO_ACK` 后立即推送一次最新 `PEER_LIST`。

#### `0x03 HELLO_ACK`（桥接器 → 上位机，变长 `20 + fw_ver_len + name_len` 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `proto_ver` | `u8` | 协议版本号，固定 `3` |
| 1 | 1 | `flags` | `u8` | `bit0 = session_active`（处理完本次 `HELLO` 后是否处于活动会话），其余位置零 |
| 2 | 2 | `max_payload` | `u16` | 单帧载荷字节上限（C5 为 `4096`） |
| 4 | 8 | `max_file_size` | `u64` | 单笔**传输**大小上限（C5 为 `1073741824`，即 1 GiB） |
| 12 | 6 | `awdl_mac` | `u8[6]` | **桥接器**自身的 AWDL MAC |
| 18 | 1 | `fw_ver_len` | `u8` | 固件版本字符串长度（`0..32`） |
| 19 | `fw_ver_len` | `fw_ver_utf8` | `u8[]` | 固件版本号（如 `"0.1.0"`） |
| `19+fw_ver_len` | 1 | `name_len` | `u8` | 显示名长度（`0..64`） |
| `20+fw_ver_len` | `name_len` | `name_utf8` | `u8[]` | AirDrop 显示名（如 `"ESP32-C5 AirDrop"`） |

#### `0x04 GOODBYE`（上位机 → 桥接器，0 字节）
- 无载荷，无需应答。**桥接器**收到后立刻关闭**会话**、中止任何活动**传输**、停止主动发现并拒绝后续入站 `/Ask` 与 `/Upload`（HTTP 503）；底层 AWDL 同步与本机 mDNS 通告保持常驻，使**桥接器**对附近**苹果设备**持续可见且重连后秒级可用。

#### `0x05 PING` / `0x06 PONG`（双向，4 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 4 | `client_ts_ms` | `u32` | **上位机**时间戳/令牌，`PONG` 原样回显 |

- 仅在活动**会话**下回复 `PONG`；若**桥接器**当前无活动**会话**（例如刚重启或已超时），则回复 `CMD_ACK(NO_SESSION)`，使**上位机**立刻感知会话失效。

#### `0x07 CMD_ACK`（桥接器 → 上位机，变长 `2 + detail_len` 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `status` | `u8` | `Status` 枚举（`0 = OK`） |
| 1 | 1 | `detail_len` | `u8` | 可选诊断文本长度（`0..128`，成功时通常为 `0`） |
| 2 | `detail_len` | `detail_utf8` | `u8[]` | 短错误原因文本 |

#### `0x08 SET_LOG_LEVEL`（上位机 → 桥接器，1 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `level` | `u8` | `LogLevel`（`0..4`） |

- 需活动**会话**，返回 `CMD_ACK`。

#### `0x09 LOG`（桥接器 → 上位机，变长 `8 + text_len` 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `level` | `u8` | `LogLevel`（`1..4`） |
| 1 | 1 | `module` | `u8` | `LogModule`（`0..5`） |
| 2 | 4 | `uptime_ms` | `u32` | **桥接器**启动后毫秒数 |
| 6 | 2 | `text_len` | `u16` | 日志正文长度（`0..256`） |
| 8 | `text_len` | `text_utf8` | `u8[]` | 纯 UTF-8 文本，不含 ANSI 转义与末尾换行 |

#### `0x0A GET_STATS`（上位机 → 桥接器，0 字节） → `0x0B STATS`（桥接器 → 上位机，40 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 4 | `uptime_ms` | `u32` | 运行毫秒数 |
| 4 | 4 | `free_internal_heap` | `u32` | 当前内部 RAM 空闲字节 |
| 8 | 4 | `min_internal_heap` | `u32` | 启动以来内部 RAM 历史低水位字节 |
| 12 | 4 | `free_psram` | `u32` | 当前 PSRAM 空闲字节 |
| 16 | 2 | `die_temp_c_x10` | `i16` | 芯片温度（0.1°C 单位；不可用时为 `-32768`） |
| 18 | 1 | `awdl_channel` | `u8` | 当前 AWDL 信道 |
| 19 | 1 | `awdl_synced` | `u8` | `0 = 未同步`，`1 = 已同步` |
| 20 | 1 | `peer_count` | `u8` | 当前可见**苹果设备**数量 |
| 21 | 1 | `active_transfer` | `u8` | `0 = 无`，`1 = 接收中`，`2 = 发送中` |
| 22 | 2 | `reserved` | `u16` | 置 `0` |
| 24 | 4 | `ucast_ok` | `u32` | AWDL 单播 ACK 成功累计 |
| 28 | 4 | `ucast_fail` | `u32` | AWDL 单播 ACK 失败累计 |
| 32 | 4 | `log_dropped` | `u32` | 因队列满/USB 忙丢弃的 `LOG` 帧累计 |
| 36 | 4 | `usb_crc_errors` | `u32` | 收到坏帧/CRC 失败累计 |

---

### 5.2 发现（`0x10 .. 0x11`）

#### `0x10 REFRESH_PEERS`（上位机 → 桥接器，1 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `flags` | `u8` | `bit0 = force_names`（1 表示忽略名称缓存强制重探可读名） |

- 需活动**会话**；若当前有活动**传输**返回 `CMD_ACK(BUSY)`，否则返回 `CMD_ACK(OK)` 并异步推送更新后的 `PEER_LIST`。

#### `0x11 PEER_LIST`（桥接器 → 上位机，变长）
| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `count` | `u8` | 设备条目数量（`0..16`） |
| `entries[count]` | 结构体数组 | 每项紧密拼接，见下表 |

单个 `entry` 布局（`9 + name_len` 字节）：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `mac` | `u8[6]` | **苹果设备**当前 AWDL MAC |
| `rssi` | `i8` | 最近一次观测信号强度（dBm） |
| `flags` | `u8` | `bit0 = LEGACY_AIRDROP`（`_airdrop._tcp`），`bit1 = PREPAIR`（`_appsvcprepair._tcp`） |
| `name_len` | `u8` | 可读名长度（`0..80`；UUID 主机名由**桥接器**过滤，未解出时为 `0`） |
| `name_utf8` | `u8[name_len]` | UTF-8 可读设备名 |

- **推送时机**：仅在 `HELLO(OPEN)` 建连后、可见集合增删、或某设备有效可读名变化时推送；**不**因 RSSI 波动或固定定时器周期性推送。

---

### 5.3 接收（`0x20 .. 0x27`）

#### `0x25 RECV_ASK`（桥接器 → 上位机，18 至 353 字节）

| 偏移 | 字段 | 类型 | 说明 |
| ---: | --- | --- | --- |
| 0 | `peer_mac` | `u8[6]` | 发送方 AWDL MAC，未知时全零 |
| 6 | `expected_files` | `u16` | 预计文件数，未知为零 |
| 8 | `expected_size` | `u64` | 预计原始文件总字节数，未知为零 |
| 16 | `sender_len` | `u8` | `0..80` |
| 17 | `sender_name` | `u8[sender_len]` | 根字典中的 `SenderComputerName` |
| `17+sender_len` | `primary_len` | `u8` | `0..255` |
| `18+sender_len` | `primary_name` | `u8[primary_len]` | `Files[0].FileName` |

桥接器在活动会话中为入站 `/Ask` 占用唯一传输槽，分配 `0x80000001..0xFFFFFFFF` 内的编号并挂起 HTTP 响应。桥接器在 64 KiB 的 PSRAM 缓冲和有界解析预算内尽力读取元数据。缺失或无法解析的名称用空字符串，超长名称按整 UTF-8 码点截断，跳过 `FileIcon`。即使元数据为空，仍须通过授权。

#### `0x26 RECV_ASK_REPLY`（上位机 → 桥接器，1 字节）

载荷只有 `decision`（`u8`），`0 = REJECT`，`1 = ACCEPT`。其他值或长度无效。上位机回送同一 `header.id`。手动或自动接受策略由上位机持有。

- 允许后，桥接器向苹果设备返回包含身份 plist 的 HTTP 200，保留同一会话代际、同一来源 IPv6 地址的 30 秒预约。匹配的 `/Upload` 复用原编号进入 `RECV_BEGIN`。预约到期释放槽位并发送 `TRANSFER_ABORT(TIMEOUT)`。
- 拒绝后，桥接器返回 HTTP 401 并关闭连接。等待 60 秒超时同样返回 401，并向上位机发送 `TRANSFER_ABORT(TIMEOUT)`。等待期间发送方断连则发送 `TRANSFER_ABORT(ABORTED)`。上述路径均释放槽位。
- 等待期间独立心跳照常处理，并发的 `/Ask`、`/Upload` 返回 HTTP 503，`SEND_START`、`REFRESH_PEERS` 返回 `BUSY`。未取得匹配预约的 `/Upload` 返回 HTTP 503 并关闭连接。

#### `0x20 RECV_BEGIN`（桥接器 → 上位机，24 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 6 | `peer_mac` | `u8[6]` | 发送方**苹果设备** MAC（由 TCP IPv6 EUI-64 还原；未知置全 0） |
| 6 | 2 | `expected_files` | `u16` | 从 `/Ask` 的 `Files` 提取的预计文件个数（未知时为 `0`） |
| 8 | 8 | `content_length` | `u64` | HTTP `Content-Length`；chunked 传输未知总长时为 `0` |
| 16 | 8 | `expected_size` | `u64` | 从 `/Ask` 的 `Files[].FileSize` 求和得到的预计原始文件总字节数（未知为 `0`） |

- 上位机以会话代际与 `transfer_id` 关联先前获准的请求，在进度显示中沿用其发送方与首个文件名。
- 当 `content_length == 0` 且 `expected_size > 0` 时，**上位机**可用 `expected_size` 展示参考总大小与进度（注意其为原始文件总长，与压缩后的**归档**流字节数可能存在压缩率差异，提交前进度应封顶至 99%）。

#### `0x21 RECV_DATA`（桥接器 → 上位机，`1..max_payload` 字节）
- 原始**归档**（dvzip/gzip + CPIO）字节流，严格保序。

#### `0x27 RECV_CREDIT`（上位机 → 桥接器，4 字节）

| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 4 | `received_frames` | `u32` | 本笔传输中已通过帧校验并进入上位机接收队列的 `RECV_DATA` 累计帧数 |

- 每笔接收的窗口固定为 4 帧，双方从 0 开始计数。长短数据帧均计 1 帧。桥接器仅在 `sent_frames - received_frames < 4` 时发送下一帧，成功写入 USB 发送队列才增加 `sent_frames`。
- 上位机每入队 2 帧回报一次累计值（2、4、6……），无需等待解压或写盘。桥接器仅接受当前传输的递增值，忽略重复、倒退、超过已发送帧数或传输结束后抵达的额度。
- 窗口耗尽且有数据待发时，桥接器暂停转发，连续 15 秒没有有效额度则中止传输。控制帧不占用窗口，尾帧无需单独补额度。`RECV_END` 与主动提交均无需等待窗口清空。最终提交仍由 `RECV_ACK` 和归档校验决定。

#### `0x23 RECV_END`（桥接器 → 上位机，12 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 8 | `total_bytes` | `u64` | 累计已发送的 `RECV_DATA` 净字节数 |
| 8 | 4 | `crc32` | `u32` | 累计所有 `RECV_DATA` 载荷的 IEEE CRC-32 |

- 当 HTTP 上传体正常结束（收到 chunked `0\r\n\r\n` 或读满 `Content-Length`）且**上位机**尚未主动提交时，**桥接器**排空缓冲并发送 `RECV_END`。**上位机**核验字节数与 CRC-32、确认**归档**完整后原子发布文件并回复 `RECV_ACK`。

#### `0x24 RECV_ACK`（上位机 → 桥接器，8 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `flags` | `u8` | 保留字段，必须置 `0` |
| 1 | 1 | `status` | `u8` | `OK` / `CRC_ERROR` / `STORAGE_ERROR` 等 |
| 2 | 2 | `file_count` | `u16` | 已发布的文件个数（失败时为 `0`） |
| 4 | 4 | `crc32` | `u32` | 回显本次核验的**归档** CRC-32 |

- **上位机**在流式解码 chunked 上传（`content_length == 0`）时，一旦读到合法 CPIO `TRAILER!!!` 且当前压缩块/gzip 流校验通过，可不等待 `RECV_END`，直接原子发布文件并主动发送 `RECV_ACK(OK)`（若写串口失败则回滚已发布文件）；**桥接器**核对已转发字节与 `crc32` 一致后立刻停止等待后续 HTTP 数据并返回 HTTP `200 OK`（`Connection: close`）。流式解码中途发现坏校验、非法路径或磁盘错误时，同样可立即发送失败 `RECV_ACK` 提前中止上传。
- 定长上传（`content_length > 0`）须等 `RECV_END` 校验总长与 CRC-32 后再发布并回复 `RECV_ACK`。

---

### 5.4 发送（`0x30 .. 0x34`）

#### `0x30 SEND_START`（上位机 → 桥接器，变长 `18 + filename_len` 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 6 | `target_mac` | `u8[6]` | 目标**苹果设备** AWDL MAC（**桥接器**自行派生 EUI-64 IPv6） |
| 6 | 2 | `port` | `u16` | 目标 AirDrop TCP 端口（`0` 表示默认 `8770`） |
| 8 | 8 | `file_size` | `u64` | 待发送源文件精确字节数（`1 .. max_file_size`） |
| 16 | 2 | `filename_len` | `u16` | 文件名长度（`1 .. 255`） |
| 18 | `filename_len` | `filename_utf8` | `u8[]` | UTF-8 basename（禁止 `/`、`\`、`\0`、`.`、`..`） |

- **桥接器**同步检查会话状态、互斥锁、大小与文件名合法性，立刻回复 `CMD_ACK(id=transfer_id)`；若返回 `OK`，则转入异步发送流程并按阶段推送 `SEND_STATE`。

#### `0x31 SEND_STATE`（桥接器 → 上位机，2 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `state` | `u8` | `1=WAKING`, `2=CONNECTING`, `3=WAITING_ACCEPT`, `4=TRANSFERRING`, `5=DONE`, `6=FAILED` |
| 1 | 1 | `reason` | `u8` | 非终态与 `DONE` 为 `0 (OK)`；`FAILED` 时填 `Status` 错误码 |

- `WAKING` 为按需触发的可选阶段：**桥接器**先尝试短时直连目标 TCP 端口（约 `1.5 s`），若端口已就绪则跳过 `WAKING` 直接进入 `CONNECTING`；仅当直连被拒或超时时才上报 `WAKING`、启动 BLE 匿名唤醒并轮询端口（最长 `30 s`），就绪后立即释放蓝牙控制器。

#### `0x32 SEND_CREDIT`（桥接器 → 上位机，16 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 8 | `allow_offset` | `u64` | 累积允许发送到的文件字节偏移上限（单调不减，最大为 `file_size`） |
| 8 | 8 | `consumed_bytes` | `u64` | **桥接器**实际已交给无线 TLS 发送的源文件净字节数（单调不减，最大为 `file_size`） |

- 典型窗口参数：C5 持有 128 KiB PSRAM 流缓冲，进入 `TRANSFERRING` 后首授 `allow_offset = min(65536, file_size), consumed_bytes = 0`；后续每经无线 TLS 消费满 32 KiB 推送一次 `allow_offset = min(consumed + 65536, file_size), consumed_bytes = consumed`，保持双块流水线零气泡吞吐，同时保证 USB OUT 端点永不阻塞控制帧。
- 当 `allow_offset` 已达 `file_size` 后，无线排空最后 64 KiB 缓冲期间仍继续按批次（以及全部写完无线 TLS 时）推送 `SEND_CREDIT(file_size, consumed_bytes)`，使**上位机**准确展示真实无线**发送**进度与实时速率。

#### `0x33 SEND_DATA`（上位机 → 桥接器，`1..max_payload` 字节）
- 严格按文件偏移顺序发送的源文件净字节；任意时刻已发总字节数不得超过最新收到的 `SEND_CREDIT.allow_offset`。

#### `0x34 SEND_END`（上位机 → 桥接器，12 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 8 | `total_bytes` | `u64` | 必须等于 `SEND_START.file_size` |
| 8 | 4 | `crc32` | `u32` | 整份源文件的 IEEE CRC-32 |

- **上位机**发完 `SEND_END` 仅表示源文件已交给**桥接器**，最终成功必须以收到 `SEND_STATE(DONE)` 为准。

---

### 5.5 通用中止（`0x40`）

#### `0x40 TRANSFER_ABORT`（双向，1 字节）
| 偏移 | 字节 | 字段 | 类型 | 说明 |
| ---: | ---: | --- | --- | --- |
| 0 | 1 | `reason` | `u8` | 中止原因（`Status` 枚举，通常为 `ABORTED`、`CRC_ERROR`、`STORAGE_ERROR`） |

- 幂等通知，无需回复 `CMD_ACK`。若 `header.id` 不匹配当前活动**传输**，接收方直接忽略。
- **上位机**取消**发送**后，**桥接器**清理 TLS/BLE 资源并发送终态 `SEND_STATE(FAILED, ABORTED)`。

---

## 6. 核心交互时序

### 6.1 串口探测、会话建立与心跳保活

```mermaid
sequenceDiagram
    participant H as 上位机
    participant B as 桥接器 (ESP32-C5)

    Note over B: 上电启动完成
    B-->>H: READY(proto=3, reset_reason)

    Note over H: 多串口并行探测 (VID 303A)
    H->>B: HELLO(id=1, proto=3, PROBE)
    B-->>H: HELLO_ACK(id=1, max_payload=4096, max_file_size=1GiB, name, mac)

    Note over H: 选定端口，正式建立会话
    H->>B: HELLO(id=2, proto=3, OPEN, log_level=WARN)
    B-->>H: HELLO_ACK(id=2, session_active=1)
    B-->>H: PEER_LIST(count, entries...)

    loop 每 5 秒 (独立协程，不阻塞于解压/磁盘 IO)
        H->>B: PING(id=n, ts)
        B-->>H: PONG(id=n, ts)
    end

    Note over H: 优雅退出
    H->>B: GOODBYE(id=m)
```

### 6.2 接收流程（流式解码与主动提交）

```mermaid
sequenceDiagram
    participant A as 苹果设备
    participant B as 桥接器
    participant H as 上位机

    A->>B: POST /Ask (TLS)
    Note over B: 活动会话占用空闲传输槽，无会话或槽忙返回 503
    B->>H: RECV_ASK(id=0x80000001, 来源、文件数、大小、发送方和主文件名)
    Note over B,H: 等待授权期间独立 PING / PONG 保持畅通
    break 拒绝或 60 秒超时
        Note over B,H: 手动拒绝发 RECV_ASK_REPLY(REJECT)，超时由桥接器发 TRANSFER_ABORT(TIMEOUT)
        B-->>A: HTTP 401，关闭连接，释放槽位
    end
    break 发送方在等待中断连
        B-->>H: TRANSFER_ABORT(ABORTED)，释放槽位
    end
    H-->>B: RECV_ASK_REPLY(id=0x80000001, ACCEPT)
    B-->>A: HTTP 200 OK (身份 plist)
    Note over A,B: 同一来源须在 30 秒内开始上传
    A->>B: POST /Upload (dvzip/gzip + CPIO 流)
    B->>H: RECV_BEGIN(id=0x80000001, peer_mac, expected_files, content_length, expected_size)

    loop 流式转发与边收边解
        B->>H: RECV_DATA(id=0x80000001, <=4096B)
        opt 每累计 2 帧入队
            H-->>B: RECV_CREDIT(id=0x80000001, received_frames)
        end
        Note over H: 流式解压到输出目录隐藏暂存目录（期间独立心跳照常发送）
    end

    alt chunked 且上位机先解码到 CPIO TRAILER!!!（如 iPhone 省略 0\r\n\r\n）
        Note over H: 校验压缩块完整并原子发布文件
        H-->>B: RECV_ACK(id=0x80000001, flags=0, OK, file_count, crc32)
        B-->>A: HTTP 200 OK (Connection: close)
    else HTTP 收到 0\r\n\r\n 或读满 Content-Length
        B->>H: RECV_END(id=0x80000001, total_bytes, crc32)
        Note over H: 校验总长/CRC 并原子发布文件
        H-->>B: RECV_ACK(id=0x80000001, flags=0, OK, file_count, crc32)
        B-->>A: HTTP 200 OK
    end
```

### 6.3 发送流程（含滑动信用窗口与随时取消）

```mermaid
sequenceDiagram
    participant H as 上位机
    participant B as 桥接器
    participant A as 苹果设备

    H->>B: SEND_START(id=10, target_mac, port=0, file_size, filename)
    B-->>H: CMD_ACK(id=10, OK)

    opt 目标 TCP 端口未就绪（短时直连被拒或超时）
        B-->>H: SEND_STATE(id=10, WAKING)
        Note over B: BLE 匿名唤醒 + 轮询接收端口就绪后释放蓝牙
    end
    B-->>H: SEND_STATE(id=10, CONNECTING)
    Note over B: TCP/TLS + /Discover
    B-->>H: SEND_STATE(id=10, WAITING_ACCEPT)
    B->>A: POST /Ask
    A-->>B: HTTP 200 OK (用户点击接受)

    B-->>H: SEND_STATE(id=10, TRANSFERRING)
    B-->>H: SEND_CREDIT(id=10, allow_offset=65536, consumed_bytes=0)

    loop 直到发完 file_size (随时可穿插 PING 或 TRANSFER_ABORT)
        H->>B: SEND_DATA(id=10, <=4096B)
        B->>A: 流式打包 CPIO + DVZip -> POST /Upload
        B-->>H: SEND_CREDIT(id=10, allow_offset=consumed+65536, consumed_bytes=consumed)
    end

    H->>B: SEND_END(id=10, total_bytes, crc32)
    Note over B: 核验 CRC32，发送 CPIO trailer 与 HTTP 结束块
    A-->>B: HTTP 200 OK
    B-->>H: SEND_STATE(id=10, DONE, OK)
```

---

## 7. 超时与健壮性边界

| 项目 | 建议值 | 说明 |
| --- | ---: | --- |
| **上位机** `HELLO(PROBE)` 单口超时 | `800 ms` | 多端口并行探测，总预算 `3 s` |
| **上位机** `HELLO(OPEN)` / 普通命令超时 | `3 s` | `SET_LOG_LEVEL`、`GET_STATS`、`REFRESH_PEERS`、`SEND_START` |
| **上位机** `PING` 周期 | `5 s` | 必须由独立线程/协程执行，不得被解压或磁盘 IO 阻塞 |
| **桥接器** 会话失活超时 | `15 s` | 连续 15 秒未收到任何合法帧，自动关闭会话并中止活动传输 |
| **上位机** 链路失活超时 | `15 s` | 连续 15 秒未收到任何合法帧或 `PONG`，判定桥接器断开 |
| **桥接器** 等待入站授权决策 | `60 s` | 超时拒绝，释放传输槽并通知上位机 |
| **桥接器** 等待已授权的上传 | `30 s` | 接受后仅允许同来源和同会话的上传 |
| **桥接器** 等待 `RECV_CREDIT` | `15 s` | 有数据待发且窗口已满时计时，心跳不延长等待 |
| **桥接器** 等待 `RECV_ACK` 总上限 | `120 s` | 受 15 秒心跳保活约束：上位机存活解压大文件可等至 120 秒，崩溃则在 15 秒内中止 |
| **桥接器** 发送 `/Ask` 等待接受上限 | `90 s` | 等待期间上位机可随时发 `TRANSFER_ABORT` 取消 |
| **桥接器** 等待 `SEND_DATA` 停滞超时 | `15 s` | 有未消费信用额度却连续 15 秒无新数据到达则中止 |

---

## 8. 桥接器日志上报架构

固件业务模块统一调用单入口日志宏 `AD_LOGE / AD_LOGW / AD_LOGI / AD_LOGD(module, fmt, ...)`：

```mermaid
flowchart LR
    Code["业务模块 AD_LOG*(mod, fmt)"] --> UART["UART0 (ESP_LOG 全量原始日志)"]
    Code --> Filter{"level <= usb_log_level?"}
    Filter -- 否 --> DropSilent["忽略"]
    Filter -- 是 --> Queue["非阻塞有界队列 (例如 16 条 × 256B)"]
    Queue -- 队列满 --> Count["log_dropped++ (绝不阻塞)"]
    Queue -- 出队 --> Frame["封装 0x09 LOG 帧经 USB 上报"]
    IDF["ESP-IDF 底层 (Wi-Fi / lwIP / BT / mbedTLS)"] --> UART
```

- **默认级别为 `WARN`**，正常运行与文件传输期间 USB 通道零周期统计刷屏、几乎零日志噪音。
- 业务状态变化（发现、接收、发送进度与终态）完全由结构化协议帧驱动，不依赖日志文本解析。
- 排查问题时，**上位机**可随时下发 `SET_LOG_LEVEL(INFO/DEBUG)` 与 `GET_STATS` 获取诊断信息，排障结束后切回 `WARN` 或 `OFF`。
