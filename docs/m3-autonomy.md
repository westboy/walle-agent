# walle M3 · 自主执行 —— 详细设计与任务拆解

> 所属里程碑：M3（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标：**Goal 自主迭代直至达成；定时任务到点执行并通知；任意 Run 可回放**
> 文档版本：v1.0（2026-11-26）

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

**D1 轨迹是事件总线的订阅者，不是埋点。** `eventbus` 上新增一个订阅者，把全部 `StreamEvent` append-only 写入 `run_events`。Agent 代码零改动即获得全链路追踪——这是"事件驱动"架构的直接红利。敏感会话可关闭落盘（settings 键 `trajectory.enabled`，默认开）。

**D2 Goal 循环复用 M2 的 Run。** 各轮使用创建时保存的模型和预设。验收模型按目标、完成标准和本轮输出提出建议，用户核验实际结果后确认达成。

**D3 Goal 状态机。** 运行中可暂停、受阻、进入待验收、失败或终止。待验收可确认达成或继续执行。暂停和终止取消正在运行的模型、工具审批或验收请求。

**D4 子智能体 = 独立会话 + 独立 Run + 结果回收。** 主 Agent 通过 `task` 工具（medium 风险，首次审批）派生子任务：创建隐藏会话（标题=任务简报），以极简预设跑一轮，取最后 assistant 消息作为摘要回填。串行执行、单层级（子任务的工具集移除 `task`，禁止递归派生）。

**D5 后台任务不阻塞对话。** `engine.Run` 增加 `background` 参数：前台 Run 照常推送 `chat:event`；后台 Run 同样推送，但完成后由 TaskManager 发系统通知并落 `tasks.result_summary`。任务中心 API 统一查询。

**D6 调度器三类触发。** `robfig/cron/v3` 处理周期计划，`tasks` 保存调度配置及最近一轮执行结果。重启重新注册已启用的周期计划，从下一次触发时间继续。仅错过不超过一小时的一次性任务会补跑。闲时检测目前支持 Windows。

**D7 用量和时限。** Goal 执行与验收共用创建时确定的截止时间和 token 预算。每次请求按剩余额度估算输入，向模型传入输出上限，按供应商返回的用量或本地估算扣减。暂停期间经过的时间仍计入截止时间。受预算的目标使用同一供应商和模型，暂停或续跑会沿用已消耗的额度。

---

## 2. 子任务拆解

| # | 子任务 | 产出物 | 依赖 | 验收标准 |
|---|---|---|---|---|
| **T1** | M3 设计文档 | 本文档 | — | 评审通过 |
| **T2** | 轨迹落盘 | 迁移 0004（goals/tasks/run_events/usage_records 四表）、`storage/trajectory_repo.go`、`storage/usage_repo.go`、eventbus 轨迹订阅者、开关 | M2 | 单测：事件落盘、按 RunID 查询有序、保留期清理；关闭开关不落盘 |
| **T3** | Goal Engine | `agent/goal.go`（循环/校验/预算/状态机）、`GoalService`、前端 Goal 面板 | T2 | E2E：多轮迭代后 judge 建议验收，用户确认后进入 `completed`。预算耗尽进入 `failed`，无进展进入 `blocked` |
| **T4** | 子智能体 | `task` 工具 + 独立会话派生 + 摘要回收 + 嵌套卡片事件 | M2 | E2E：主 Agent 派生子任务→子会话独立执行→摘要回填→主 Agent 基于摘要继续 |
| **T5** | 后台任务 | `engine.Run` background 参数、TaskManager、任务中心 API、系统通知 | M2 | E2E：后台 Run 不阻塞同会话新消息；完成发通知、落 result_summary |
| **T6** | 调度器 | `task/scheduler.go`（cron/idle/once）、TaskService 调度 API、启动补跑 | T5 | E2E：cron 到点触发；idle_only 任务仅在空闲时跑；一次性任务到时触发一次 |
| **T7** | 前端 | Goal 面板（进度/预算/暂停继续）、任务中心页、轨迹视图（时间轴回放） | T3–T6 | Goal 进度实时可见；任务中心可管理；任意 Run 可回放 |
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

- `TrajectoryRepo`：`Append(event)`（单条插入）、`ListByRun(runID)`（按 seq 升序）、`PurgeOlderThan(days)`
- eventbus 订阅者（main.go 装配）：`chat:event` → 写 `run_events`；开关关闭时订阅者直接丢弃
- 前端轨迹视图：按 RunID 拉取，时间轴展示全部事件（类型图标 + 摘要），点击展开 payload

