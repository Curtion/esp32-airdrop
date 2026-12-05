# 04: 本机 mDNS 通告、独立 TLS 身份与 `/Discover` 可见性闭环

**What to build:** 实现常驻本机 `_airdrop._tcp.local` mDNS 服务通告与单播/多播查询应答、独立 TLS 身份提供模块（v1 构建期通过 ESP-IDF 内置 Python 本地生成不入库的自签名 RSA-2048 证书，零明文私钥提交进仓库）以及 IPv6 TCP 8770 端口双连接 TLS/HTTP 服务端，完整处理 `/Discover` 并返回构建期生成的 binary plist（显示名与固件版本可经 Kconfig 配置），同时对无活动**会话**时到达的 `/Ask` 与 `/Upload` 统一返回 HTTP 503；烧录后在附近真实**苹果设备**的隔空投送界面中可稳定看到**桥接器**，且未连接**上位机**时尝试投送会被干净拒绝。

**Blocked by:** 03: ESP32-C5 AWDL 三信道无线引擎与 IPv6 网卡桥接

**Status:** ready-for-agent

- [ ] 构建流程通过 ESP-IDF 内置 Python 自动生成本地自签名 RSA-2048 证书并由 `.gitignore` 忽略，仓库内不保存任何明文私钥；TLS 身份加载封装在独立只读接口之后，便于后续替换为首次启动 NVS 自生成
- [ ] 本机 mDNS 响应器持续通告 `_airdrop._tcp.local`（PTR/SRV/TXT/AAAA/NSEC，端口 8770）并响应来自**苹果设备**的查询，无**会话**时保持常驻可见
- [ ] 8770 端口 TLS/HTTP 服务端支持 2 路并发连接与 keep-alive，正确响应 `POST /Discover` 返回包含 Kconfig 配置显示名与 `ReceiverMediaCapabilities`（plist data 类型）的 binary plist；对无活动**会话**时的 `POST /Ask` 与 `POST /Upload` 均返回 HTTP 503
- [ ] 实机验收：在无**会话**与活动**会话**状态下，附近真实**苹果设备**打开隔空投送面板均能稳定列出 `"ESP32-C5 AirDrop"`（与 `HELLO_ACK.name_utf8` 一致）；无**会话**状态下点击向**桥接器**发送文件会被 HTTP 503 拒绝且**桥接器**不崩溃、不泄漏 TLS 内存
