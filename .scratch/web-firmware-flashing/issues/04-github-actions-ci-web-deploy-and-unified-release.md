# 04: GitHub Actions 按需日常 CI、网页自动部署与统一 Tag 发布流水线

**What to build:** 为仓库补齐四条职责清晰的 GitHub Actions 工作流，实现“日常推送按目录变动按需验证、网页变动自动部署、统一 `v*` Tag 发布成对成品且发固件不重编网页”的完整自动化交付（遵循 ADR-0006、ADR-0007 与 ADR-0008）：（1）固件 CI 工作流按路径监听固件源码、分区表与构建配置变动（PR、`push main` 与手动触发），在固定官方镜像 `espressif/idf:v6.1.1` 中完成 `esp32c5` 编译验证；（2）**上位机** CI 工作流按路径监听 `pc` 目录变动（PR、`push main` 与手动触发），在 Windows Runner 上按模块 Go 版本运行全部单元测试并验证 `mygo build -platform windows/amd64 -skip-installer`；（3）网页 CI 与自动部署工作流按路径监听 `web` 及打包/同步脚本变动，PR 与 `main` 均执行类型检查、单元测试与 Vite 构建，仅 `push main`（及允许部署的手动触发）排队进入共享串行并发组 `gh-pages-deploy`（`cancel-in-progress: false`）调用工单 01 脚本更新 `gh-pages` 根目录 `/` 并保留 `firmware/`；（4）统一 `v*` Tag 发布工作流（另支持手动触发）并行构建注入去 `v` 版本号（临时配置覆盖 `BRIDGE_FIRMWARE_VERSION`，不改动源码）的**桥接器**固件与传 `-version` 的 Windows `amd64` 便携版**上位机**，调用工单 01 打包脚本生成 `esp32-airdrop-firmware-<tag>.zip` 与 `manifest.json`（不含 `merged.bin`），搭配重命名便携版 `esp32-airdrop-windows-amd64-<tag>.exe`，以 GitHub 原生自动生成变更说明发布简洁 Release（不追加任何自定义安全声明模板）；正式版 Tag（无 `-` 后缀）排队进入同一 `gh-pages-deploy` 队列仅更新 `firmware/` 而不运行任何网页前端构建，预发布 Tag（含 `-` 后缀）标记为 Pre-release 且跳过 `gh-pages` 同步。

**Blocked by:** 01: 固件清单打包与 gh-pages 双目录单提交同步脚本, 02: 刷机网页核心闭环——在线获取最新固件与一键分分区刷写

**Status:** ready-for-agent

- [ ] 固件 CI 工作流配置了精确的固件相关路径过滤（覆盖固件源码、分区表、CMake、默认配置与工作流本身）及 `workflow_dispatch`，使用固定容器镜像 `espressif/idf:v6.1.1` 编译 `esp32c5` 目标并保障构建期证书脚本所需 Python `cryptography` 可用，且绝不触发部署或 Release
- [ ] **上位机** CI 工作流配置了 `pc` 相关路径过滤及 `workflow_dispatch`，在 Windows Runner 按模块声明安装 Go 与匹配版本的 `mygo` CLI，执行全量 Go 单元测试与 `mygo build -platform windows/amd64 -skip-installer` 校验
- [ ] 网页 CI 与自动部署工作流配置了 `web` 及打包/同步脚本路径过滤与 `workflow_dispatch`：PR 仅运行脚本测试、前端类型检查、Vitest 单元测试与 Vite 构建，不推送 `gh-pages`；`push main` 在验证通过后经共享串行并发组 `gh-pages-deploy`（`cancel-in-progress: false`）调用工单 01 脚本仅更新 `/` 并保留已有 `firmware/`
- [ ] 统一 `v*` Tag 发布工作流并行产出注入去 `v` 版本号的**桥接器**固件（不修改受版本控制文件）与 `esp32-airdrop-windows-amd64-<tag>.exe` 便携版**上位机**，经工单 01 打包脚本生成含匹配**上位机**直链信息的 `manifest.json` 与 `esp32-airdrop-firmware-<tag>.zip`（不含 `merged.bin`），并使用 GitHub 原生自动生成变更说明发布简洁 Release（无自定义额外段落）
- [ ] 统一发布工作流对含 `-` 后缀的预发布 Tag 正确标记 GitHub Pre-release 并跳过 `gh-pages/firmware/` 同步；对无 `-` 后缀的正式版 Tag 排队进入同一 `gh-pages-deploy` 串行并发组调用工单 01 脚本仅更新 `firmware/` 并保留 `/`，全流程不包含 Node/pnpm/Vite 网页构建步骤
- [ ] 所有工作流 YAML 声明最小必需权限（如仅在写 `gh-pages` 或发布 Release 的作业授予 `contents: write`），通过静态语法与逻辑检查，且本地验证对应的固件打包、前端构建/测试与**上位机**单元测试命令全部通过
