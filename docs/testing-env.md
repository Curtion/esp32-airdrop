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

### 1.1 构建 AES 加速对照镜像

常规构建默认开启 `CONFIG_BRIDGE_AES_GCM_ACCEL`。可在 `idf.py menuconfig` 的 **AirDrop bridge** 菜单切换。做性能对照时，在已激活 ESP-IDF 的仓库根目录使用新的构建目录，以下命令保留两份镜像并复用同一 TLS 身份。

```powershell
$pair = Join-Path $PWD 'build/validation10'
$on = Join-Path $pair 'on'
$off = Join-Path $pair 'off'
New-Item -ItemType Directory -Force $pair | Out-Null
'# CONFIG_BRIDGE_AES_GCM_ACCEL is not set' | Set-Content "$pair/off.defaults" -Encoding ascii
idf.py -B $on -D IDF_TARGET=esp32c5 -D "SDKCONFIG=$on/sdkconfig" build
$assets = 'esp-idf/main/bridge_airdrop_assets'
New-Item -ItemType Directory -Force "$off/$assets" | Out-Null
Copy-Item "$on/$assets/bridge_certificate.der","$on/$assets/bridge_private_key.der" "$off/$assets/"
idf.py -B $off -D IDF_TARGET=esp32c5 -D "SDKCONFIG=$off/sdkconfig" -D "SDKCONFIG_DEFAULTS=sdkconfig.defaults;$pair/off.defaults" build
```

两份 `config/sdkconfig.json` 应仅有 `BRIDGE_AES_GCM_ACCEL` 一项不同。开启镜像的 `esp32-airdrop.map` 中，`__wrap_esp_aes_gcm_crypt_and_tag`、`__wrap_esp_aes_gcm_auth_decrypt` 和 `__wrap_esp_aes_crypt_cbc` 来自 `main/aes_accel.cpp`；关闭镜像的三个 AES 入口都来自 ESP-IDF。记录每份 `esp32-airdrop.bin` 的 SHA-256 以对应实机轮次。

### 1.2 构建 Windows 上位机

在 `pc/` 目录运行。首次构建时安装与 `go.mod` 版本一致的 MyGo CLI。

```powershell
$mygoVersion = go list -m -f '{{.Version}}' github.com/egoist/mygo
go install "github.com/egoist/mygo/cmd/mygo@$mygoVersion"
mygo build -platform windows/amd64 -skip-installer
```

成品位于 `build/pc-host/windows-amd64/esp32-airdrop.exe`（相对仓库根目录）。MyGo 将 `pc/assets/app.png` 转成多尺寸 Windows 图标并嵌入 EXE。托盘使用 `pc/tray.png`。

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

### 2.1 USB v1 探测与会话回归

在仓库根目录激活上述 ESP-IDF 环境后运行。默认按本机目标桥接器的 USB 标识和序列号匹配端口；多块桥接器可用多个 `--serial` 参数指定序列号并行探测。

```powershell
python -m tools.bridge_cli probe
python -m tools.bridge_cli shell
python -m tools.check_usb_session
python -m unittest discover -s tests -p test_bridge_host.py
```

交互命令 `info` 查看能力，`ping` 检查时间戳回显，`quit` 发送 `GOODBYE` 并释放串口。实机会话回归约需 35 秒，包含独立心跳与失活超时等待。启动事件只在复位后发送一次；需要验收 `READY` 时，在启动窗口运行 `python -m tools.check_usb_session --require-ready`。

在交互 CLI 中输入 `log DEBUG` 后再输入 `ping`，可同时看到 `PONG` 和包含运行毫秒数、级别、模块及正文的实时日志。`log WARN` 恢复默认级别，`log OFF` 关闭 USB 日志。`stats` 拉取一次内存、芯片温度、无线状态和累计计数。协议层也支持在未开启会话时独立发送 `GET_STATS`。

