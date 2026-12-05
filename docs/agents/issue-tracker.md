# 问题跟踪器：本地 Markdown

本仓库的问题和规格以 `.scratch/` 中的 Markdown 文件形式存在。

## 约定

- 每个功能使用一个目录：`.scratch/<feature-slug>/`
- 规格位于 `.scratch/<feature-slug>/spec.md`
- 实现问题采用每个工单一文件的形式，位于 `.scratch/<feature-slug>/issues/<NN>-<slug>.md`, 从 `01` 开始编号，不得合并为单个工单文件
- Triage 状态记录在每个问题文件顶部附近的 `Status:` 行中（角色字符串见 `triage-labels.md`)
- 评论和对话记录追加到文件底部的 `## Comments` 标题下

## 当技能要求“发布到问题跟踪器”时

在 `.scratch/<feature-slug>/` 下创建一个新文件，必要时先创建目录。

## 当技能要求“获取相关工单”时

读取所引用路径对应的文件。用户通常会直接提供路径或问题编号。

## 寻路操作

供 `/wayfinder` 使用。**地图**是一个文件，每个工单对应一个**子文件**。

- **地图**：`.scratch/<effort>/map.md`, 正文包含 Notes / Decisions-so-far / Fog。
- **子工单**：`.scratch/<effort>/issues/NN-<slug>.md`, 从 `01` 开始编号，正文包含问题。`Type:` 行记录工单类型（`research`/`prototype`/`grilling`/`task`); `Status:` 行记录 `claimed`/`resolved`。
- **阻塞**：顶部附近的 `Blocked by: NN, NN` 行。当列出的所有文件均为 `resolved` 时，工单解除阻塞。
- **前沿**：扫描 `.scratch/<effort>/issues/` 中开放、未阻塞且未被认领的文件，编号最小者优先。
- **认领**：开始任何工作前，将 `Status:` 设为 `claimed` 并保存。
- **解决**：在 `## Answer` 标题下追加答案，将 `Status:` 设为 `resolved`, 然后在 `map.md` 的 Decisions-so-far 中追加上下文指针（gist + 链接）。
