# Windows 上位机采用固定名便携版与共用 v* GitHub Release 接入 MyGo 签名自更新

Windows **上位机**接入 `mygo.Updater` 自更新能力时，继续保持 `-skip-installer` 单文件便携分发，但将 GitHub Release 与刷机网页直链中的可执行文件改为固定名称 `esp32-airdrop.exe`（去掉版本号后缀），并与**桥接器**固件共用现有 `v*` Tag 及统一 GitHub Release（使用 MyGo 默认 `tagPrefix: "v"`、默认 `deltas: 3` 增量补丁与 Ed25519 签名公钥固化在 `pc/mygo.json`）。这样既延续了 [ADR-0006](0006-mygo-native-ui-desktop-host.md) 的单二进制便携分发与 [ADR-0008](0008-gh-pages-same-origin-firmware-hosting.md) 的便携版直链契约，又能直接从 `releases/latest/download/update-windows-amd64.json` 检查正式版更新而避开 GitHub API 匿名限流。

## Considered Options

- **保留带版本号的文件名 `esp32-airdrop-windows-amd64-vX.Y.Z.exe`**：不可用于原地自更新。MyGo 更新归档内始终打包为 `esp32-airdrop.exe`，`swapFiles` 会把新文件放进当前目录而保留运行中的带版本号旧 `.exe`，随后 `App.Relaunch` 仍按原启动路径拉起旧版。
- **切换或增发 MyGo NSIS 用户级安装包（含 `install.ps1`）**：虽自带专属安装目录与系统“应用和功能”卸载项，但增加了安装器构建、Release 资产复杂度与网页分发双入口维护成本；本工具体量小且用户已习惯下载即用的单文件便携版，改用固定文件名即可直接获得完整的 `mygo.Updater` 验签、增量补丁与原地替换能力。
- **为上位机拆分独立 Release Tag 前缀（如 `host-v*`）**：虽可脱离**桥接器**固件单独发版，但配置非默认 `tagPrefix` 会使 MyGo 每次检查都请求 `api.github.com/repos/.../releases`，受 60 次/小时/IP 匿名限流约束；且**上位机**与**桥接器**固件本就强耦合协议版本，共用 `v*` 统一发版更稳妥。
- **直接接入 MyGo 官方 `plugins/updater` 独立更新窗口**：该插件点击“立即重新启动”时直接调用 `App.Relaunch`，与本仓库在 `OnBeforeQuit` 拦截退出以优雅关闭 USB **会话**并保护活动**传输**的机制冲突，且独立窗口配色不跟随应用内双主题。改在 `pc/internal/desktop` 内基于 `mygo.Updater` 自建紧凑横幅与设置入口，既完整复用底层验签与替换，又能在忙碌时直接禁用重启。

## Consequences

- `pc/mygo.json` 固化了 Ed25519 公钥（`updates.publicKey`）与仓库源（`updates.github`）；对应私钥仅存于 GitHub Actions Secret `MYGO_UPDATER_PRIVATE_KEY` 与离线备份中，首个带更新的正式版发布后不可丢失，否则存量**上位机**将无法自更新。
- 便携版用户必须保持文件名为 `esp32-airdrop.exe` 位于可写目录（自更新会在同目录维护 `.mygo-files` 并在下次启动清理 `.esp32-airdrop.exe.old-*`）；若用户手动改名或浏览器下载重名为 `esp32-airdrop (1).exe`，**上位机**须在更新前拦截并提示恢复文件名，避免替换错位。
- 每个 `v*` GitHub Release 除固件 `.zip` 与便携版 `esp32-airdrop.exe` 外，还必须包含签名后的 `esp32-airdrop-<version>-windows-amd64.tar.gz`、最多 3 个历史版本的 `*.delta` 增量补丁，以及最后上传的 `update-windows-amd64.json`；刷机网页 `firmware/manifest.json` 保持字段不变，仅 `host.fileName` 与下载链接文件名更新为 `esp32-airdrop.exe`。
