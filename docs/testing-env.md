# 实机开发与自动化测试环境说明

本文记录本仓库实机编译、烧录与 AirDrop 端到端自动化验证的当前环境现状（核查日期：**2026-12-05**），供新会话直接复用，避免重复摸排或误操作无关硬件。

所有领域词汇沿用 [GLOSSARY.md](../GLOSSARY.md)，通信协议以 [protocol.md](protocol.md) 为准。

---

## 1. Windows 开发机与 ESP-IDF 工具链

| 项目 | 当前实测路径 / 版本 |
| --- | --- |
| ESP-IDF SDK | `D:\SDK\ESP32\v6.1\.espressif\v6.1\esp-idf`（`v6.1`） |
| 工具根目录（`IDF_TOOLS_PATH`） | `C:\Espressif\tools` |
| PowerShell 一键激活脚本 | `C:\Espressif\tools\Microsoft.v6.1.PowerShell_profile.ps1` |
| 编译器 / 烧录工具 | `riscv32-esp-elf-g++ 15.2.0`、`esptool v5.5.0` |
| 内置 Python 虚拟环境 | `C:\Espressif\tools\python\v6.1\venv\Scripts\python.exe` |
| 已内置关键 Python 包 | `pyserial 3.5`、`cryptography 48.0.1` |

PowerShell 命令行编译/烧录前先激活环境：

```powershell
. "C:\Espressif\tools\Microsoft.v6.1.PowerShell_profile.ps1"
idf.py build
idf.py -p COM9 flash
```

Python 协议脚手架、串口回归与构建期证书生成脚本可直接复用上述内置 Python 虚拟环境，无需向系统 Python 额外安装包。

---

## 2. 桥接器硬件与串口约定

当前仅连接一块目标 **桥接器**（ESP32-C5）：

| 端口 | 状态 | 硬件标识 | 说明 |
| --- | --- | --- | --- |
| `COM9` | **目标桥接器** | `USB VID:PID=303A:1001`，`SER=10:BD:A3:DC:62:FC` | ESP32-C5HR8（16 MiB Flash / 8 MiB QUAD PSRAM），原生 USB Serial/JTAG，派生 AWDL MAC `12:BD:A3:DC:62:A6` |
| `COM3` | **禁止操作** | `USB VID:PID=043E:9A39`，`SER=310NTEP00180` | 无关外设，严禁探测、打开或烧录 |

串口操作铁律：
- COM 号在重新插拔或换口后可能变化，脚本应始终优先核对 `VID:PID=303A:1001` 与序列号 `10:BD:A3:DC:62:FC`。
- **上位机**或测试脚本打开串口必须保持 `DTR=false, RTS=false`，避免触发 ESP32-C5 复位。
- 同一串口同一时刻只能由一个进程独占，烧录或跑测试前必须先关闭其他占用该口的脚本或监视器。
- 按 [ADR-0001](adr/0001-stateless-usb-binary-bridge.md)，原生 USB 专用于 v1 二进制协议；底层 `ESP_LOG` 与崩溃栈输出到 UART0。

---

## 3. 苹果设备测试端（仅一台 Mac mini 可用）

当前局域网内仅有**一台 Mac mini** 作为远端 **苹果设备** 测试节点在线（无第二台 MacBook Air，无自动化的 iPhone）。

### 3.1 当前实测状态（2026-12-05）

| 项目 | 实测值 | 备注 |
| --- | --- | --- |
| 主机名 / 机型 | `yecaodeMac-mini.local` / `Macmini9,1` | SSH 用户 `curtion` |
| 系统版本 | macOS `27.2.1`（`26B131`） | 已支持 `Python 3.9.6`、`Apple clang 21.0.0`、`dns-sd` |
| 局域网 IP | `10.10.10.147`（Windows 本机以太网 `10.10.10.112/24`） | **DHCP IP 可能变动**（旧记录曾为 `10.10.10.174`） |
| `awdl0` 接口 | `status: active`，当前 MAC `5e:e3:91:e4:4e:37`，`scopeid 14` | macOS 随机生成 `awdl0` MAC 且会轮换，**严禁硬编码**，每次测试动态读取 |
| `sharingd` 状态 | `DiscoverableMode = Everyone`，监听 IPv6 `TCP *:8770 (LISTEN)` | 传统 AirDrop 接收端口当前常开 |
| Peekaboo 桌面 Bridge | 运行中（`~/Applications/Peekaboo.app`，`4.9.6`） | Socket：`~/Library/Application Support/Peekaboo/bridge.sock` 握手正常 |
| Peekaboo 授权状态 | `accessibility=true`、`postEvent=true`、`screenRecording=true` | `appleScript=false`（原生自动化不依赖 AppleScript） |
| 已部署的 Mac 侧原生组件 | `~/.local/share/esp32-awdl-native/` | 含已编译的 `AWDLNativeTest.app`、`peekaboo-4.9.5/peekaboo` CLI 及历史 Mac 侧触发/接受/协议夹具脚本 |

### 3.2 SSH 严格身份校验与动态定位

本机 `~/.ssh/known_hosts` 中当前仍以历史 IP `10.10.10.174` 保存了这台 Mac mini 的 ECDSA 主机公钥（指纹 `SHA256:M2wx6l3UeAnUkp2JHhFulLx7NIBDUvociwHzXIYEQtc`），经核对与当前 `10.10.10.147` 完全一致。

- 免密 SSH 连接示例（不关闭主机密钥校验）：

  ```powershell
  ssh.exe -T -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=yes `
      -o HostKeyAlias=10.10.10.174 -o HostKeyAlgorithms=ecdsa-sha2-nistp256 `
      curtion@10.10.10.147 'hostname; ifconfig awdl0'
  ```

- 若未来 Mac mini 的 DHCP IP 再次变化，可在 Windows 以太网接口（`10.10.10.112`）向 `224.0.0.251:5353` 发送 `_ssh._tcp.local` PTR 查询定位 `yecaodeMac-mini.local` 的最新 IPv4，再按同一 ECDSA 指纹校验后连接。
- 严禁禁用 SSH host key 校验，也不应将密码或私钥写入文档或脚本。

### 3.3 复用 Mac 侧工具的注意事项

- Mac mini 上 `~/.local/share/esp32-awdl-native/` 中保留的 `native_airdrop_automation.py`、`native_airdrop_receiver.py`、`send_to_esp32.py` 原本配套旧仓库 `D:\Code\esp32-awdl` 的旧串口文本协议。
- 在本仓库中，**桥接器**一侧始终由本仓库新编写的 Python v1 二进制协议脚手架驱动；Mac mini 一侧可直接调用其原生触发工具（`AWDLNativeTest.app` + `peekaboo`）、Finder 接受观察逻辑、独立 `awdl0` TLS 协议夹具（用于可控复现缺 HTTP chunked 结束块触发 `RECV_PROBE` 与无**会话** HTTP 503 校验）以及 `dns-sd -includeAWDL` 发现核查。
- 验证**发送**落盘时必须使用唯一随机文件名，不得覆盖 Mac mini `~/Downloads` 中的已有文件；测试结束后停止自己启动的临时采集/监听进程并释放串口。

---
