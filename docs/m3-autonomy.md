# walle M3 · 自主执行 —— 详细设计与任务拆解

> 所属里程碑：M3（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标为自主迭代、按证据人工验收、到时执行任务，以及在诊断开启时回放已保存事件。
> 文档版本 v1.3（2026-12-14）
> Goal v2、任务来源定位及 Windows 通知已接入。第 4 章保留 2026-12-11 的验收记录，原生窗口仅完成启动冒烟的场景仍需复验。

---

## 1. 范围

### 1.1 本阶段交付

- 轨迹：`run_events` append-only 落盘 + 按 RunID 查询 + 前端轨迹视图（时间轴回放）
- Goal Engine：目标 + 可校验完成标准 + 预算控制；循环驱动、完成校验、无进展自动 blocked
- 子智能体：`task` 工具派生独立上下文子任务，结果摘要回收（串行、单层级）
- 后台任务：独立启动后台 Run，由任务中心管理并发送完成通知
- 调度器：cron 定时任务、系统闲时任务和一次性提醒。启动时恢复周期注册，一次性任务按窗口补跑。

### 1.2 明确不做（后续里程碑）

- Git Worktree 隔离并行子智能体（M6）
- 轨迹分叉（fork 新会话）——数据模型预留，UI 不做（M6）
- IM 远程下发（M6）

### 1.3 关键设计决策

**D1 轨迹订阅事件总线。** 诊断轨迹默认记录，不提供用户开关。记录器只接受显式诊断白名单，`delta/thinking` 与已有业务表承载的刷新通知不落库，遵守显式 `OmitDiagnostics` 保护，并对明确凭据脱敏；完全访问不再统一省略工具详情。任务状态、进度与实际请求计量通过独立业务记录恢复。

**D2 Goal 循环复用 M2 的 Run。** 各轮使用创建时保存的模型和预设，并记录完成标准与执行配置修订。验收模型只能根据目标、完成标准和已提交证据提出建议，不能仅凭 Agent 自述判定事实完成；用户核验实际结果后确认达成。

**D3 Goal 状态机与恢复准入。** 运行中可暂停、受阻、进入待验收、失败或终止。待验收可确认达成或继续执行。暂停和终止取消正在运行的模型、工具审批或验收请求。所有操作校验目标与会话归属；恢复前复核工作区、模型端点、预设、工具权限和未决副作用，旧审批及未知结果不得自动获得新一轮执行权。

**D4 子智能体使用独立会话和 Run。** `task` 使用中风险策略，默认选择极简预设。子任务返回摘要，不能再次派生子任务。批量派发由 [M6](m6-advanced.md) 的 `task_batch` 实现。

**D5 后台任务不阻塞前台。** `task.Manager` 通过 `RunBackgroundWithOptions` 传入任务 ID，按实际 Run 保存摘要、发布任务通知，并调用应用层注入的通知函数。

**D6 调度器三类触发。** `robfig/cron/v3` 处理周期计划，`tasks` 保存调度配置及最近一轮执行结果。重启重新注册已启用的周期计划，从下一次触发时间继续。仅错过不超过一小时的一次性任务会补跑。闲时检测目前支持 Windows。

**D7 用量和可选预算。** 新 Goal 默认不限制累计轮次、Token 或活动时长。三项相互独立，未设置上限时仍记录实际用量。工作轮和验收共用同一个目标，历史摘要也计入 Token。优先使用供应商的实际回执，缺少回执时目标进度采用本地估算。暂停、受阻、待验收和应用关闭期间不累计活动时间。恢复时沿用已消耗的轮次、Token 和活动时间。

每次请求仍检查模型上下文窗口及输入、输出上限，并尊重调用方指定的较小输出上限。仅当用户设置累计 Token 上限时，才从剩余额度中预留估算输入。未设置时间上限的目标仍可由用户取消、暂停或随应用停机。

---

## 2. 子任务拆解

