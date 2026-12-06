## Agent skills

### Issue tracker

问题与规格以 Markdown 文件形式跟踪于本仓库的 `.scratch/` 目录。详见 `docs/agents/issue-tracker.md`。

### Triage labels

使用五个默认的规范 triage 标签，标签字符串与角色名称相同。详见 `docs/agents/triage-labels.md`。

### Domain docs

采用单上下文布局，在仓库根目录使用一个 `GLOSSARY.md`, ADR 位于 `docs/adr/`。详见 `docs/agents/domain.md`。

## Test environment

本机 ESP-IDF 工具链、ESP32-C5 串口映射及 Mac mini 自动化测试端现状记录在 `docs/testing-env.md`。执行编译、烧录或实机端到端验收前请先查阅该文档。

## grill me

使用 /grilling 和 /grill-with-docs 讨论设计时

必须询问： 只有当一个决定会实质影响用户可见行为、公共接口或 API、数据模式、核心状态流转，或者一旦做出就很难撤销（单向门），并且无法从现有代码或合理默认值推断时，才询问用户。
自行假定并列出： 对琐碎或容易撤销的实现细节（双向门），如内部函数签名、命名、文件布局、常规错误处理和测试脚手架，自行采用合理且抽象最少的简单方案。每轮末尾在 Assumed (override if wrong)（已作的假设，如有误可纠正）一节简短列出，不逐项提问。
给出判断： 每个关键问题标注 [One-way / High]（难以撤销／高影响）或 [Two-way / Low]（容易撤销／低影响）。用直白的话说明要权衡什么、选错后具体哪里难改，以及为什么推荐某个选项。
先定方向，再谈细节： 先问那些答案会改变后续方案走向的问题，等方向确定再谈依赖它的细节。优先选最简单、能工作的设计，不提前搭抽象；看到实际代码后，再重构需要拆分的边界。