# 09: 发送按需 BLE 匿名唤醒（`WAKING` 快路径）与全阶段中止/停滞恢复

**What to build:** 补齐**发送**流程的休眠**苹果设备**唤醒能力与全阶段健壮恢复：实现极简 VHCI BLE 匿名 AirDrop 唤醒模块与约 1.5 秒 TCP 端口快路径探测（目标端口已就绪直接跳过 `WAKING` 进入 `CONNECTING`；仅当直连被拒或超时才上报 `SEND_STATE(WAKING)` 并启用板载蓝牙广播唤醒同时轮询端口最长 30 秒，就绪、失败或取消后立即停止广播并反初始化蓝牙控制器释放内存），同时打通 `WAKING`、`CONNECTING`、`WAITING_ACCEPT`、`TRANSFERRING` 任一阶段的 `TRANSFER_ABORT` 随时取消与 15 秒 `SEND_DATA` 停滞超时清理，配合 Python 故障注入完成实机唤醒与取消回归。

**Blocked by:** 08: 流式文件发送全链路（UTF-8 文件名、信用窗口与真实无线进度）

**Status:** resolved

- [x] **发送**目标**苹果设备**已开放 8770 端口时，约 1.5 秒快路径直连成功并直接进入 `SEND_STATE(CONNECTING)`，全程不启动蓝牙控制器、不产生 `WAKING` 状态
- [x] 目标**苹果设备**未监听 8770 端口（如息屏状态或仅发布 `_appsvcprepair._tcp`）时，快路径探测失败后上报 `SEND_STATE(WAKING)`、启用极简 VHCI 控制器发送 100 ms 匿名 AirDrop 唤醒广播并持续轮询端口（上限 30 秒）；端口就绪后立刻停止广播并反初始化蓝牙控制器释放内部 RAM 再进入 `CONNECTING`，超时未就绪则释放蓝牙并上报 `SEND_STATE(FAILED, PEER_UNREACHABLE)`
- [x] Python 模拟**上位机**在 `WAKING`、`CONNECTING`、`WAITING_ACCEPT`（90 秒等待接受期间）与 `TRANSFERRING`（数据**传输**期间）任一阶段发送 `TRANSFER_ABORT(ABORTED)` 时，**桥接器**在 1 秒级内中止等待、清理 BLE/TLS/缓冲资源并回复 `SEND_STATE(FAILED, ABORTED)`；重复或错误 `transfer_id` 的 `TRANSFER_ABORT` 幂等忽略
- [x] 进入 `TRANSFERRING` 授出信用后，Python 故障注入故意停发 `SEND_DATA` 超过 15 秒（期间保持 `PING` 不断），**桥接器**自动中止**发送**、清理连接并推送 `SEND_STATE(FAILED, TIMEOUT)`，随后无需重启即可继续下一次正常**发送**或**接收**
- **未测试（缺少测试条件）**：休眠苹果设备收到 BLE 广播后自行开放原生 8770 端口、接收并校验文件，以及该场景下的控制器释放和内部 RAM 恢复。

## Answer

- 在 #08 基线上，目标测试端口关闭时直接出现 `CONNECTING` 和 `FAILED, PEER_UNREACHABLE`。上位机取得 64 KiB 信用后保持心跳并停发 `SEND_DATA`，16.5 秒内未收到终态。
- #09 通过 ESP-IDF 6.1 编译。候选镜像为 1,339,024 字节，SHA-256 为 `1a3c69ef63e55477e56ed791b828105bc91efb05036e044be8698a8d9e07af7c`。CTest 9/9、Python 56/56 通过。
- 同一块 ESP32-C5 与 Mac mini 验证了 30.045 秒端口超时和 `FAILED, PEER_UNREACHABLE`，等待期间收到 6 个 `PONG`。广播进行中取消耗时 0.043 秒，收到 `WAKING` 后立即取消耗时 0.082 秒。广播前、广播期间及退出后的内部空闲堆分别为 85,491、56,879 和 85,491 字节。`GET_STATS` 提供堆快照，BLE 模块在控制器反初始化并读回 `IDLE` 后报告空闲。

- `CONNECTING`、`WAITING_ACCEPT`、`TRANSFERRING` 的取消分别在 0.008、0.053 和 0.005 秒内返回 `FAILED, ABORTED`。上位机扣留信用窗口内的数据时，桥接器在 15.040 秒发出 `FAILED, TIMEOUT`，期间收到 3 个 `PONG`。随后同一会话通过原生 8770 快路径发送 98,317 字节，跳过 `WAKING`，Mac 落盘 CRC-32 为 `b7031207`，SHA-256 为 `4088853df39deb4ca362ee2533286d85cbaeac8922937f47cfd90971f75ff5da`。
- 对同一台 Mac 的临时 AWDL 端口发起发送。Mac 在 `WAKING` 后 0.287 秒从系统日志观测到匹配的匿名 AirDrop 广播，才开放中继端口并转发至原生 `sharingd:8770`。本轮共收到 3 条匹配记录、3 条 TCP 连接。Finder 接受后，98,317 字节落盘文件的 CRC-32 为 `8c32bac0`，SHA-256 为 `7d9cc5f1abf1f41ab9eb2999b3e0c6456ade90e9397887530e2a0d10d43dccc3`，均与源文件一致。控制器报告 `IDLE`，测试前后内部空闲堆为 84,683 和 84,511 字节，历史低水位 23,820 字节，温度 51.1 °C，日志丢弃和 USB CRC 错误均为零。
- 第二轮 Mac 在 0.173 秒观测到匹配广播后才放行，原生接收 98,317 字节，落盘 CRC-32 为 `c9be32e4`，SHA-256 为 `f63e2c6edaa19f9ffcbfd6c89280f90c7f5c2ffc9300becd13587c2ee38dce51`。内部空闲堆前后均为 84,511 字节，USB CRC 错误和日志丢弃均为零。独立的 Windows 被动观测同时匹配桥接器蓝牙地址和完整广播数据，发送期间观测到 3 条记录（−44 dBm），发送前和结束后 3 秒内均为零。
- 2026-12-06 关闭工单。唯一可用的 Mac mini 在发送前已监听原生 8770 端口，缺少原生端口起初关闭的休眠接收设备。已验证广播触发测试中继、Finder 收件及落盘校验，原生服务从休眠状态自行就绪的场景未执行。[复现命令](../../../docs/testing-env.md#按需唤醒取消与停滞恢复)