运行 `python -m tools.check_usb_diagnostics` 可验证日志过滤、坏 CRC 计数和队列溢出。脚本在 `DEBUG` 级别集中发送 256 个合法 `PING`，核对每个 `PONG` 的编号与载荷，并检查实收日志条数加上 `log_dropped` 增量是否等于请求数。

### 2.2 在桥接器上运行 Unity

`tests/on_device` 是独立的 ESP-IDF 测试应用。现场使用 ROM 下载器将镜像临时加载到 RAM，Flash 中保留当前生产固件，硬复位后自动回到该固件。在仓库根目录激活 ESP-IDF，按 §2 核对桥接器端口后运行下列命令。

```powershell
$app = (Resolve-Path 'tests/on_device').Path
$r = Join-Path $PWD 'build/validation10/unity-ram-root'
New-Item -ItemType Directory -Force $r | Out-Null
@('CONFIG_APP_BUILD_TYPE_RAM=y', 'CONFIG_APP_BUILD_TYPE_PURE_RAM_APP=n') |
    Set-Content "$r/sdkconfig.ram.defaults" -Encoding ascii
idf.py -C "$app" -B "$r" -D "SDKCONFIG=$r/sdkconfig.ram" -D "SDKCONFIG_DEFAULTS=$app/sdkconfig.defaults;$r/sdkconfig.ram.defaults" build
if ($LASTEXITCODE) { throw 'Unity 构建失败' }
try {
    python -m esptool --chip esp32c5 --port COM9 --before default-reset --no-stub load-ram "$r/bridge_unity.bin"
    if ($LASTEXITCODE) { throw 'Unity RAM 加载失败' }
    Start-Sleep -Seconds 3  # 等待 Windows 重新枚举 USB 串口
    python -m tools.check_unity --port COM9
    if ($LASTEXITCODE) { throw 'Unity 回归失败' }
} finally {
    python -m esptool --chip esp32c5 --port COM9 --before default-reset --after hard-reset --no-stub read-mac
    if ($LASTEXITCODE) { throw '返回生产固件失败' }
    python -m tools.bridge_cli probe --port COM9
    if ($LASTEXITCODE) { throw '恢复后未收到生产固件 HELLO_ACK' }
}
```

上位机通过 v1 `PING` 启动一次测试，接收逐项 `LOG` 结果，校验完整用例清单、失败数及忽略数。12 个协议用例覆盖 USB 重同步、OWL 选举、mDNS、plist、UTF-8 与归档边界，5 个 AES 用例覆盖已知向量、对齐、密钥切换、并发、CBC 和记录处理耗时。日志分别给出 SDK 和加速实现处理 32 条 4 KiB 或 16 KiB 记录时，加密和解密各自的累计微秒数。重复运行 `check_unity` 可在一次启动内复测。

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

### 3.3 AWDL 三信道与 IPv6 回显

激活 ESP-IDF 环境后，从仓库根目录运行以下命令。若 DHCP 地址变化，使用上节核验过身份的新地址。

```powershell
python -m tools.check_awdl_link --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174
```

脚本按桥接器的 USB 标识选取端口，从 `HELLO_ACK` 推导 EUI-64 链路本地地址，经 SSH 在 Mac mini 上通过 `awdl0` 发送 IPv6 回显请求。脚本分别检验无会话、活动会话和 GOODBYE 后的通信，比较 `STATS` 中的同步状态、实际信道、单播 ACK、运行时间和堆低水位。

在同一环境运行以下命令可验证桥接器的 TLS 与 HTTP 服务。

```powershell
python -m tools.check_discover --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174
```

Mac 经 `awdl0` 同时保持两条 TLS 连接，从每条连接读取 `/Discover`，并在首条连接上重复请求。脚本解析 binary plist，核对显示名与 USB 探测结果，检查媒体能力字段类型，并在关闭会话后核验 `/Ask`、`/Upload` 的 HTTP 503。要检查原生发现界面，请在这台 Mac 上打开 Finder 的隔空投送面板或系统分享面板，核对其中的桥接器显示名。

