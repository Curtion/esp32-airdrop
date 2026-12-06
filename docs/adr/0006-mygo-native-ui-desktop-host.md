# 上位机采用 MyGo 纯 Go Native UI 架构

**上位机**位于仓库 `pc/` 目录，基于 `github.com/egoist/mygo` 的纯 Go Native UI（`package ui`，Windows 下直接经 Direct3D 11 与 DirectWrite 渲染）构建，而不采用 MyGo 的系统 WebView（HTML/TypeScript/Vite）方案，以此保持单一 Go 工具链、纯 Go 无 CGO 构建与极低的常驻托盘内存开销。

## Considered Options

- **MyGo Web Frontend（WebView2 + Vue/Vite/TypeScript）**：Web 生态在复杂页面与样式表达上自由度更高，但会引入 Node/前端构建链、Go↔JS 桥接代码生成与常驻 WebView2 进程开销，对一个需要长期驻留系统托盘的轻量硬件伴侣工具而言偏重。
- **使用 Wails / Tauri / Electron 等框架**：同样依赖 WebView 或 Chromium 运行时，或引入额外的 Rust 工具链，无法统一在单一 Go 工程内同时完成串口协议、归档流式校验与桌面 UI。

## Consequences

- `pc/` 仅依赖 Go 工具链即可编译与运行，Windows 端结合纯 Go 串口与 Win32 API 保持零 CGO、单二进制分发和低常驻内存。
- 全部 UI 布局、视觉 Token、SVG 图标与硬件状态带均以 Go `package ui` 声明式编写（必要处辅以 `ui.Canvas` 精细绘制），不再引入前端包管理器或 Web 样式构建流程。
