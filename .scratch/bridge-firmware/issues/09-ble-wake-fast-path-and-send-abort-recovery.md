# 09: 发送按需 BLE 匿名唤醒（`WAKING` 快路径）与全阶段中止/停滞恢复

**What to build:** 补齐**发送**流程的休眠**苹果设备**唤醒能力与全阶段健壮恢复：实现极简 VHCI BLE 匿名 AirDrop 唤醒模块与约 1.5 秒 TCP 端口快路径探测（目标端口已就绪直接跳过 `WAKING` 进入 `CONNECTING`；仅当直连被拒或超时才上报 `SEND_STATE(WAKING)` 并启用板载蓝牙广播唤醒同时轮询端口最长 30 秒，就绪、失败或取消后立即停止广播并反初始化蓝牙控制器释放内存），同时打通 `WAKING`、`CONNECTING`、`WAITING_ACCEPT`、`TRANSFERRING` 任一阶段的 `TRANSFER_ABORT` 随时取消与 15 秒 `SEND_DATA` 停滞超时清理，配合 Python 故障注入完成实机唤醒与取消回归。

**Blocked by:** 08: 流式文件发送全链路（UTF-8 文件名、信用窗口与真实无线进度）

**Status:** ready-for-agent

- [ ] **发送**目标**苹果设备**已开放 8770 端口时，约 1.5 秒快路径直连成功并直接进入 `SEND_STATE(CONNECTING)`，全程不启动蓝牙控制器、不产生 `WAKING` 状态
- [ ] 目标**苹果设备**未监听 8770 端口（如息屏状态或仅发布 `_appsvcprepair._tcp`）时，快路径探测失败后上报 `SEND_STATE(WAKING)`、启用极简 VHCI 控制器发送 100 ms 匿名 AirDrop 唤醒广播并持续轮询端口（上限 30 秒）；端口就绪后立刻停止广播并反初始化蓝牙控制器释放内部 RAM 再进入 `CONNECTING`，超时未就绪则释放蓝牙并上报 `SEND_STATE(FAILED, PEER_UNREACHABLE)`
- [ ] Python 模拟**上位机**在 `WAKING`、`CONNECTING`、`WAITING_ACCEPT`（90 秒等待接受期间）与 `TRANSFERRING`（数据**传输**期间）任一阶段发送 `TRANSFER_ABORT(ABORTED)` 时，**桥接器**在 1 秒级内中止等待、清理 BLE/TLS/缓冲资源并回复 `SEND_STATE(FAILED, ABORTED)`；重复或错误 `transfer_id` 的 `TRANSFER_ABORT` 幂等忽略
- [ ] 进入 `TRANSFERRING` 授出信用后，Python 故障注入故意停发 `SEND_DATA` 超过 15 秒（期间保持 `PING` 不断），**桥接器**自动中止**发送**、清理连接并推送 `SEND_STATE(FAILED, TIMEOUT)`，随后无需重启即可继续下一次正常**发送**或**接收**
- [ ] 实机验收：对需唤醒的真实**苹果设备**成功完成 BLE 唤醒与文件**发送**且落盘校验一致，完成后经 `GET_STATS` 核验蓝牙控制器已彻底释放、内部 RAM 恢复基线水平