首次构建时，ESP-IDF 的 Python 在构建目录内生成本地 RSA-2048 密钥和自签名证书。同一构建目录的增量构建复用身份。其他构建目录可独立生成身份。在 `idf.py menuconfig` 的 AirDrop bridge 菜单调整显示名或版本，再构建即可同步更新 USB 和 `/Discover` 响应。

### 3.4 主动发现、查名与缓存回归

在交互 CLI 输入 `peers` 可查看最近的全量列表，包括 AWDL MAC、RSSI、服务标志和 UTF-8 可读名。`refresh` 立即发起浏览，`refresh names` 还会对具备传统服务的苹果设备重新执行 TLS `/Discover`。`log DEBUG` 可显示带 MAC 的 `Name cache hit`、`Name lookup started` 和 `Name lookup finished`。

```powershell
python -m tools.check_peers --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174
```

脚本从 Mac mini 读取当前 AWDL MAC 和电脑名称，在 `awdl0` 观察两种 PTR 浏览查询，经 USB 核对名称、能力、RSSI、`STATS.peer_count` 和重复快照，同时触发多轮强制查名。关闭会话后再次观察空口，检查查名和列表推送是否停止。

验证 NVS 恢复时，先等待最新名称稳定至少 5 秒，使桥接器有机会合并写入，再复位同一块桥接器并运行下列命令。两次验收之间需保持苹果设备的 AWDL MAC 一致。

```powershell
python -m tools.check_peers --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174 --expect-cached
```

### 3.5 原生文件接收及最终提交回归

在 Windows 端运行交互 CLI，保持会话开启，在 Mac 的隔空投送面板选择桥接器。上位机实时显示接收字节数、速率和参考进度，发布后输出每个文件的实际路径。归档中的普通文件按文件名发布到所选输出目录，遇到同名文件使用 `name (1).ext` 等编号。

```powershell
python -m tools.bridge_cli shell --output .\received
```

关闭交互 CLI 后，用同一块桥接器依次运行单文件和多文件回归。测试在 Mac 临时目录生成带中文和空格的随机文件，通过系统 `NSSharingService` 和 Peekaboo 在隔空投送面板选择桥接器。脚本核对系统发送完成通知、文件数量、文件名、字节数、CRC-32 和 SHA-256，并采集传输前后的 `STATS`。默认清理临时文件；给 `tools.check_receive` 加 `--output .\received` 可保留 Windows 端结果。

```powershell
python -m tools.check_receive --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174 --sizes 3145741
python -m tools.check_receive --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174 --sizes 8193 3145739
```

使用下列命令复现 Windows 暂停消费的场景。脚本取到首个 `RECV_DATA` 后暂停消费 17 秒，其间须收到至少两次独立心跳的 `PONG`，且接收仍保持活动。恢复消费前，`GET_STATS` 须返回接收中，`REFRESH_PEERS` 须返回 `BUSY`。恢复后按原生接收流程校验文件名、长度、CRC-32 和 SHA-256。

```powershell
python -m tools.check_receive --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174 --sizes 950333 --pause-consumer
```

以下回归通过 Mac 的 `awdl0` 分两条 TLS 连接发起 `/Ask` 和 `/Upload`，在 `RECV_END` 后暂缓上位机的最终确认，检查此时输出目录仍为空、苹果设备仍在等待 HTTP 响应。回归同时核对 24 字节 `RECV_BEGIN` 中的预计文件数、原始大小和归档长度，接收期间的并发 HTTP 503、`REFRESH_PEERS` 的 `BUSY`，以及最后发布的两个文件与 HTTP 200。

Mac 也在空口观察桥接器主动发出的 mDNS 浏览查询。在暂缓最终确认期间，两种服务的查询均应暂停。上位机发送确认后，Mac 应观测到 `_airdrop` 与 `_appsvcprepair` 均自动恢复查询。

```powershell
python -m tools.check_receive_gate --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174
```

