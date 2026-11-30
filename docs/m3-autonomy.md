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
- 后台任务：任何 Run 可转后台，任务中心统一管理，完成发系统通知
- 调度器：cron 定时任务 + 系统闲时任务 + 一次性提醒；启动时合并补跑

### 1.2 明确不做（后续里程碑）

- Git Worktree 隔离并行子智能体（M6）
- 轨迹分叉（fork 新会话）——数据模型预留，UI 不做（M6）
- IM 远程下发（M6）

### 1.3 关键设计决策

**D1 轨迹是事件总线的订阅者，不是埋点。** `eventbus` 上新增一个订阅者，把全部 `StreamEvent` append-only 写入 `run_events`。Agent 代码零改动即获得全链路追踪——这是"事件驱动"架构的直接红利。敏感会话可关闭落盘（settings 键 `trajectory.enabled`，默认开）。

**D2 Goal 循环复用 M2 的 Run，不重写执行器。** 每轮迭代就是一次普通 `engine.Run`（带预设与工具）；Goal Engine 只负责"循环 + 校验 + 预算"三件事。完成校验用 judge prompt（同模型或更便宜的模型）：输入目标、完成标准、最近一轮输出，只许回答 `YES`/`NO` + 一句话理由。

**D3 Goal 状态机：`active → paused → (completed | blocked | failed | cancelled)`。** 连续 N 轮（默认 3） judge 判 `NO` 且输出与上轮高度相似（无进展）→ `blocked` 并通知用户介入，绝不无声空转烧钱。

**D4 子智能体 = 独立会话 + 独立 Run + 结果回收。** 主 Agent 通过 `task` 工具（medium 风险，首次审批）派生子任务：创建隐藏会话（标题=任务简报），以极简预设跑一轮，取最后 assistant 消息作为摘要回填。串行执行、单层级（子任务的工具集移除 `task`，禁止递归派生）。

**D5 后台任务不阻塞对话。** `engine.Run` 增加 `background` 参数：前台 Run 照常推送 `chat:event`；后台 Run 同样推送，但完成后由 TaskManager 发系统通知并落 `tasks.result_summary`。任务中心 API 统一查询。

**D6 调度器三态触发：cron / idle / once。** `robfig/cron/v3` 解析表达式；`tasks` 表落调度配置（`schedule_cron`、`idle_only`）；到点向指定预设的 Agent 投递提示词（创建会话或追加到指定会话）。应用托盘常驻保证触发；启动时把错过的任务合并补跑一次（coalesce）。闲时检测：Windows `GetLastInputInfo` / macOS `CGEventSourceSecondsSinceLastEventType`；Linux 不实现（视为永不空闲，文档注明）。

**D7 用量落库支撑预算。** `usage_records` 表记录每次 Run 的 token；Goal 每轮结束累计，超 `maxTokens` 即停。成本估算用模型静态价格表（`provider` 的 models_json 扩展 `price` 字段，缺省按 0 计）。

---

## 2. 子任务拆解

| # | 子任务 | 产出物 | 依赖 | 验收标准 |
|---|---|---|---|---|
| **T1** | M3 设计文档 | 本文档 | — | 评审通过 |
| **T2** | 轨迹落盘 | 迁移 0004（goals/tasks/run_events/usage_records 四表）、`storage/trajectory_repo.go`、`storage/usage_repo.go`、eventbus 轨迹订阅者、开关 | M2 | 单测：事件落盘、按 RunID 查询有序、保留期清理；关闭开关不落盘 |
| **T3** | Goal Engine | `agent/goal.go`（循环/校验/预算/状态机）、`GoalService`、前端 Goal 面板 | T2 | E2E：设定目标→多轮迭代→judge 判达成→completed；预算耗尽→failed；无进展→blocked |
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
    Status          string       // active/paused/blocked/completed/failed/cancelled
}
type GoalBudget struct {
    MaxTurns    int `json:"maxTurns"`    // 默认 10
    MaxTokens   int `json:"maxTokens"`   // 默认 200000
    MaxDurationMs int64 `json:"maxDurationMs"` // 默认 30 分钟
}
```

循环逻辑（`agent/goal.go`）：

```
1. 用户创建 Goal（自然语言 + 完成标准；缺标准时模型辅助补全，用户确认）
2. loop：
   a. 预算检查（轮次/token/时长任一超限 → failed）
   b. engine.Run（同会话追加一轮，输入 = 目标 + 当前状态 + 上轮差距）
   c. 本轮 usage 累计；推送 goal_progress{turn, status}
   d. judge 校验：达成 → completed；未达成 → 记录输出指纹
   e. 连续 3 轮输出指纹高度相似 → blocked + 通知
   f. Hook 点 GoalCompleted / GoalBlocked
3. 暂停/继续/终止经 GoalService 操作状态机
```

judge prompt（与主模型解耦，可用同模型）：

```
目标：{objective}
完成标准：{criterion}
最近一轮 Agent 输出：{lastOutput}
请判断目标是否已达成。只回答一行：YES 或 NO，然后一句话理由。
```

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
- TaskManager：任务状态机 + 结果摘要 + 完成通知（`app.Event.Emit` → 前端系统通知 + OS 通知）
- 任务中心 API：`TaskService.ListTasks(typeFilter)` / `CancelTask(id)` / `RetryTask(id)`

### 3.6 调度器（T6）

- `task/scheduler.go`：`robfig/cron/v3`；每任务一个 cron entry（可增删）
- 触发流程：到点 → 创建/复用目标会话 → `engine.Run`（background）→ 完成通知
- `idle_only`：触发时检测系统空闲（≥5 分钟无输入且 CPU 占用低）；不空闲则顺延到下个周期
- 启动补跑：`next_run_at < 启动时间` 的 cron 任务立即合并执行一次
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

- [x] 目标循环多轮迭代直至 judge 判达成（`TestGoalLoopCompletes`）
- [x] 预算耗尽（maxTurns=1）→ failed 且原因持久化（`TestGoalBudgetExhausted`）
- [x] 连续无进展 → blocked（`TestGoalNoProgressBlocked`）
- [x] 面板实时显示轮次/token/时长消耗（GoalPanel + goal_progress 事件）

**子智能体**

- [x] 主 Agent 派生子任务 → 子会话独立执行 → 摘要回填（`TestSubagentTaskFlow`）
- [x] 子任务工具集不含 `task`（`TestSubagentPresetExcludesTask` + spawner 展开 `*` 后剔除）
- [x] 子智能体嵌套卡片（subagent_start/end 事件 + AssistantMessage）

**后台与调度**

- [x] 生成中发送新消息 → 旧任务转后台继续，不阻塞（`TestBackgroundDoesNotBlock`）
- [x] cron 任务到点执行并发通知（`TestCronTaskFires`）
- [x] 一次性任务到时触发一次后不再触发（`TestOnceTaskFires`）
- [x] 应用重启后补跑/恢复（`TestSchedulerRestore`；coalesce 逻辑见 scheduler.go）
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
| 调度器在应用未运行期间静默 | 托盘常驻 + 启动 coalesce 补跑；错过的通知合并为一条 |
| 轨迹数据膨胀 | 保留期可配（默认 90 天）+ PurgeOlderThan 定期清理 |
| 闲时检测平台差异 | M3 仅 Windows 实现；其他平台文档注明降级行为 |
| 后台 Run 与会话互斥冲突 | 互斥键从 conversationID 改为 runID 维度；后台任务不占会话锁 |