| # | 子任务 | 产出物 | 依赖 | 验收标准 |
|---|---|---|---|---|
| **T1** | M3 设计文档 | 本文档 | — | 评审通过 |
| **T2** | 轨迹落盘 | 迁移 0004（goals/tasks/run_events/usage_records 四表）、`storage/trajectory_repo.go`、`storage/usage_repo.go`、eventbus 轨迹订阅者、凭据脱敏与保留期清理 | M2 | 单测：事件落盘、按 RunID 查询有序、明确凭据脱敏、保留期清理 |
| **T3** | Goal Engine | `agent/goal.go`（循环/证据化验收/活动时间预算/状态机）、`GoalService`、目标归属与恢复准入 | T2 | E2E：完成标准带来源和修订，达到验收条件后 judge 建议验收，用户确认进入 `completed`；预算、归属、恢复和未知副作用按状态机处理 |
| **T4** | 子智能体 | `task` 工具 + 独立会话派生 + 摘要回收 + 嵌套卡片事件 | M2 | E2E：主 Agent 派生子任务→子会话独立执行→摘要回填→主 Agent 基于摘要继续 |
| **T5** | 后台任务 | `engine.Run` background 参数、TaskManager、任务中心 API、系统通知 | M2 | E2E：后台 Run 不阻塞同会话新消息；完成发通知、落 result_summary |
| **T6** | 调度器 | `task/scheduler.go`（cron/idle/once）、TaskService 调度 API、启动补跑 | T5 | E2E：cron 到点触发；idle_only 任务仅在空闲时跑；一次性任务到时触发一次 |
| **T7** | 前端 | Composer 目标标签、只读 Goal 摘要、对话 Goal 决策卡片（标准/证据/验收/高级设置）、任务中心页、轨迹视图（时间轴回放） | T3–T6 | 目标无需启动表单即可创建；逐项标准与证据可核对；进度实时可见；任务中心可管理已创建的任务，执行详情可查询已保存的轨迹 |
| **T8** | E2E 验收 | 验收清单 | 全部 | 第 4 章清单通过 |

工作量粗估（1 人）：T2(1d) T3(2d) T4(1.5d) T5(1d) T6(1.5d) T7(2d) T8(1d) ≈ **10 人日**。

---

## 3. 详细设计

### 3.1 迁移 0004（T2）

```sql
CREATE TABLE run_events (
  id          TEXT PRIMARY KEY,
  run_id      TEXT NOT NULL,
  seq         INTEGER NOT NULL,
  type        TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  created_at  DATETIME NOT NULL
);
CREATE INDEX idx_run_events_run ON run_events(run_id, seq);

CREATE TABLE usage_records (
  id            TEXT PRIMARY KEY,
  run_id        TEXT NOT NULL,
  provider_id   TEXT NOT NULL,
  model         TEXT NOT NULL,
  input_tokens  INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0,
  cost_estimate REAL NOT NULL DEFAULT 0,
  created_at    DATETIME NOT NULL
);
CREATE INDEX idx_usage_run ON usage_records(run_id);

CREATE TABLE goals (
  id              TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  objective       TEXT NOT NULL,
  criterion       TEXT NOT NULL DEFAULT '',
  budget_json     TEXT NOT NULL DEFAULT '{}',
  status          TEXT NOT NULL DEFAULT 'active',
  progress_json   TEXT NOT NULL DEFAULT '{}',
  created_at      DATETIME NOT NULL,
  updated_at      DATETIME NOT NULL
);

CREATE TABLE tasks (
  id             TEXT PRIMARY KEY,
  type           TEXT NOT NULL,            -- background / cron / idle / once
  status         TEXT NOT NULL,            -- pending / running / done / error / cancelled
  run_id         TEXT,
  preset_id      TEXT NOT NULL DEFAULT 'standard',
  prompt         TEXT NOT NULL,
  schedule_cron  TEXT NOT NULL DEFAULT '', -- cron 表达式（type=cron）
  idle_only      INTEGER NOT NULL DEFAULT 0,
  result_summary TEXT NOT NULL DEFAULT '',
  next_run_at    DATETIME,
  created_at     DATETIME NOT NULL,
  finished_at    DATETIME
);
```

### 3.2 轨迹（T2）

