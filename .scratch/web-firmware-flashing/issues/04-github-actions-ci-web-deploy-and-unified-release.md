# 04: GitHub Actions 按需日常 CI、网页自动部署与统一 Tag 发布流水线

**What to build:** 为仓库补齐四条职责清晰的 GitHub Actions 工作流，实现“日常推送按目录变动按需验证、网页变动自动部署、统一 `v*` Tag 发布成对成品且发固件不重编网页”的完整自动化交付（遵循 ADR-0006、ADR-0007 与 ADR-0008）：（1）固件 CI 工作流按路径监听固件源码、分区表与构建配置变动（PR、`push main` 与手动触发），在固定官方镜像 `espressif/idf:v6.1.1` 中完成 `esp32c5` 编译验证；（2）**上位机** CI 工作流按路径监听 `pc` 目录变动（PR、`push main` 与手动触发），在 Windows Runner 上按模块 Go 版本运行全部单元测试并验证 `mygo build -platform windows/amd64 -skip-installer`；（3）网页 CI 与自动部署工作流按路径监听 `web` 及打包/同步脚本变动，PR 与 `main` 均执行类型检查、单元测试与 Vite 构建，仅 `push main`（及允许部署的手动触发）排队进入共享串行并发组 `gh-pages-deploy`（`cancel-in-progress: false`）调用工单 01 脚本更新 `gh-pages` 根目录 `/` 并保留 `firmware/`；（4）统一 `v*` Tag 发布工作流（另支持手动触发）并行构建注入去 `v` 版本号（临时配置覆盖 `BRIDGE_FIRMWARE_VERSION`，不改动源码）的**桥接器**固件与传 `-version` 的 Windows `amd64` 便携版**上位机**，调用工单 01 打包脚本生成 `esp32-airdrop-firmware-<tag>.zip` 与 `manifest.json`（不含 `merged.bin`），搭配重命名便携版 `esp32-airdrop-windows-amd64-<tag>.exe`，以 GitHub 原生自动生成变更说明发布简洁 Release（不追加任何自定义安全声明模板）；正式版 Tag（无 `-` 后缀）排队进入同一 `gh-pages-deploy` 队列仅更新 `firmware/` 而不运行任何网页前端构建，预发布 Tag（含 `-` 后缀）标记为 Pre-release 且跳过 `gh-pages` 同步。

**Blocked by:** 01: 固件清单打包与 gh-pages 双目录单提交同步脚本, 02: 刷机网页核心闭环——在线获取最新固件与一键分分区刷写

**Status:** resolved

- [x] 固件 CI 工作流配置了精确的固件相关路径过滤（覆盖固件源码、分区表、CMake、默认配置与工作流本身）及 `workflow_dispatch`，使用固定容器镜像 `espressif/idf:v6.1.1` 编译 `esp32c5` 目标并保障构建期证书脚本所需 Python `cryptography` 可用，且绝不触发部署或 Release
- [x] **上位机** CI 工作流配置了 `pc` 相关路径过滤及 `workflow_dispatch`，在 Windows Runner 按模块声明安装 Go 与匹配版本的 `mygo` CLI，执行全量 Go 单元测试与 `mygo build -platform windows/amd64 -skip-installer` 校验
- [x] 网页 CI 与自动部署工作流配置了 `web` 及打包/同步脚本路径过滤与 `workflow_dispatch`：PR 仅运行脚本测试、前端类型检查、Vitest 单元测试与 Vite 构建，不推送 `gh-pages`；`push main` 在验证通过后经共享串行并发组 `gh-pages-deploy`（`cancel-in-progress: false`）调用工单 01 脚本仅更新 `/` 并保留已有 `firmware/`
- [x] 统一 `v*` Tag 发布工作流并行产出注入去 `v` 版本号的**桥接器**固件（不修改受版本控制文件）与 `esp32-airdrop-windows-amd64-<tag>.exe` 便携版**上位机**，经工单 01 打包脚本生成含匹配**上位机**直链信息的 `manifest.json` 与 `esp32-airdrop-firmware-<tag>.zip`（不含 `merged.bin`），并使用 GitHub 原生自动生成变更说明发布简洁 Release（无自定义额外段落）
- [x] 统一发布工作流对含 `-` 后缀的预发布 Tag 正确标记 GitHub Pre-release 并跳过 `gh-pages/firmware/` 同步；对无 `-` 后缀的正式版 Tag 排队进入同一 `gh-pages-deploy` 串行并发组调用工单 01 脚本仅更新 `firmware/` 并保留 `/`，全流程不包含 Node/pnpm/Vite 网页构建步骤
- [x] 所有工作流 YAML 声明最小必需权限（如仅在写 `gh-pages` 或发布 Release 的作业授予 `contents: write`），通过静态语法与逻辑检查，且本地验证对应的固件打包、前端构建/测试与**上位机**单元测试命令全部通过

## Comments

- 2026-12-07，工作流实现提交 `54ebe76`。网页和正式版固件共用 `gh-pages-deploy` 串行队列，保留最多 100 个等待作业。推送分支后显式请求 Pages 构建。首次上线须在 Settings → Pages 选择从 `gh-pages` 根目录发布。[并发队列](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax#jobsjob_idconcurrency) · [Pages 构建 API](https://docs.github.com/en/rest/pages/pages#request-a-github-pages-build)
- 使用 actionlint v1.7.12 校验四份工作流。该版本尚未收录 `concurrency.queue`，单独按 GitHub 文档核对其值为 `max`、取消开关为 `false`，其余规则通过。另用 YAML 解析器核对路径过滤、PR 只读、手动部署开关、作业依赖与写权限。
- 在临时 Git 裸仓运行工作流中的 Bash 步骤，用本地替身模拟 GitHub Release 和 Pages API。覆盖注解 Tag、轻量 Tag、非法或不存在的 Tag、手动输入与所选 Tag 冲突、附件上传中断和重新发布、已公开 Release 重跑时复用原 ZIP、较旧正式版跳过同步及预发布分流。网页和固件两次部署后均保留，分支历史为 1 个提交。
- 打包与同步脚本 9 项测试通过，使用本机 ESP-IDF v6.1 的 0.1.1 构建和同版 Windows EXE 生成真实三分区 ZIP。合入工单 03 后，`pnpm install --frozen-lockfile`、`pnpm typecheck`、26 项 Vitest 和 `pnpm build` 通过。Windows 的 `go test ./...`、常规便携版构建和 `mygo build -platform windows/amd64 -skip-installer -version 0.2.0-rc.1` 均通过。
- GitHub 托管 Runner、固定的 ESP-IDF v6.1.1 容器和真实 Pages URL 留待首次推送后验收。
- 按 ADR-0008，只有精确的 `vX.Y.Z` 进入 Pages 发布队列。带构建元数据的 `v1.0.0+ci.7` 可创建普通 Release，预发布标签可创建 Pre-release，两者发布时均显式设置 `--latest=false`。工作流使用打包器的同一个 `syncFirmware` 判定。[GitHub CLI Release 参数](https://cli.github.com/manual/gh_release_edit)
- 共享队列内按远端 `firmware/manifest.json` 的主、次、修订版本数字比较并使用对应提交的推送租约。工作流 Bash 在本地裸仓和 GitHub API 替身上通过了稳定版重试、跳过落后版本、含元数据及预发布标签的上传发布。跳过落后版本时未触发 Pages 构建。[Git 裸仓回归用例](../../../tests/test_sync_pages.py)
