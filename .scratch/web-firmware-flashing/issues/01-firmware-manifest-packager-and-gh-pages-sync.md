# 01: 固件清单打包与 gh-pages 双目录单提交同步脚本

**What to build:** 交付两套独立可运行且可跨平台执行的发布辅助脚本，让 CI 与本地验收都可以直接把 ESP-IDF 构建产物封装成标准分分区固件包，并将网页与固件独立同步到 `gh-pages` 双目录而不互相覆盖（遵循 ADR-0008）：（1）固件清单打包脚本从 ESP-IDF 构建产出的 `flasher_args.json` 读取分分区二进制（`bootloader`、`partition-table`、`app`）与烧录参数，计算精确字节数与 SHA-256 摘要，生成 `schemaVersion: 1` 的标准 `manifest.json`（含版本号、Tag、目标芯片 `esp32c5`、发布时间、Release 链接与可选 Windows 便携版**上位机**直链元数据）、扁平的 `firmware/` 部署目录视图以及供 GitHub Release 上传的 `esp32-airdrop-firmware-<tag>.zip`，绝不生成或打包 `merged.bin`；（2）`gh-pages` 双目录同步脚本支持按角色仅更新根目录 `/`（保留远端 `firmware/`）或仅更新 `firmware/`（保留远端非 `firmware/` 网页文件），自动写入 `.nojekyll` 并以无父提交的单提交树推送覆盖以防仓库历史膨胀，同时提供正式版 `vX.Y.Z` 与含 `-` 预发布 Tag 的同步分流判定。两套脚本均在真实临时文件系统与真实本地 `git` 裸仓上完成端到端自动化验证。

**Blocked by:** None (can start immediately)

**Status:** resolved

- [x] 固件清单打包脚本可读取符合 ESP-IDF 结构的 `flasher_args.json` 及三分区 `.bin`，产出满足规格契约的 `manifest.json`（含 `schemaVersion: 1`、`version`、`tag`、`chip: "esp32c5"`、`publishedAt`、`releaseUrl`、可选 `host`、`flashSettings` 及按偏移排序的 `parts` 数组），每个分区的 `size` 与 `sha256` 与真实文件内容逐字节一致
- [x] 打包脚本同时产出可直接同步至 `gh-pages/firmware/` 的扁平目录以及 `esp32-airdrop-firmware-<tag>.zip`（解压根目录包含 `manifest.json` 与三份分分区 `.bin`），且两者均不包含任何 `merged.bin` 合并单文件；当输入缺少 `flasher_args.json` 或任一分区二进制文件时明确报错退出
- [x] `gh-pages` 双目录同步脚本在远端 `gh-pages` 分支尚不存在时能从空树初始化，支持“更新网页根目录（保留 `firmware/`）”与“更新 `firmware/`（保留根目录其他文件）”两种模式，且输出树根目录包含 `.nojekyll`
- [x] 在真实临时工作仓与真实本地 `git` 裸远端仓上依次执行“首次仅部署 `/` → 仅更新 `firmware/` → 再次更新 `/`”，端到端断言双方目录内容完整保留、旧侧被替换的过期文件已清理且远端 `gh-pages` 始终维持单一提交（提交数恒为 `1`）
- [x] 版本判定逻辑通过自动化测试：标准语义化正式 Tag（如 `v0.2.0`）去前缀得到 `0.2.0` 并允许同步 `gh-pages/firmware/`；带预发布后缀的 Tag（如 `v0.2.0-rc.1`、`v0.2.0-beta.2`）准确识别为预发布并判定跳过 `gh-pages/firmware/` 更新
## Comments

- 2026-12-07，提交 569965c。在 ESP-IDF Python 环境运行 `python -m unittest discover -s tests`，75 项全部通过。新增脚本测试使用临时目录和 Git 裸远端，覆盖正式与预发布 Tag、上位机附件元数据、缺失或错误构建输入、部署失败回滚，以及四次交替部署后两侧文件内容和单提交历史。
- 使用本机已有的 ESP32-C5 构建产物生成 ZIP，逐字节比对源文件、扁平目录与 ZIP 内容。bootloader、分区表及应用大小分别为 23072、3072、1350800 字节，对应偏移为 `0x2000`、`0x8000`、`0x10000`。
- 复核时在真实 Git 裸仓先部署 `v1.10.0`，再完成 `v1.9.10`、`v2.0.0-rc.1` 和 `v2.0.0+ci.7` 的同步请求。三个请求都保留了原提交和分区内容，重试 `v1.10.0` 能正常发布。