- `TrajectoryRepo`：`Append(event)`（单条插入）、`ListByRun(runID)`（按 seq 升序）、`PurgeOlderThanBatch(days, limit)`（每批最多 500 条）
- [诊断记录器](../internal/trajectory/recorder.go)由 `internal/app` 默认装配，只将显式诊断白名单事件脱敏后追加到 `run_events`；`delta/thinking` 和业务刷新通知不落库。启动时在后台分批清理超过 90 天的记录。
- 历史瞬时轨迹与精确重复 raw thinking 通过 `walle maintenance purge-transient-events` / `purge-raw-thinking` 显式清理，默认 dry-run，`--apply` 前备份并保存 checkpoint。
- [执行详情](../frontend/src/components/RunResultPanel.vue)按会话和 Run 查询可用诊断记录。

### 3.3 Goal Engine（T3）

> Goal v2 的标准与证据始于[迁移 0025](../internal/storage/migrations/0025_goal_evidence.sql)。[迁移 0026](../internal/storage/migrations/0026_goal_review.sql)追加验收方式和逐项判断，已有标准默认为 `auto`，历史判断没有逐项数据时按空列表读取。新交互与验证范围见[验收记录](goal-plan-acceptance.md)。

#### 3.3.1 领域记录

```go
type Goal struct {
    ID, ConversationID string
    Objective          string
    CriterionRevision  int64
    ExecutionRevision  int64
    Budget             GoalBudget
    Status             string // active/paused/blocked/awaiting_review/completed/failed/cancelled
    StopReason         string // paused/blocked/failed 时的机器可读停因
    Revision           int64  // 持久状态单调修订，供事件去重和迟到响应判定
}

type GoalCriterionSet struct {
    GoalID      string
    Revision    int64
    Source      string // user / agent / mixed
    ConfirmedByUser bool
    Items       []GoalCriterionItem
}

type GoalCriterionItem struct {
    ID          string
    Text        string
    Required    bool
    Status      string // pending / satisfied / unknown
    Verification string // auto / artifact / semantic / manual
}

type GoalEvidence struct {
    ID, GoalID  string
    CriterionID string
    Kind        string // run_verification / file / artifact / work_item / user_confirmation
    RefID       string
    RunID       string
    Revision    int64
    Summary     string
}

type GoalBudget struct {
    MaxTurns            int   `json:"maxTurns"`                      // 0 表示不限
    MaxTokens           int   `json:"maxTokens"`                     // 0 表示不限
    MaxDurationMs       int64 `json:"maxDurationMs"`                 // v1 创建后的总时长
    MaxActiveDurationMs int64 `json:"maxActiveDurationMs,omitempty"` // v2 活动时长，0 或省略表示不限
}
```

目标可以直接输入。高级设置支持编辑标准、必需性和验收方式，至少保留一项必需标准。最大轮次、累计 Token 和活动时长均可留空。正整数表示上限，清空单项即可解除该项限制。「不限」清空三项草稿。「标准」填入 10 轮、200,000 Token 和 30 分钟，「精简」填入 3 轮、50,000 Token 和 10 分钟。快捷选择只修改草稿，保存后生效。

已有目标继续使用落库的正数上限，包括旧版自动写入的默认值。保存预算会暂停当前执行，保留累计用量，等待用户显式继续。旧版 `maxDurationMs` 以创建时间为起点，仅适用于 v1。v2 仅在设置了 `maxActiveDurationMs` 时计算剩余活动时长。

#### 3.3.2 创建与修订

1. 用户在 Composer 选择「目标」后直接输入并发送，模型、预设和审批档位沿用当前选择。新目标三项预算均不限，用户可在「高级设置」单独设限。
2. 单独提供标准时直接采用用户标准。普通桌面入口以自然语言目标发起，候选标准由只读推导生成。绑定目录时只开放可核实的只读工具，推导仅使用标准输出格式，避免与工程计划的 JSON 结构混用。纯问答、解释、总结、写作等以最终回答为交付的目标使用必需人工标准，由用户核验回答；推导未指定验收方式时默认 `manual`，只有存在可持久化交付物或验证结果时才使用自动、产物或语义证据标准。
3. 明确且低风险的目标可以直接启动。需要确认的目标以 `confirmation_required` 受阻，用户确认当前非空标准或编辑并保存标准后进入暂停。确认标准本身不会开始新一轮。
4. 目标需要澄清时以 `objective_required` 受阻。用户必须修改目标，原文提交无效。保存目标后，原标准复制到新的待确认修订。无必需标准时先补充，有候选标准时可确认或修订。服务端和引擎均在恢复前复核，修改预算不能消除阻断。
5. 编辑生效后暂停旧执行并保存已消耗的活动时间。修改目标或标准会产生新标准修订，旧证据和逐项判断保留在原修订。编辑预算只更新执行修订。
6. 创建请求携带幂等标识。同一会话最多一个未结束 Goal（`active / paused / blocked / awaiting_review`），同一 Goal 同时最多一个活动执行或验收请求；重复创建返回原 Goal，不得启动重复循环。