#### 缺少 HTTP 结束块与故障恢复

Mac 侧 TLS 夹具可以在一个完整的 HTTP 数据块之后暂停，保持连接打开。以下命令分别运行常规故障回归和需要两分钟的最终确认超时回归。

```powershell
python -m tools.check_receive_faults --port COM9 --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174
python -m tools.check_receive_faults --port COM9 --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174 --case ack-deadline
```

`omit-end-complete` 发送完整 chunked 归档并省略 HTTP 结束块，上位机流式解码到 `TRAILER!!!` 后立即原子发布并主动回 `RECV_ACK(OK)`，桥接器随即返回 HTTP 200 并关闭 TLS 连接。`omit-end-resume` 先发送归档前缀、暂停片刻确认不会提前发布，再补全剩余归档与结束块并完成提交。

`slow-ack` 在最终确认前停留超过 15 秒并核对独立心跳次数。`heartbeat-loss` 停发心跳，`ack-deadline` 保持心跳但持续扣留最终确认。`crc-reject`、`storage-reject`、`cancel` 和 `usb-crc` 分别检查归档摘要不符、输出目录不可用、主动取消与 USB 帧校验失败。每次失败后都检查输出目录、暂存文件和桥接器空闲状态，再发起一笔正常接收。可用 `--case` 指定要运行的用例。

### 3.6 原生文件发送及失败恢复

在 Windows 端启动交互 CLI，输入 `peers` 查看本次会话的目标 AWDL MAC，再输入 `send <MAC> <本地文件路径>`。文件路径可含空格和中文。接收方接受后，CLI 根据 `SEND_CREDIT.consumed_bytes` 显示交给无线 TLS 的净字节数与速率。源文件写入 USB 后仍会收到最后一段无线进度，直到远端上传成功才显示 `DONE`。发送期间可继续输入 `ping` 或 `stats`。

关闭交互 CLI 后，在 Mac mini 的图形登录会话可用、允许所有人隔空投送且 `sharingd` 已监听 8770 时运行以下回归。

```powershell
python -m tools.check_send --port COM9 --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174
python -m tools.check_send_faults --port COM9 --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174
```

第一条命令生成 49,153 和 3,145,741 字节的随机文件，名称均含中文与空格。脚本从 Mac 读取当前 AWDL MAC，用原生界面接受相应请求，并核对下载文件的名称、长度、CRC-32 和 SHA-256。它还检查初始信用、最后一个窗口排空时的无线消费进度、发送期的 HTTP 503 和 `REFRESH_PEERS` 忙响应。可用 `--sizes` 调整文件大小。

第二条命令使用同一 Mac 上的临时 AWDL TLS 端口注入故障。可用 `--case reject` 检查拒收，`--case ask-timeout` 检查保持 USB 心跳的 90 秒接受超时，`--case bad-crc` 检查错误源文件 CRC 到达后连接关闭且没有 CPIO trailer 或 HTTP 结束块。每种场景都会核对失败原因、空闲状态及发现恢复。

#### 按需唤醒、取消与停滞恢复

```powershell
python -m tools.check_send_recovery --port COM9 --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174
python -m tools.check_wake --port COM9 --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174 --trigger advertisement
```

第一条命令在同一 USB 会话中，分别在 `WAKING`、`CONNECTING`、`WAITING_ACCEPT` 和 `TRANSFERRING` 发送中止帧。每轮检查终态原因、重复与错误编号的处理、连接释放及发现恢复。另两项用例保持心跳，分别等候 30 秒端口就绪期限和 15 秒数据停滞期限。数据停滞后立即向这台 Mac 发起一笔原生发送并核对落盘文件。可用 `--case` 单独指定用例。