### 3.3 Goal Engine（T3）

```go
type Goal struct {
    ID, ConversationID string
    Objective       string
    Criterion       string
    Budget          GoalBudget   // maxTurns / maxTokens / maxDuration
    Status          string       // active/paused/blocked/awaiting_review/completed/failed/cancelled
}
type GoalBudget struct {
    MaxTurns    int `json:"maxTurns"`    // 默认 10
    MaxTokens   int `json:"maxTokens"`   // 默认 200000
    MaxDurationMs int64 `json:"maxDurationMs"` // 默认 30 分钟
}
```

循环逻辑（`agent/goal.go`）：

```
1. 用户确认目标、完成标准、模型、预设和三项预算
2. loop：
   a. 预算检查（轮次/token/时长任一超限 → failed）
   b. engine.Run（同会话追加一轮，输入 = 目标 + 当前状态 + 上轮差距）
   c. 本轮 usage 累计；推送 goal_progress{turn, status}
   d. judge 建议验收 → awaiting_review。用户确认后才进入 completed
   e. 连续 3 轮输出指纹高度相似 → blocked + 通知
   f. Hook 点 GoalCompleted / GoalBlocked
3. 暂停/继续/终止/确认达成经 GoalService 操作状态机
```

验收建议使用目标所选模型，输入为目标、完成标准和该 Run 的输出。

```
目标：{objective}
完成标准：{criterion}
最近一轮 Agent 输出：{lastOutput}
根据已知信息判断是否建议交给用户验收。输出一行，以 YES 或 NO 开头并附一句理由。
```