#### 3.3.3 证据化验收

每轮执行和验收使用同一个 `CriterionRevision`。引擎读取该轮已提交的验证结果、文件与产物版本、工作项及其来源 Run，形成结构化证据；最近一轮正文只作为说明，不作为事实完成的充分证据。

| 验收方式 | 判断规则 |
|---|---|
| 自动验证 `auto` | 模型建议满足时必须提供当前证据快照内有效的引用。失败、取消、未执行、结果未知的验证不能作通过证据 |
| 交付物验证 `artifact` | 引用文件或产物证据，按来源核对文件和产物版本 |
| 语义评估 `semantic` | 模型结合可核对的业务证据说明判断理由，仅有自述不能满足标准 |
| 人工验收 `manual` | 工作交付后标为待核验，模型不能代替用户确认。还在处理的项目保持待完成 |

[验收判断](../internal/agent/goal_evidence.go)校验标准 ID、修订和证据引用。模型建议提交验收，且必需项均已满足或仅余明确指定的人工待核验项时，可进入 `awaiting_review`。漏报项、自动项缺证据和未完成项仍须继续推进。逐项结果已满足验收准入时，领域层将总体决策统一收敛为 `awaiting_review`，避免模型返回矛盾的 `continue` 造成无意义多轮；仍有未完成必需项时统一保持 `continue`。

[服务端动作](../internal/agent/goal_state.go)通过 `GoalDTO.allowedActions` 返回，第一项为主操作。待验收时，用户先逐项确认必需的人工项，确认回执、条目状态与目标修订在事务中提交。所有必需项都满足后显示「确认达成」，也可选择「继续改进」。可选项不会阻止整体确认。迟到的旧修订不能确认新结果。

每次判断按目标、标准修订和来源 Run 持久化。整体判断、逐项状态、理由和证据引用在同一事务中保存。下一轮从当前标准修订读取最近判断，提供逐项目标、当前状态、差距和证据引用。对话决策卡片展示逐项理由与关联证据，人工确认保留独立回执。

#### 3.3.4 循环与状态机

```text
1. 校验创建或恢复准入，读取已提交的 Goal、完成标准和执行配置修订
2. 只检查已显式设置的轮次、累计 Token 和活动时长上限，任一耗尽 → failed
3. engine.Run（同会话追加一轮，输入 = 目标 + 标准修订 + 已验证进度 + 上轮差距）
4. 提交本轮用量、证据和检查点，再以同一修订执行 Judge
5. 达到验收条件且 Judge 建议验收 → awaiting_review；否则根据差距进入下一轮
6. 连续 3 轮没有可提交进展 → blocked，等待用户处理后继续
```

| 当前状态 | 允许动作与下一状态 | 约束 |
| --- | --- | --- |
| `active` | 用户暂停 → `paused`；临时故障 → `paused`；准入或无进展问题 → `blocked`；达到验收条件 → `awaiting_review`；预算耗尽或不可恢复错误 → `failed`；用户终止 → `cancelled` | 只有持锁进程可以推进；状态与进度在同一事务提交 |
| `paused` | 用户继续并通过准入复核 → `active`；用户终止 → `cancelled` | 不消耗活动时间，不自动重放中断操作 |
| `blocked` | 用户处理阻断原因并继续 → `active`；用户终止 → `cancelled` | 目录、权限或结果未知问题未解决前不得继续 |
| `awaiting_review` | 用户确认 → `completed`；继续执行 → `active`；用户终止 → `cancelled` | 确认必须针对当前标准与证据修订 |
| `failed` | 终态；用户以新 Goal 重新发起 | 保留预算、停因和历史证据，不直接恢复旧循环 |
| `completed / cancelled` | 终态 | 历史只读，后续工作使用新 Goal |

