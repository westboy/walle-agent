# walle 项目宪章（Project Charter）

> 本宪章定义 walle 项目的工程治理目标、范围边界、权责关系与强制性原则。
> 本宪章对所有参与者（人类开发者与自动化编码助手）均具有约束力。

## 1. 目的（Purpose）

1) 统一工程规则入口，降低协作与自动化改动的不确定性。
2) 明确"允许做什么 / 禁止做什么 / 如何做"的执行标准。
3) 保障架构一致性：分层边界、事件契约、存储 schema、安全红线不被破坏。

## 2. 适用范围（Scope）

本宪章适用于本仓库全部代码与文档，包括：

- Go 后端（`internal/`、`main.go`）
- 前端（`frontend/`）
- 设计文档（`docs/`）与规则文件（`.rule/`）
- 数据库迁移（`internal/storage/migrations/`）

## 3. 定义（Definitions）

### 3.1 规则等级

- 现状（AS-IS）：当前仓库已落地的真实状态。未明确要求迁移时，修改应优先与现状保持一致。
- 推荐（SHOULD）：目标态或新增代码的推荐写法。与现状冲突时，默认仅对新增代码生效。
- 强制（MUST）：必须执行。
- 禁止（MUST NOT）：硬性红线。任何情况下不得违反；与示例或现状冲突时，以禁止为最高优先级。

### 3.2 迁移态（Partial Migration）

同一主题同时存在"现状"与"推荐"时，项目处于部分迁移阶段：

- 未明确要求迁移：不得为追求推荐写法而大面积改造既有代码。
- 明确要求迁移：可按目标进行模块级改造，并保证编译、测试、运行通过。

## 4. 工程治理原则（Engineering Principles）

### 4.1 单一事实来源（Single Source of Truth）

- 规则以 `.rule/` 为唯一权威来源；`AGENTS.md` 仅是入口。
- 前后端契约以 `internal/events/stream_event.go` 为唯一权威；前端绑定由工具生成，禁止手改。
- 数据库结构以迁移文件为唯一权威，禁止直接改库。
- 依赖版本以 `go.mod` / `frontend/package.json` 为唯一权威。

### 4.2 复用优先（Reuse First）

- 引入新实现前，必须先确认 Eino / eino-ext / Wails / 已落地的内部包是否已提供能力；不得重复实现流式协议、工具 schema 推断、事件总线等。

### 4.3 边界清晰（Clear Boundaries）

- 分层依赖方向：`services` → `agent` / `provider` / `tools` / `hooks` / `skills` / `memory` → `storage` / `eventbus` / `events`。
- 禁止反向依赖（如 `agent` import `services`）；禁止循环依赖。
- 数据访问只经 `storage/` 各 repo；事件只经 `eventbus`。

### 4.4 安全与合规（Security & Compliance）

- 不得硬编码密钥；不得在日志与轨迹中打印敏感信息。
- 不得引入绕过 workspace 校验、绕过审批、绕过 Hook 的文件与命令执行路径。

## 5. 权责（Roles & Responsibilities）

### 5.1 规则维护者

- 维护工程契约内容与更新；对"禁止事项"进行增补与纠偏。

### 5.2 代码提交者（含自动化编码助手）

- 变更必须满足工程契约。
- 规则冲突或缺失时，必须在执行前发起澄清或变更请求，不得按历史习惯自行补充。

## 6. 交付物结构（Deliverables）

- `AGENTS.md`：规则入口（本文件的导航，不承载规则正文）。
- `.rule/project-charter.md`：项目宪章（目标、范围、原则、权责、规则等级）。
- `.rule/engineering-contract.md`：工程契约（可执行条款）。
- `.rule/contract-index.md`：工程契约索引（主题索引 / 关键词索引）。
- `.rule/package-structure.md`：包结构细则（工程契约 §3.1 配套）。
- `docs/architecture-design.md`：总体架构设计；`docs/mN-*.md`：里程碑详细设计。

## 7. 争议与例外处理（Disputes & Exceptions）

1) 禁止事项优先。
2) 必须突破现状约束时，需明确迁移目标与影响范围。
3) 必须引入例外时，以"新增条款"形式写入工程契约，说明适用范围、风险与回滚策略。