第二条命令让 Mac 的临时 AWDL 端口保持关闭。在 Mac 系统日志观测到匹配的匿名 AirDrop 广播后，夹具打开端口并转发至本机 `sharingd`，通过原生界面接受文件。机器的日志策略可能隐藏广播数据；此时可用 `--trigger timer` 检查延迟打开端口、停止广播和最终落盘。输出的 `LISTEN` 行记录实际触发条件。在 `sharingd` 原本已监听 8770 的机器上，这两项测试均通过临时端口制造等待条件。验证原生服务自然唤醒需接收端的 8770 在测试开始时确实关闭。

#### C5 实机健康门限

工单 09 和 10 记录的稳定内部空闲堆约 75,000–85,500 字节，历次双向传输的内部 RAM 低水位为 19,012–33,496 字节，更早的高负荷实测约 16 KiB。实机脚本要求内部堆历史低水位至少 12 KiB、PSRAM 有余量。片内温度须落在固件传感器配置的 10–80 °C 量程，缺测判为失败。2026-12-06 的整合版五轮对照观测到 51.1–55.1 °C。

重复查名、唤醒和双向测试在同一会话中取首次完成相应操作后的稳定空闲值作为基线。空闲时每秒读一次 `STATS`，在 30 秒内等到连续三次样本的最大差值不超过 1 KiB、每次至少 64 KiB。后续比较要求同步状态与可见苹果设备数相同，并允许比基线少 8 KiB，给网络和发现缓冲的波动留出余量。每次报告实际样本、基线、温度和历史低水位。

### 3.7 复用 Mac 侧工具的注意事项

- Mac mini 上 `~/.local/share/esp32-awdl-native/` 中保留的 `native_airdrop_automation.py`、`native_airdrop_receiver.py`、`send_to_esp32.py` 原本配套旧仓库 `D:\Code\esp32-awdl` 的旧串口文本协议。
- 在本仓库中，**桥接器**一侧始终由本仓库新编写的 Python v1 二进制协议脚手架驱动；Mac mini 一侧可直接调用其原生触发工具（`AWDLNativeTest.app` + `peekaboo`）、Finder 接受观察逻辑、独立 `awdl0` TLS 协议夹具（用于可控复现缺 HTTP chunked 结束块与无**会话** HTTP 503 校验）以及 `dns-sd -includeAWDL` 发现核查。
- 验证**发送**落盘时必须使用唯一随机文件名，不得覆盖 Mac mini `~/Downloads` 中的已有文件；测试结束后停止自己启动的临时采集/监听进程并释放串口。

### 3.8 原生双向吞吐与 AES 构建对照

按 §1.1 准备两份固件。依次在同一桥接器上运行开启和关闭镜像，每次记录镜像 SHA-256，保持 Mac mini、射频环境、USB 端口和文件大小一致。在仓库根目录执行下列命令，每轮在同一 USB 会话中先接收、再发送各一个带中文名的 10,485,773 字节随机文件。

```powershell
python -m tools.check_bidir --port COM9 --mac curtion@10.10.10.147 --host-key-alias 10.10.10.174 --rounds 2 --size 10485773
```

脚本逐文件核对源端与落盘的名称、长度、IEEE CRC-32 和 SHA-256。速率单位为 KiB/s，分子使用源文件净字节数，接收时间从 `RECV_BEGIN` 延续到文件发布并发出最终确认，发送时间从 `TRANSFERRING` 延续到 `DONE`。每轮同时记录温度、运行时间、内部 RAM 空闲与历史低水位、无线单播计数、活动传输、USB CRC 错误及日志丢弃。板上 AES 记录处理耗时见 §2.2，两种生产镜像的实测结果见[工单 10](../.scratch/bridge-firmware/issues/10-aes-gcm-accel-unity-and-bidir-verification.md)。

2026-12-06 在同一台 Mac mini 上对照 `5cf597b` 的两份生产镜像。三轮开启的平均发送 / 接收为 94.38 / 338.79 KiB/s，两轮关闭为 75.82 / 321.31 KiB/s，分别提高 24.5% 和 5.4%。五轮完整传输的十个文件均通过双摘要校验。另一次发送在等待 Mac 接受时超时，随后同一台桥接器完成重测。

---
