# 领域文档

工程技能在探索代码库时应如何消费本仓库的领域文档。

## 探索前，阅读这些内容

- 仓库根目录的 **`GLOSSARY.md`**, 或者
- 如果根目录存在 **`GLOSSARY-MAP.md`**, 则阅读该文件：它指向每个上下文各自的 `GLOSSARY.md`。阅读与主题相关的每一份术语表。
- **`docs/adr/`**：阅读与将要修改的区域相关的 ADR。在多上下文仓库中，还要检查 `src/<context>/docs/adr/` 中特定于上下文的决策。

如果其中任何文件不存在，**静默继续**。不要指出文件缺失，也不要建议提前创建。`/domain-modeling` 技能（通过 `/grill-with-docs` 和 `/improve-codebase-architecture` 进入）会在术语或决策真正得到解析后惰性创建这些文件。

## 文件结构

单上下文仓库（大多数仓库）：

```
/
├── GLOSSARY.md
├── docs/adr/
│   ├── 0001-event-sourced-orders.md
│   └── 0002-postgres-for-write-model.md
└── src/
```

多上下文仓库（根目录存在 `GLOSSARY-MAP.md`）：

```
/
├── GLOSSARY-MAP.md
├── docs/adr/                          ← 系统级决策
└── src/
    ├── ordering/
    │   ├── GLOSSARY.md
    │   └── docs/adr/                  ← 上下文级决策
    └── billing/
        ├── GLOSSARY.md
        └── docs/adr/
```

## 使用术语表中的词汇

当输出涉及领域概念（在问题标题、重构提案、假设或测试名称中）时，使用 `GLOSSARY.md` 中定义的术语。不要漂移到术语表明确避免的同义词。

如果所需概念尚未收录在术语表中，这是一个信号：要么你正在发明项目并未使用的语言（应重新考虑）, 要么确实存在缺口（记录下来供 `/domain-modeling` 使用）。

## 标记 ADR 冲突

如果输出与现有 ADR 矛盾，应明确指出，而不是静默覆盖：

> _与 ADR-0007（事件溯源订单）矛盾，但值得重新讨论，因为……_
