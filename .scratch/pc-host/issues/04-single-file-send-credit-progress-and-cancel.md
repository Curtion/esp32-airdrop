# 04: 双入口单文件发送、真实无线进度与随时取消

**What to build:** 打通严格对齐协议 v1 的单文件**发送**全链路（`SEND_START`、`SEND_STATE`、`SEND_CREDIT`、`SEND_DATA`、`SEND_END`、`TRANSFER_ABORT`），在主窗口附近**苹果设备**列表上交付**双入口单文件投送**——支持直接将系统资源管理器中的单个常规文件拖放到任意**苹果设备**行（悬停时以信号蓝高亮目标行、松手即发），也支持点击该**苹果设备**行或其“发文件”入口弹出系统单文件选择框；严格拦截多文件、文件夹、非常规文件、0 字节空文件、超过 `max_file_size`（1 GiB）或非法 UTF-8 basename 的输入，并通过顶部轻量反馈横幅明确说明拒绝原因；发送启动后锁定其余发送与刷新入口，复用主窗口**活动传输遥测条**清晰呈现 `唤醒中`（按需）→ `连接中` → `等待对方接受` → `传输中` 四阶段，进度与实时速率严格基于 `SEND_CREDIT.consumed_bytes`（含最后 64 KiB 无线排空阶段），支持全阶段一键取消并展示易懂的中文失败原因。

**Blocked by:** 02: 附近苹果设备发现列表与手动刷新/重新查名, 03: 自动流式接收、归档安全发布与保存目录管理

**Status:** ready-for-agent

- [ ] 单文件校验严格执行协议边界：仅允许 1 个常规文件、字节数 `1 .. max_file_size`、UTF-8 basename `1..255` 字节且不含 `/`/`\`/`\0`/`.`/`..`；拖入多个文件、文件夹、空文件、超限文件或在已有活动**传输**时操作，立即在顶部轻量横幅展示明确中文原因并拒绝，绝不静默打包或截取首个文件
- [ ] 每台**苹果设备**行同时支持系统文件拖放（`ui.DataDragOver` 实时高亮、`ui.DropData` 松手触发发送）与点击弹出单文件选择框（经桌面外壳边界接缝）两种发送入口
- [ ] `SEND_START` 获 `CMD_ACK(OK)` 后，主窗口活动**传输**遥测条按 `SEND_STATE` 准确展示 `唤醒中`（跳过直连时自动省略）→ `连接中` → `等待对方接受` → `传输中` 阶段流转
- [ ] `TRANSFERRING` 阶段严格遵守 `SEND_CREDIT.allow_offset` 信用窗口分块发送不超 `max_payload` 的 `SEND_DATA`，边读边计算整份源文件 IEEE CRC-32 并在末尾发 `SEND_END(total_bytes, crc32)`；界面进度百分比与实时速率严格基于 `SEND_CREDIT.consumed_bytes` 计算（包括源文件已写完 USB 后无线排空最后 64 KiB 期间的持续更新），最终成功严格以收到 `SEND_STATE(DONE)` 为准
- [ ] 在 `WAKING`、`CONNECTING`、`WAITING_ACCEPT`、`TRANSFERRING` 任一阶段点击“取消”均可立刻发出 `TRANSFER_ABORT(ABORTED)` 并清理文件句柄；当收到 `PEER_REJECTED`、`PEER_UNREACHABLE`、`TIMEOUT`、`CRC_ERROR` 或断连失败时，界面给出清晰具体的中文原因提示并恢复空闲态
- [ ] 通过内存模拟**桥接器**、`t.TempDir()` 真实含中文名源文件与 `ui.NewTester` 端到端验证双入口触发、多文件/文件夹拒绝横幅、信用窗口节流与末尾排空进度、各阶段取消、拒收/超时失败与并发互斥锁定
