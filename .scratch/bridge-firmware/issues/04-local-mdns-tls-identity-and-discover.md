# 04: 本机 mDNS 通告、独立 TLS 身份与 `/Discover` 可见性闭环

**What to build:** 实现常驻本机 `_airdrop._tcp.local` mDNS 服务通告与单播/多播查询应答、独立 TLS 身份提供模块（v1 构建期通过 ESP-IDF 内置 Python 本地生成不入库的自签名 RSA-2048 证书，零明文私钥提交进仓库）以及 IPv6 TCP 8770 端口双连接 TLS/HTTP 服务端，完整处理 `/Discover` 并返回构建期生成的 binary plist（显示名与固件版本可经 Kconfig 配置），同时对无活动**会话**时到达的 `/Ask` 与 `/Upload` 统一返回 HTTP 503；烧录后在附近真实**苹果设备**的隔空投送界面中可稳定看到**桥接器**，且未连接**上位机**时尝试投送会被干净拒绝。

**Blocked by:** 03: ESP32-C5 AWDL 三信道无线引擎与 IPv6 网卡桥接

**Status:** resolved

- [x] 构建流程通过 ESP-IDF 内置 Python 自动生成本地自签名 RSA-2048 证书并由 `.gitignore` 忽略，仓库内不保存任何明文私钥；TLS 身份加载封装在独立只读接口之后，便于后续替换为首次启动 NVS 自生成
- [x] 本机 mDNS 响应器持续通告 `_airdrop._tcp.local`（PTR/SRV/TXT/AAAA/NSEC，端口 8770）并响应来自**苹果设备**的查询，无**会话**时保持常驻可见
- [x] 8770 端口 TLS/HTTP 服务端支持 2 路并发连接与 keep-alive，正确响应 `POST /Discover` 返回包含 Kconfig 配置显示名与 `ReceiverMediaCapabilities`（plist data 类型）的 binary plist；对无活动**会话**时的 `POST /Ask` 与 `POST /Upload` 均返回 HTTP 503
- [x] 实机验收：在无**会话**与活动**会话**状态下，附近真实**苹果设备**打开隔空投送面板均能稳定列出 `"ESP32-C5 AirDrop"`（与 `HELLO_ACK.name_utf8` 一致）；无**会话**状态下点击向**桥接器**发送文件会被 HTTP 503 拒绝且**桥接器**不崩溃、不泄漏 TLS 内存

## Answer

- 2026-12-05，工单 03 固件 `937d5f9` 在 Mac mini 的 `awdl0` 上拒绝 TCP 8770 连接。原生分享面板等待 35 秒，未出现桥接器名称。
- ESP-IDF v6.1 编译的验收镜像为 1,018,640 字节，SHA-256 为 `20fc1654c303ff6280a28499cf2413aac27e5842f23314ffc27bdc5d6a784920`。构建目录持有自签名 RSA-2048 身份。增量构建复用密钥，新的构建目录独立生成密钥。编译时从 Kconfig 将名称和版本写入响应，媒体能力保留为 binary plist 的 data 字段。
- Mac mini 从真实 AWDL 查询到 `esp32-dc62a6.local`、端口 8770 和 TXT `flags=1019`。在活动会话及关闭会话后，原生分享面板连续四次采样均显示 `ESP32-C5 AirDrop`，每组跨约 3.6 秒。
- 在无会话、活动会话和 GOODBYE 后三个阶段，Mac 同时保持两条 TLS 连接，收到相同证书，并从两条连接读取名称与 `HELLO_ACK` 一致的有效 `/Discover`。同一连接的分块请求、trailer 与紧接其后的下一次请求均成功。无会话时，带 `Expect: 100-continue` 的 `/Ask`、`/Upload` 都在发送请求体前收到 503。原生分享面板点击桥接器后显示等待，Mac 的 `sharingd` 记录了 HTTP 503。
- 多轮连接关闭后的内部堆空闲量回到 129,203 字节，最低为 77,636 字节，点击后观测到运行时间 90,128 毫秒，PSRAM 空闲 8,021,232 字节，USB 坏帧和日志丢弃计数都是 0。主机 CTest 4/4、ESP-IDF Python 回归 16/16。复现命令见 [实机开发与自动化测试环境说明](../../../docs/testing-env.md)。