目标通过 `StopReason` 记录停因。用户暂停为 `user_stop`，进程中断为 `process_interrupted`，无进展为 `no_progress`。目标因已设置的预算耗尽进入 `failed` 时，停因为 `execution_failed`，`detail` 说明触及哪一项限制。前端按服务端提供的允许动作展示入口。

#### 3.3.5 归属、恢复与权限

- `Start` 使用 `conversationID + requestId`；`Pause / Resume / Cancel / Confirm` 使用 `conversationID + goalID`。Service 先验证 Goal 确实属于该会话，再调用领域状态机。跨会话操作返回明确的归属错误，不得读取目标详情或修改状态。
- 启动恢复只由数据目录持锁进程执行。遗留 `active` Goal 转为 `paused / process_interrupted`，保存累计用量和剩余活动时间；恢复过程不得发起模型或工具调用。[数据目录执行归属](architecture-design.md#421-数据目录执行归属)
- 用户继续前复核会话归属、有效工作区、模型实际端点、预设身份与版本、工具权限和未决副作用。固定模型与预设不等于可以忽略端点或权限失效；校验失败进入 `blocked` 并说明需要用户处理的内容，不静默切换配置。
- Goal 不取得或继承会话级完全访问。每次 Run 按自身有效审批策略执行，旧审批请求、旧授权和待确认操作不赋予续作权限。
- 对结果未知的副作用先进入 `blocked / unknown_effect`，按会话任务的核验契约处理。未经用户明确决定和当前准入，不得重放。
- `goal_progress` 增加 `goalId + revision`，携带状态、停因、轮次和用量。事件只用于通知刷新，前端以持久查询为准并忽略旧修订；事件丢失或乱序不得改变 Goal 状态。

单轮仍由 Eino 的迭代上限和[重复工具批次检查](../internal/agent/tool_loop.go)保护。跨轮验收以证据修订判断进展，旧版或没有证据采集器时比较输出指纹。验收请求连续出错、没有新的可核验证据或旧版持续空输出，均计入无进展判断。连续 3 轮无进展进入 `blocked / no_progress`。用户介入并继续后重置该计数，保留累计用量。

### 3.4 子智能体（T4）

[SubagentSpawner](../internal/agent/subagent.go) 通过中风险工具 `task` 接收任务简报和可选预设，创建独立的隐藏会话与子 Run。子预设受父级工具和审批上限约束，移除递归派生入口。完成后回传摘要，父消息通过 `subagent_start` 和 `subagent_end` 展示子任务。批量并发和 Worktree 隔离见 [M6](m6-advanced.md#33-并行子智能体-task_batcht4)。

### 3.5 后台任务（T5）

- `TaskService.RunBackgroundNow` 提交后台任务，独立执行并由任务中心管理。
- TaskManager 保存实际的 Run ID，并按 Run ID 提交终态与结果摘要。结果取自该 Run 对应的助手消息。任务通知经 `eventbus` 投递。
- 任务中心提供列表、取消和删除。取消正在执行的任务时终止对应 Run，晚到结果无法覆盖取消状态。删除时同时撤销调度和正在执行的 Run。
- [任务列表](../frontend/src/views/TasksView.vue)的「查看来源」与[应用内通知](../frontend/src/components/TaskNotifications.vue)复用 `useTaskSource`。列表定位最近一轮，通知优先使用发出时的会话和 Run。多轮触发后的联合验收见第 4 章。

### 3.6 调度器（T6）

- `task/scheduler.go` 每个周期计划注册一个 cron entry。回调从 SQLite 原子认领任务，跳过重复触发、运行中的周期、已停用或已删除的计划。
- 触发后由任务管理器启动后台执行，按实际 Run 收尾并发送通知。
- 闲时任务每 30 秒检查一次，要求系统连续空闲至少 5 分钟。当前实现没有 CPU 占用判断。
- 完成、失败或运行中断会保留周期计划的启用状态。取消计划会停止后续触发，已结束的周期保留最近一次结果。周期计划重启后按下一次到点执行。
- 一次性计划在一小时窗口内补跑，失败后保留失败状态。
- [Windows](../internal/task/idle_windows.go)通过 `GetLastInputInfo` 检测空闲。其他平台的[兼容实现](../internal/task/idle_other.go)返回零，闲时任务不会自动触发。

### 3.7 前端（T7）

- **Composer 目标入口**：以可退出的「目标」标签表示下一条消息的发起方式。用户直接输入目标并发送，不展示启动前的完成标准与预算表单；只有目标模糊或高风险时才进入只读澄清。
- **Goal 状态 Chip 与停靠决策卡片**：Composer 正上方以只读 Chip 显示 Goal 进行中状态和轮次，不再使用页面顶部横幅；目标决策卡片固定停靠在输入区上方，默认收起为紧凑状态栏，展开后显示完成标准修订及来源、逐项证据、Judge 理由和机器可读停因，并提供当前许可操作。任务概览只读展示目标、当前活动、token/剩余活动时间和结果。高级设置从停靠栏展开后进入，不作为启动阻塞步骤。停止当前执行复用输入区按钮并使 Goal 进入 `paused / user_stop`；终止整个 Goal 仅在展开后的决策卡片中确认。[执行概览统一设计](execution-overview-design.md)
- **任务中心页**：后台/定时/闲时/一次性任务列表（类型/状态/下次触发/结果摘要），可取消
- **轨迹视图**。`RunResultPanel` 按需加载 `TrajectoryDrawer`。普通任务概览保持只读。
- 子智能体：助手消息内嵌套任务卡片（`subagent_start/end`）

---

## 4. E2E 验收清单（T8）

> 状态：部分完成。2026-12-11 的 Goal v2 与执行概览改动已按下方记录验收；未执行或仅完成冒烟的项目保持未勾选。

**Goal**

- [x] 旧版目标循环多轮迭代后进入待验收，用户确认才达成（`TestGoalLoopCompletes`）
- [x] 旧版轮次预算耗尽（maxTurns=1）→ failed 且原因持久化（`TestGoalBudgetExhausted`）
- [x] 旧版连续相同输出 → blocked（`TestGoalNoProgressBlocked`；v1.1 仍需补充真实进展场景）
- [x] [运行时测试](../internal/agent/goal_test.go)覆盖默认不限的目标跨越旧的 10 轮和 20 万 Token 阈值、单项时长限制、验收连续失败和模型窗口保护。[服务测试](../internal/services/goal_decisions_test.go)覆盖单项设置和清空。
- [x] 明确目标通过 Composer 标签直接创建，无启动表单；推导标准记录来源与修订，模糊或高风险目标先只读澄清。
- [x] 只有模型自述完成而没有证据时，Judge 不得将对应标准判为满足；Goal 验收决策卡片展示未知项、逐项证据和 Judge 理由，用户确认后才完成。
- [x] 跨会话传入 Goal ID 不能读取或修改目标；重复创建和重复事件不会产生重复循环或覆盖新修订。
- [x] 临时故障进入可恢复暂停，预算耗尽进入失败，结果未知进入阻断且不会自动重放；前端按 `StopReason` 展示动作。
- [x] 暂停、受阻、待验收和应用关闭不消耗活动时间，继续后沿用已消耗轮次、token 与剩余活动时间。
- [x] 工作区失效、项目关闭、模型端点变化、预设或工具权限变化会阻止恢复；处理后可显式继续，旧审批和旧授权不继承。
- [x] 连续文本相同但文件、验证、产物或工作项持续前进时不误判无进展；连续 3 轮没有可提交进展才阻断。
- [ ] 用 mock 端点验证普通模型和推理模型的输出上限。每种模型同时验证执行和验收请求的参数与共享预算。
- [ ] 数据目录已被占用时，第二实例不启动恢复。取得唯一执行权后，重启将遗留 `active` Goal 转成可人工继续的状态，启动恢复无模型调用。

### 4.1 2026-12-11 Goal v2 验收记录

- 构建提交：`6e5a668`（Goal 验收卡片与恢复准入）、`a833205`（任务概览与对话决策）。
- 自动化：`go build ./...`、`go vet ./...`、`go test ./internal/...`、`npm run build`、`npm test` 全部通过；Vitest 15 个文件 / 61 个测试及 Node 13 个测试通过。
- 跨平台：`bash scripts/build.sh` 生成 Windows、Darwin、Linux 共 8 个产物。
- 浏览器：使用 mock Wails 运行时验证 Goal 直接创建、Chip、验收决策卡片、证据打开、输入区停止，以及普通任务 Chip、只读概览、操作确认和窄窗布局；控制台无新增错误。
- Windows 原生冒烟：独立数据目录 `.cache/native-acceptance/data-final` 与工作区 `.cache/native-acceptance/workspace-final`；EXE 于 2026-12-11 17:01 启动，迁移应用至 `0025_goal_evidence.sql`，WebView2 加载成功，主窗口为 1440×900。
- 未验证：原生 EXE 内的完整 Goal 创建、逐项验收、恢复与窄窗交互。UI Automation 仅取得顶层窗口，未取得 WebView2 子元素，因此不勾选原生交互项。

**子智能体**

- [x] 主 Agent 派生子任务 → 子会话独立执行 → 摘要回填（`TestSubagentTaskFlow`）
- [x] 子任务工具集移除递归入口，受父级工具和权限上限约束（`TestFilterSubagentTools`、`TestSubagentInheritsToolCeilingsAndPermissionMode`）。
- [x] 子智能体嵌套卡片（subagent_start/end 事件 + AssistantMessage）

**后台与调度**

- [x] 后台执行不阻塞前台运行（`TestBackgroundDoesNotBlock`）。
- [x] cron 任务到点执行并发通知（`TestCronTaskFires`）
- [x] 一次性任务到时触发一次后不再触发（`TestOnceTaskFires`）
- [x] 重启恢复已启用的周期计划，停用计划不恢复（`TestSchedulerRestore`）
- [ ] 重启后，周期计划等待下一次触发。用可控时钟验证一小时内错过的一次性任务只补跑一次，超出一小时的任务不补跑。
- [ ] 两轮周期执行后，从任务列表打开最近一轮，从首轮完成通知仍能打开首轮。两条入口通过会话 ID 和各自的 Run ID 查找结果。
- [ ] 闲时任务仅空闲时跑（`IdleDuration` Windows 已实现；真实空闲触发待人工确认）
- [ ] Windows 已接入 `notify.Show`，待实机核对通知送达。其他平台当前不发送系统通知。

**轨迹**

- [x] 诊断开启时可读取保存的事件，受保护的载荷按策略省略（`TestRecorderCapturesEvents`、`TestFullAccessRecorderOmitsSensitivePayloads`）。
- [x] 诊断轨迹默认记录并脱敏明确凭据；`delta/thinking` 与业务通知不落库（`TestDiagnosticEventWhitelist`、`TestRecorderOmitsTransientAndBusinessEvents`）。
- [x] 保留期每批最多 500 条清理（`TestTrajectoryPurgeBatchCommitsAtMost500Rows`）。
- [x] 历史瞬时轨迹 dry-run、备份、keyset checkpoint、受保护旧 Run 与 raw thinking 精确去重（`TestTrajectoryTransientPurge*`、`TestTrajectoryRawThinkingPurge*`）。

---

## 5. 风险与注意点

| 风险 | 对策 |
|---|---|
| Goal 持续空转 | 单轮迭代上限与重复工具批次检查、跨轮无进展阻断、人工停止和可选预算。持续有进展且未设上限时，目标可能持续消耗模型额度。 |
| judge 误判（过早 YES） | 逐项完成标准必须关联可核对证据；保存 Judge 理由并由用户验收，模型自述不能作为充分证据 |
| 恢复时配置或权限已经变化 | 继续前复核工作区、模型端点、预设和工具权限；失败进入 blocked，不静默切换或继承旧授权 |
| 重复文本掩盖真实进展 | 以检查点、文件/产物版本、验证结果和工作项变化判断进展，正文指纹只作弱信号 |
| 子智能体阻塞父 Run 过久 | 子任务有独立轮次上限；父 Run 取消时子任务级联取消 |
| 调度器在应用未运行期间错过触发 | 重启恢复周期注册。错过不超过一小时的一次性任务补跑一次。 |
| 轨迹数据膨胀 | 显式诊断白名单阻止逐 token 增长；90 天保留 + 每批最多 500 条清理；历史瞬时事件与精确重复 raw thinking 通过备份后的显式维护命令处理 |
| 闲时检测平台差异 | M3 仅 Windows 实现；其他平台文档注明降级行为 |
| 后台 Run 与会话互斥冲突 | 互斥键从 conversationID 改为 runID 维度；后台任务不占会话锁 |
