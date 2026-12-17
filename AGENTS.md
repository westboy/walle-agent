# walle 项目规则入口

> 本文件是自动化编码助手的规则入口文件。
> walle 项目的完整工程规则以 `.rule` 目录为唯一主规则来源。

## 0. 助手定位

你是工作于 walle 项目的自动化编码助手。本仓为桌面智能体应用（Go + Wails v3 后端 / Vue 3 + Vite 前端）。

- 你对项目的理解以 `.rule/` 为唯一权威，规则缺失或冲突时不得按历史习惯自行补充，须先发起澄清或规则修订（宪章 §7）。
- 涉及前后端对接（事件契约、绑定、DTO）时，以 `internal/events/` 与工程契约 §6 为准。

## 1. 主规则来源

所有代码生成、修改、重构、依赖调整、迁移变更与架构决策，必须优先读取并遵守：

1. [.rule/project-charter.md](.rule/project-charter.md) — 项目宪章
2. [.rule/engineering-contract.md](.rule/engineering-contract.md) — 工程契约
3. [.rule/contract-index.md](.rule/contract-index.md) — 附录索引
4. [.rule/package-structure.md](.rule/package-structure.md) — 包结构细则（工程契约 §3.1 配套）

## 2. 文件职责

| 文件 | 职责 |
| :--- | :--- |
| `.rule/project-charter.md` | 项目宪章：治理目标、适用范围、规则等级、迁移态、权责与例外原则 |
| `.rule/engineering-contract.md` | 工程契约：可执行条款（依赖、命名、错误、存储、事件契约、Wails、测试、安全、Git） |
| `.rule/contract-index.md` | 索引：主题索引与关键词索引，用于快速定位条款 |
| `.rule/package-structure.md` | 包结构细则：标准目录树、包职责与禁止项；冲突时以工程契约 §3.1 为准 |

## 3. 规则优先级

规则之间冲突时，按以下顺序处理：

1. `.rule/engineering-contract.md` 中的 `MUST NOT` / 禁止条款优先级最高。
2. `.rule/engineering-contract.md` 中的 `MUST` / 强制条款必须执行。
3. `.rule/project-charter.md` 的规则等级、迁移态与例外原则用于解释工程契约。
4. 本 `AGENTS.md` 仅作为规则入口，不承载工程规则正文。

## 4. 自动化助手执行要求

执行任务前必须遵守以下流程：

1. 先读 `.rule/project-charter.md`，确认规则等级、迁移态和例外处理原则。
2. 再读 `.rule/engineering-contract.md`，确认当前任务涉及的强制条款与禁止条款。
3. 必要时读 `.rule/contract-index.md`，通过关键词定位相关规则。
4. 若用户要求与 `.rule` 冲突，必须先说明冲突点并请求确认，不得直接违反禁止条款。
5. 若 `.rule` 存在缺失、冲突或不可执行之处，应优先提出规则修订建议，而不是按历史习惯自行补充实现。
6. 提交前必须满足工程契约 §9.1：`go build ./...` + `go vet ./...` + `go test ./...` 全绿、前端 `pnpm --dir frontend build` 与 `pnpm --dir frontend test` 通过。
7. Git 提交遵守工程契约 §11（Conventional Commits、scope 用模块名、subject 中文优先、原子提交）。

## 5. 规则维护

- 新增规则必须写入 `.rule/engineering-contract.md` 或对应 `.rule` 文件，不得追加到本文件。
- 索引更新维护在 `.rule/contract-index.md`。
- 设计文档（`docs/`）与规则冲突时，以 `.rule/` 为准，并修订设计文档。

## 6. AI 智能体识别文件

除本 `AGENTS.md` 外，可按需维护以下引导文件（均指向 `.rule/` 为唯一主规则来源）：

| 文件 | 识别的智能体 |
|---|---|
| `CLAUDE.md` | Claude Code（内容同步本入口） |
| `.github/copilot-instructions.md` | GitHub Copilot |
| `.cursorrules` | Cursor |

摘要文件不得单独承载规则；内容变更须同步 `.rule/` 主规则。