- 当前执行和验收均通过 `max_tokens` 传递输出上限。待按所选 `ModelRef` 使用相应模型支持的字段，包括要求 `max_completion_tokens` 的推理模型。
- 当前遗留的 `active` Goal 重启后仍显示在运行中。待取得数据目录唯一执行权后，再将遗留目标转为 `paused`，保留累计用量和原截止时间，由用户决定是否续作。 [数据目录执行归属](architecture-design.md#421-数据目录执行归属)

无进展检测：对最近输出取 200 字归一化指纹（去空白/标点），连续相同判无进展。

### 3.4 子智能体（T4）

- `task` 工具（medium）：入参 `{brief, presetID?}`；执行：
  1. 创建隐藏会话（`archived=1`，标题=brief 前 40 字），预设默认 minimal
  2. 该会话工具白名单移除 `task`（防递归）
  3. `engine.Run` 同步执行（阻塞在父 Run 内——父 Agent 等待结果）
  4. 取最后 assistant 消息文本（超 2000 字截断）作为结果返回
  5. 子会话的 RunID 关联父 `run_id`（事件 `subagent_start/subagent_end`，前端嵌套卡片）
- M3 只做串行单层级；并行与 worktree 隔离在 M6

### 3.5 后台任务（T5）

- `Engine.Run` 增加 `background bool`：后台 Run 不占用会话的"活跃"互斥位（`active` map 改用 runID 维度），可与其他 Run 并发
- TaskManager 保存实际的 Run ID，并按 Run ID 提交终态与结果摘要。结果取自该 Run 对应的助手消息。任务通知经 `eventbus` 投递。
- 任务中心提供列表、取消和删除。取消正在执行的任务时终止对应 Run，晚到结果无法覆盖取消状态。删除时同时撤销调度和正在执行的 Run。
- 待补任务列表和完成通知的结果入口。列表按任务展示最近一轮状态；完成通知保留发出时的会话 ID 和本次 Run ID。打开任一入口时定位该会话的对应结果，后续周期触发不改变已发通知的落点。

### 3.6 调度器（T6）

- `task/scheduler.go` 每个周期计划注册一个 cron entry。回调从 SQLite 原子认领任务，跳过重复触发、运行中的周期、已停用或已删除的计划。
- 触发流程：到点 → 创建/复用目标会话 → `engine.Run`（background）→ 完成通知
- `idle_only`：触发时检测系统空闲（≥5 分钟无输入且 CPU 占用低）；不空闲则顺延到下个周期
- 完成、失败或运行中断会保留周期计划的启用状态。取消计划会停止后续触发，已结束的周期保留最近一次结果。周期计划重启后按下一次到点执行。
- 一次性计划在一小时窗口内补跑，失败后保留失败状态。
- 闲时检测平台实现：Windows `GetLastInputInfo`（syscall）；macOS `CGEventSourceSecondsSinceLastEventType`（cgo，M3 简化为 Windows only，其他平台记为"不支持闲时"，任务按 cron 周期跑）

### 3.7 前端（T7）

- **Goal 面板**（ChatView 顶部）：目标、完成标准、轮次/预算进度条、状态徽章、暂停/继续/终止
- **任务中心页**：后台/定时/闲时/一次性任务列表（类型/状态/下次触发/结果摘要），可取消
- **轨迹视图**（ChatView 底部抽屉）：按 RunID 时间轴回放，事件类型图标 + 摘要 + 展开 payload
- 子智能体：助手消息内嵌套任务卡片（`subagent_start/end`）

---

## 4. E2E 验收清单（T8）

> 状态：✅ 已完成（2026-11-26）。带测试引用的已由自动化 E2E 覆盖。

**Goal**

- [x] 目标循环多轮迭代后进入待验收，用户确认才达成（`TestGoalLoopCompletes`）
- [x] 预算耗尽（maxTurns=1）→ failed 且原因持久化（`TestGoalBudgetExhausted`）
- [x] 连续无进展 → blocked（`TestGoalNoProgressBlocked`）
- [x] 面板实时显示轮次/token/时长消耗（GoalPanel + goal_progress 事件）
- [ ] 用 mock 端点验证普通模型和推理模型的输出上限。每种模型同时验证执行和验收请求的参数与共享预算。
- [ ] 数据目录已被占用时，第二实例不启动恢复。取得唯一执行权后，重启将遗留 `active` Goal 转成可人工继续的状态。验证启动无模型调用，人工继续沿用累计用量和原截止时间。

**子智能体**

- [x] 主 Agent 派生子任务 → 子会话独立执行 → 摘要回填（`TestSubagentTaskFlow`）
- [x] 子任务工具集不含 `task`（`TestSubagentPresetExcludesTask` + spawner 展开 `*` 后剔除）
- [x] 子智能体嵌套卡片（subagent_start/end 事件 + AssistantMessage）

**后台与调度**

- [x] 生成中发送新消息 → 旧任务转后台继续，不阻塞（`TestBackgroundDoesNotBlock`）
- [x] cron 任务到点执行并发通知（`TestCronTaskFires`）
- [x] 一次性任务到时触发一次后不再触发（`TestOnceTaskFires`）
- [x] 重启恢复已启用的周期计划，停用计划不恢复（`TestSchedulerRestore`）
- [ ] 重启后，周期计划等待下一次触发。用可控时钟验证一小时内错过的一次性任务只补跑一次，超出一小时的任务不补跑。
- [ ] 两轮周期执行后，从任务列表打开最近一轮，从首轮完成通知仍能打开首轮。两条入口通过会话 ID 和各自的 Run ID 查找结果。
- [ ] 闲时任务仅空闲时跑（`IdleDuration` Windows 已实现；真实空闲触发待人工确认）
- [ ] OS 级系统通知（Wails v3.1.0 无 API，M3 用应用内 toast，M6 补平台实现）

**轨迹**

- [x] 任意一次 Run 可回放（提示词/工具/审批/结果全记录）（`TestRecorderCapturesEvents` + TrajectoryDrawer）
- [x] 关闭 `trajectory.enabled` 后不产生新事件（`TestRecorderDisabled`）
- [x] 保留期清理（`TestTrajectoryPurge`）

---

## 5. 风险与注意点

| 风险 | 对策 |
|---|---|
| Goal 循环空转烧钱 | 三重预算（轮次/token/时长）+ 无进展 blocked + 前端实时成本 |
| judge 误判（过早 YES） | judge prompt 要求引用完成标准逐条核对；误判时用户可"继续迭代" |
| 子智能体阻塞父 Run 过久 | 子任务有独立轮次上限；父 Run 取消时子任务级联取消 |
| 调度器在应用未运行期间错过触发 | 重启恢复周期注册。错过不超过一小时的一次性任务补跑一次。 |
| 轨迹数据膨胀 | 保留期可配（默认 90 天）+ PurgeOlderThan 定期清理 |
| 闲时检测平台差异 | M3 仅 Windows 实现；其他平台文档注明降级行为 |
| 后台 Run 与会话互斥冲突 | 互斥键从 conversationID 改为 runID 维度；后台任务不占会话锁 |
