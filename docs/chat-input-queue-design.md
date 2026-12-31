# 桌面对话输入队列与立即插话｜详细开发方案

> 状态：已按 P1–P5 核心范围实施并通过自动化测试（工程契约新增 §5.12；追加迁移 `0056_chat_input_queue.sql`）。  
> 基线：2026-12-31，`main@08dba9bce6d7`；未擅自执行 Git 提交，工作区既有无关改动保留原样。  
> 适用范围：Wails 主窗口普通聊天（文本、附件、显式任务关联、已激活完全访问会话显式复用、立即插话）。  
> 边界：同 Run 内注入用户文本的 mid-Run steer、首次完全访问确认后台化、Plan/Goal/对比自动入队不在本期范围；未执行人工 Windows GUI 真机点击验收的部分在交付说明中单独标注。

---

## 1. 结论与推荐架构

推荐采用 **“Run 级持久输入队列 + 安全插话调度 + 任务上下文续接”**：

- 用户输入先进入 SQLite 队列，不直接写入消息表，也不直接进入模型。
- 同一会话最多一个前台普通聊天 Run；不同会话可以并行。
- 普通发送自动决定“空闲立即执行 / 忙时排队”。
- 立即插话绑定用户看到的目标 Run，先精确结束目标 Run，再以新 Run 补充当前任务。
- 队列由后端调度，不依赖前端页面是否打开，也不依赖可能丢失的 `done` 事件。
- 保留现有 Eino ADK、`DesktopChatRunner`、Run、任务检查点、审批和完全访问链路，不引入常驻 `TurnLoop`、Redis 或外部消息中间件。

核心不变量：

1. 一条用户指令最多物化一个 Run。
2. 队列项在物化前不是消息，不产生模型、工具、附件工作区交付或任务副作用。
3. Run、用户消息、助手占位、任务认领、附件认领和队列项绑定必须在同一事务提交。
4. 队列不能绕过 Engine 前台占用、Plan/Goal 准入、任务核验、审批和完全访问校验。
5. 已接收只表示输入已持久化，不表示已执行；结果未知的副作用不得自动重放。
6. 立即插话是“结束当前 Run → 新 Run 接续”，不是向运行中的模型注入文本，也不回滚已完成修改。

---

## 2. 现状基线

以下为编写方案时核对到的实现事实，实施前需重新确认。

| 现状 | 代码位置 | 对设计的影响 |
|---|---|---|
| `Engine.active` 以 `conversationID → runID` 限制同会话前台 Run | `internal/agent/engine.go` | 队列必须复用同一占用机制，不能另建一套忙闲判断 |
| `run` 与 `RunPrepared` 两处分别占用和释放 `active` | `engine.go` | 需要统一前台预留令牌，覆盖准备中、启动和收尾 |
| `startPrepared` 在 goroutine 内才登记 `e.cancels` | `engine.go` | 存在刚启动就取消却找不到 cancel 的窗口，需前移登记 |
| `release` 直接 `delete(e.active, conversationID)` | `engine.go` | 迟到释放可能误删后续 Run，需按 RunID/令牌条件释放 |
| `startPrepared` 返回单值 `done` channel，完全访问 `watch` 已消费 | `internal/services/full_access_service.go` | 队列不得再读 `done`，需独立的前台释放通知 |
| `EventDone` 先于 `release()` 发布 | `engine.go` | 前端收到 `done` 时后端可能仍忙，队列只能由释放信号推进 |
| `DesktopChatRunner` 为桌面普通聊天装配单 Run 分段推进 | `internal/agent/desktop_chat_runner.go` | 队列 Run 必须继续走该入口，保留自动分段能力 |
| 手动续作由 `ContinueTask` 创建新 Run，存储层已有请求幂等 | `internal/services/conversation_task_service.go`、`internal/storage/task_continuation_repo.go` | 插话默认复用 `supplement`，不新造续作链 |
| 数据库启动会删除所有 `message_id IS NULL` 的附件 | `internal/storage/db.go` | 队列附件必须增加归属，否则重启会被删除 |
| 附件认领只检查 `message_id IS NULL` | `internal/storage/attachment_repo.go` | 需防止普通发送抢走队列附件，也防止草稿删除误删队列附件 |
| 当前最大迁移号为 `0055` | `internal/storage/migrations/` | 计划追加 `0056_chat_input_queue.sql`，实施时复查 |
| 前端运行中仍可输入，但 Enter 被吞、粘贴/附件被禁、发送按钮换成停止按钮 | `frontend/src/components/Composer.vue` | 需区分“运行中”“提交中”“队列等待”，开放忙时输入 |
| 前端 `send()` 有全局 `busy` 拦截 | `frontend/src/stores/conversation.ts` | 普通发送改走统一提交入口，不能只在 UI 层拼接发送/排队 |
| 普通问答可能没有 `conversation_task_changed` | `frontend/src/stores/conversation.ts` | 队列启动需独立事件携带 Run/消息 ID，前端据此接管流 |

---

## 3. 范围与非目标

### 3.1 一期范围

- 桌面主窗口普通聊天文本。
- 忙时排队、暂停、恢复、删除、清空、置顶、上下移动。
- 立即插话、连续插话、精确取消目标 Run。
- 插话默认补充当前普通会话任务。
- 附件排队、编辑、持久归属。
- 已激活完全访问会话的显式复用。
- 多会话并行、切换会话、重启恢复。

### 3.2 不纳入一期

- 同 Run 内注入用户文本的 mid-Run steer。
- 计划生成/细化/实施、Goal、多模型对比、后台任务、IM、CLI、子智能体的自动排队。
- 首次完全访问确认的后台化。
- 跨会话工作区锁。
- 外部命令恰好执行一次；只能保证输入派发幂等和结果未知不重放。

### 3.3 与工程契约的关系

推荐方案符合现行 §5.5、§5.7、§6、§7、§10.2：每条用户指令仍对应独立 Run，自动分段仍在同一 Run 内，完全访问仍按会话授权 + Run grant 模型执行。

但“预 Run 输入队列”是新的持久业务事实，现行 `.rule` 没有完整条款。P0 必须新增队列语义、附件归属、重启恢复、暂停与插话区别等规则，不能按历史习惯直接实现。

---

## 4. 产品语义与交互

### 4.1 操作定义

| 操作 | 快捷键/入口 | 当前 Run | 队列行为 |
|---|---|---|---|
| 普通发送 | Enter / 发送按钮 | 不打断 | 空闲立即执行；忙时追加普通队尾 |
| 立即插话 | Ctrl+Enter / 插话按钮 | 精确取消目标 Run | 插入优先区，按插话 FIFO 执行 |
| 优先执行 | 队列项“置顶” | 不打断 | 移到普通区队首，不能越过已接受插话 |
| 暂停队列 | 托盘按钮 | 当前 Run 继续 | 停止自动认领下一条 |
| 继续队列 | 托盘按钮 | 不变 | 重新检查队头后恢复 |
| 停止生成 | 停止按钮 | 停止当前 Run | 有待办则同时暂停队列；无待办则不留下永久暂停 |
| 清空 | 二次确认 | 不停止当前 Run | 只删除可编辑等待项；交接中禁用 |
| 换行 | Shift+Enter | 不执行 | 输入框换行 |

中文输入法组合期间不提交；无可插话目标时禁用插话，不把 Ctrl+Enter 静默降级成普通发送。

### 4.2 推荐默认决策

除非 P0 评审明确否决，否则按以下默认实施：

1. “插入”指立即插话，采用“取消当前 Run → 新 Run 补充任务”。
2. 用户停止时保留队列并暂停，避免“点停止后所有消息继续自动跑”。
3. 普通排队消息不自动继承上一个任务；只有显式任务关联或插话才绑定任务。
4. 重启恢复队列但不自动执行。
5. 每会话最多 50 条未派发项。
6. 队列启动失败或队头准入失败时暂停，不无限重试。

### 4.3 界面结构

```text
┌─────────────────────────────────────────────────────┐
│ 正在修改登录页面……                                  │
│ ✓ 已读取相关组件                                    │
│ ● 正在修改样式                                      │
├─────────────────────────────────────────────────────┤
│ 待执行 3 条 · 自动继续中             [暂停] [清空]    │
│ 1. 不要修改后端接口                [置顶][编辑][删除] │
│ 2. 检查移动端适配                  [置顶][编辑][删除] │
│ 3. 最后执行完整测试                [置顶][编辑][删除] │
├─────────────────────────────────────────────────────┤
│ 注意，保持现有接口兼容……                            │
│ [＋] [预设] [模型]     [■ 停止] [立即插话] [↑ 排队]  │
│ Enter 排队 · Ctrl+Enter 立即插话 · Shift+Enter 换行  │
└─────────────────────────────────────────────────────┘
```

队列托盘为空时隐藏；暂停、阻塞或交接中必须保持可见。

---

## 5. 模块划分与依赖

### 5.1 新增文件

| 文件 | 职责 |
|---|---|
| `internal/storage/migrations/0056_chat_input_queue.sql` | 队列表、队列表、附件归属和索引 |
| `internal/storage/chat_queue_repo.go` | SQL、事务、幂等、CAS、租约、恢复 |
| `internal/storage/chat_queue_models.go` | 存储模型与输入输出结构 |
| `internal/agent/chat_queue_policy.go` | 纯函数：排序、暂停、状态转换、错误分类 |
| `internal/agent/chat_queue_manager.go` | 每会话 worker、唤醒、认领、派发、恢复协调 |
| `internal/agent/chat_queue_dispatcher.go` | 定义调度器窄接口，避免 agent 反向依赖 services |
| `internal/services/chat_queue_service.go` | Wails DTO、参数校验、服务编排 |
| `internal/services/chat_queue_dispatcher.go` | 复用 DesktopChatRunner、完全访问和取消逻辑 |
| `frontend/src/stores/chatQueue.ts` | 队列状态、修订、请求代次 |
| `frontend/src/components/ChatQueueBar.vue` | 队列托盘 |
| `docs/chat-input-queue-design.md` | 本文 |

### 5.2 修改文件

| 文件 | 修改内容 |
|---|---|
| `internal/agent/engine.go` | 前台预留令牌、取消前移登记、条件释放、释放通知、`ErrConversationBusy` |
| `internal/agent/desktop_chat_runner.go` | 支持携带前台预留的桌面 Run 入口 |
| `internal/storage/run_repo.go` | `PrepareRunInput` 增加队列 claim，并在准备事务内绑定队项 |
| `internal/storage/attachment_repo.go` | 队列附件归属、认领、删除、引用清理 |
| `internal/storage/db.go` | 启动清理保留队列附件 |
| `internal/events/stream_event.go` | 新增 `chat_queue_changed` 事件和 payload |
| `internal/app/app.go` | 装配 Manager、Dispatcher、启动恢复和停机顺序 |
| `internal/services/chat_service.go` | 统一提交入口、公开停止与内部让位拆分 |
| `internal/services/full_access_service.go` | 抽取可复用的内部启动/取消核心，支持队列预留 |
| `frontend/src/components/Composer.vue` | 忙时输入、Enter/Ctrl+Enter、停止与发送并存、草稿快照 |
| `frontend/src/stores/conversation.ts` | 统一提交、队列事件接管、未认领流缓存、恢复对账 |
| `frontend/src/api/index.ts` | 导出生成的队列 API 和模型 |

### 5.3 依赖方向

```text
services.ChatService
  ├─ agent.ChatQueueManager
  │    ├─ storage.ChatInputQueueRepo
  │    ├─ agent.Engine
  │    └─ agent.ChatQueueDispatcher（接口）
  └─ services.chatQueueDispatcher（实现）
       ├─ DesktopChatRunner
       ├─ fullAccessState
       └─ Engine 内部取消入口
```

`agent` 不 import `services`；Dispatcher 接口由 `agent` 定义、`app` 注入 services 实现。

---

## 6. 领域模型与状态机

### 6.1 术语

- **Queue**：会话级输入队列控制记录。
- **Item**：一条尚未物化为正式消息的用户输入。
- **Claim**：worker 对队项的短期认领租约。
- **Reservation**：Engine 前台占用令牌，覆盖 preparing 与 running。
- **Steer batch**：同一目标 Run 下连续接受的插话集合。

### 6.2 队项状态

```text
queued
  ├─ 普通认领 ─────────────→ starting ──Prepare 提交──→ started
  ├─ 有效插话 ─→ interrupting ──目标 Run 安全结束──┘
  ├─ 删除 ──────────────────────────────────────────→ cancelled
  └─ 准入失败 ─────────────→ blocked ──修正并复核──→ queued
```

| 状态 | 含义 | 可编辑/移动/删除 | 说明 |
|---|---|---|---|
| `queued` | 等待认领 | 是 | 普通等待态 |
| `interrupting` | 已认领插话，正在等待目标 Run 结束 | 否 | 取消请求已发出，不能假装未发生 |
| `starting` | 已取得前台预留，正在准备 Run | 否 | 不得与 Prepare 竞争删除或重排 |
| `started` | 已物化为 Run | 否 | 队列派发终态，执行结果看 `runs` |
| `blocked` | 准入失败，需用户处理 | 是 | 队头阻塞时整队暂停 |
| `cancelled` | 用户移除 | 否 | 保留幂等墓碑至会话删除 |

补充规则：

- `interrupting/starting` 只有在确认未创建 Run 时才能回退或转 blocked。
- Prepare 提交结果未知时保持 `starting`，按 RequestID/RunID 查询，禁止直接重试。
- `started` 后不再维护第二套执行状态机；Run 失败不会把队项改回 queued。
- 终态项可以清理正文和附件引用，但必须保留 RequestID、digest、RunID 和时间戳。

### 6.3 队列控制状态

`chat_input_queues` 保存：

- `revision`：每次队列变更单调递增。
- `paused`：是否暂停自动认领。
- `pause_reason`：`manual / user_cancelled / restart / run_failed / item_blocked / recovery_failed`。
- `active_item_id`：当前 `interrupting/starting` 项；Run 物化后清空。

暂停只阻止自动派发，不阻止用户继续入队；显式插话也必须在队列未暂停时接受。

### 6.4 排序规则

1. `steer` 优先于 `auto`。
2. 同优先级按 `position, created_at, id` 排序。
3. 多个插话批次按接受顺序排列；同一批次内部 FIFO。
4. 普通“置顶”只移动到普通区首位，不能越过插话。
5. `blocked` 队头不能被自动跳过。
6. `starting/interrupting` 占用唯一活动项，禁止同会话第二个活动项。

### 6.5 暂停矩阵

| 事件 | 队列动作 |
|---|---|
| 手动暂停 | `paused=manual`，当前 Run 继续 |
| 用户停止且有待办 | 先 `paused=user_cancelled`，再精确停止目标 |
| 用户停止且无待办 | 只停止当前 Run，不留永久暂停 |
| 插话让位 | 不设置暂停 |
| 前序 Run `done` | 未暂停则认领下一项 |
| 前序 Run `failed` | `paused=run_failed`，不重跑失败 Run |
| 非预期取消、撤权、停机 | 暂停并保留真实原因 |
| 队头准入失败 | 队项 `blocked`，队列 `paused=item_blocked` |
| Plan/Goal 活跃 | 不暂停队列，但 worker 等待，队项原因显示 `waiting_special_mode` |
| 应用重启 | 非空队列 `paused=restart`，零自动执行 |

---

## 7. 存储设计

### 7.1 迁移原则

- 追加 `0056_chat_input_queue.sql`，实施时确认最大号仍为 0055。
- 不修改 `0028`、`0048`、`0049` 等已应用迁移。
- 所有时间使用现有仓储的 UTC `DATETIME` 约定。
- 外键、参数化 SQL、事务和 `_txlock=immediate` 沿用现有存储规范。

### 7.2 拟议 DDL

```sql
-- 契约冻结：只追加迁移。队项是预 Run 输入，不是消息。
CREATE TABLE chat_input_queues (
  conversation_id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
  revision        INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
  paused          INTEGER NOT NULL DEFAULT 0 CHECK (paused IN (0, 1)),
  pause_reason    TEXT NOT NULL DEFAULT '',
  active_item_id  TEXT NOT NULL DEFAULT '',
  updated_at      DATETIME NOT NULL,
  CHECK ((paused = 0 AND pause_reason = '') OR (paused = 1 AND pause_reason <> ''))
);

CREATE TABLE chat_input_queue_items (
  id                      TEXT PRIMARY KEY,
  conversation_id         TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  request_id              TEXT NOT NULL,
  request_digest          TEXT NOT NULL,
  delivery                TEXT NOT NULL CHECK (delivery IN ('auto', 'steer')),
  steer_batch_id          TEXT NOT NULL DEFAULT '',
  state                   TEXT NOT NULL CHECK (state IN (
                            'queued', 'interrupting', 'starting', 'started', 'blocked', 'cancelled')),
  position                INTEGER NOT NULL CHECK (position >= 0),
  revision                INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
  content                 TEXT NOT NULL DEFAULT '',
  model_ref               TEXT NOT NULL DEFAULT '',
  preset_id               TEXT NOT NULL DEFAULT '',
  reasoning_effort        TEXT NOT NULL DEFAULT '',
  approval_mode           TEXT NOT NULL DEFAULT '',
  workspace_identity      TEXT NOT NULL DEFAULT '',
  full_access_session_id  TEXT NOT NULL DEFAULT '',
  target_run_id           TEXT NOT NULL DEFAULT '',
  task_id                 TEXT NOT NULL DEFAULT '',
  task_action             TEXT NOT NULL DEFAULT '',
  expected_task_revision  INTEGER NOT NULL DEFAULT 0,
  lease_token             TEXT NOT NULL DEFAULT '',
  run_id                  TEXT,
  reason_code             TEXT NOT NULL DEFAULT '',
  created_at              DATETIME NOT NULL,
  updated_at              DATETIME NOT NULL,
  started_at              DATETIME,
  finished_at             DATETIME,
  UNIQUE (conversation_id, request_id),
  CHECK (run_id IS NULL OR run_id <> ''),
  CHECK (state <> 'started' OR run_id IS NOT NULL),
  CHECK (state NOT IN ('starting', 'interrupting') OR lease_token <> '')
);

CREATE UNIQUE INDEX idx_chat_queue_one_active
  ON chat_input_queue_items(conversation_id)
  WHERE state IN ('starting', 'interrupting');

CREATE UNIQUE INDEX idx_chat_queue_waiting_position
  ON chat_input_queue_items(conversation_id, position)
  WHERE state IN ('queued', 'interrupting', 'starting', 'blocked');

CREATE INDEX idx_chat_queue_order
  ON chat_input_queue_items(conversation_id, delivery, position, created_at, id);
CREATE INDEX idx_chat_queue_target_run
  ON chat_input_queue_items(target_run_id) WHERE target_run_id <> '';
CREATE INDEX idx_chat_queue_run
  ON chat_input_queue_items(run_id) WHERE run_id IS NOT NULL;

ALTER TABLE chat_attachments
  ADD COLUMN queue_item_id TEXT REFERENCES chat_input_queue_items(id) ON DELETE SET NULL;

CREATE INDEX idx_chat_attachments_queue
  ON chat_attachments(queue_item_id) WHERE queue_item_id IS NOT NULL;

CREATE TABLE chat_queue_attachment_refs (
  item_id       TEXT NOT NULL REFERENCES chat_input_queue_items(id) ON DELETE CASCADE,
  ordinal       INTEGER NOT NULL,
  attachment_id TEXT NOT NULL REFERENCES chat_attachments(id) ON DELETE CASCADE,
  source        TEXT NOT NULL CHECK (source IN ('new', 'explicit', 'inherited')),
  PRIMARY KEY (item_id, ordinal),
  UNIQUE (item_id, attachment_id)
);
```

### 7.3 Request digest

建议使用带版本号的 canonical JSON 后计算 SHA-256：

```text
v1
+ conversationId
+ delivery
+ steerBatchId/targetRunId
+ content
+ modelRef
+ presetId
+ reasoningEffort
+ approvalMode
+ workspaceIdentity
+ fullAccessSessionId
+ taskId/taskAction/expectedTaskRevision
+ ordered attachment refs (id, source, ordinal)
```

规则：

- `(conversation_id, request_id)` 唯一。
- 同键同 digest 返回当前队项；已 started 时回读 Run/消息 ID；已 cancelled 时返回 cancelled，不复活。
- 同键不同 digest 返回 `request_conflict`。
- 编辑只改变执行内容和项修订，不改变原始 digest；用原请求重试仍返回编辑后的当前状态。
- RequestID 由前端按一次提交意图生成，超时重试复用；正文变化后生成新 RequestID。

### 7.4 附件归属

- 新附件入队时：`message_id IS NULL`、`queue_item_id=NULL`，事务内写 `queue_item_id` 和队列引用。
- 历史附件只写队列引用，不改变原 `message_id`。
- 物化时，新附件必须满足 `queue_item_id=itemID`；普通发送不得抢走 `queue_item_id` 非空的附件。
- 物化后设置 `message_id`、`ordinal`、`endpoint_hash`，并清空 `queue_item_id`。
- 删除/取消队项只释放该项独占的新附件；历史附件不删除。
- 对象清理必须同时检查 `message_id`、`run_attachment_refs`、`chat_queue_attachment_refs` 和 `queue_item_id`。

---

## 8. 仓储 API 与事务边界

### 8.1 拟议存储结构

```go
type ChatQueueDelivery string

const (
    ChatQueueDeliveryAuto  ChatQueueDelivery = "auto"
    ChatQueueDeliverySteer ChatQueueDelivery = "steer"
)

type ChatQueueItemState string

const (
    ChatQueueItemQueued       ChatQueueItemState = "queued"
    ChatQueueItemInterrupting ChatQueueItemState = "interrupting"
    ChatQueueItemStarting     ChatQueueItemState = "starting"
    ChatQueueItemStarted      ChatQueueItemState = "started"
    ChatQueueItemBlocked      ChatQueueItemState = "blocked"
    ChatQueueItemCancelled    ChatQueueItemState = "cancelled"
)

type ChatQueueItem struct {
    ID                     string
    ConversationID         string
    RequestID              string
    Delivery               ChatQueueDelivery
    SteerBatchID           string
    State                  ChatQueueItemState
    Position               int
    Revision               int64
    Content                string
    ModelRef               string
    PresetID               string
    ReasoningEffort        string
    ApprovalMode           string
    WorkspaceIdentity      string
    FullAccessSessionID    string
    TargetRunID            string
    TaskID                 string
    TaskAction             string
    ExpectedTaskRevision   int64
    RunID                  string
    ReasonCode             string
    CreatedAt              time.Time
    UpdatedAt              time.Time
}

type ChatQueueSnapshot struct {
    ConversationID string
    Revision       int64
    Paused         bool
    PauseReason    string
    ActiveItemID   string
    Items          []ChatQueueItem
}

type ChatQueueItemDetail struct {
    Item        ChatQueueItem
    Attachments []ChatQueueAttachment
}

type ChatQueueAttachment struct {
    ID        string
    Name      string
    MediaType string
    Size      int64
    Source    string
}

type ChatQueueClaim struct {
    ConversationID string
    ItemID         string
    LeaseToken     string
    QueueRevision  int64
    Item           ChatQueueItem
}

type ChatQueueDispatchResult struct {
    RunID              string
    UserMessageID      string
    AssistantMessageID string
    Existing           bool
}
```

### 8.2 Repo 方法

```go
type ChatInputQueueRepo struct { /* db */ }

func (r *ChatInputQueueRepo) Submit(ctx context.Context, input SubmitChatQueueItemInput) (*ChatQueueSubmitResult, error)
func (r *ChatInputQueueRepo) GetSnapshot(ctx context.Context, conversationID string) (*ChatQueueSnapshot, error)
func (r *ChatInputQueueRepo) GetItemDetail(ctx context.Context, conversationID, itemID string) (*ChatQueueItemDetail, error)
func (r *ChatInputQueueRepo) UpdateItem(ctx context.Context, input UpdateChatQueueItemInput) (*ChatQueueSnapshot, error)
func (r *ChatInputQueueRepo) MoveItem(ctx context.Context, input MoveChatQueueItemInput) (*ChatQueueSnapshot, error)
func (r *ChatInputQueueRepo) DeleteItem(ctx context.Context, input DeleteChatQueueItemInput) (*ChatQueueSnapshot, error)
func (r *ChatInputQueueRepo) Clear(ctx context.Context, input ClearChatQueueInput) (*ChatQueueSnapshot, error)
func (r *ChatInputQueueRepo) SetPaused(ctx context.Context, input SetChatQueuePausedInput) (*ChatQueueSnapshot, error)
func (r *ChatInputQueueRepo) ClaimForInterrupt(ctx context.Context, input ClaimChatQueueInterruptInput) (*ChatQueueClaim, error)
func (r *ChatInputQueueRepo) ClaimForStart(ctx context.Context, input ClaimChatQueueStartInput) (*ChatQueueClaim, error)
func (r *ChatInputQueueRepo) ReleaseClaim(ctx context.Context, input ReleaseChatQueueClaimInput) error
func (r *ChatInputQueueRepo) MarkBlocked(ctx context.Context, input BlockChatQueueItemInput) error
func (r *ChatInputQueueRepo) Recover(ctx context.Context) (*ChatQueueRecoveryReport, error)
```

### 8.3 事务边界

#### 接收事务

1. 校验会话存在、用户输入非空、参数合法。
2. 按 RequestID 查重并比对 digest。
3. 检查未派发项数量 `< 50`。
4. 解析有序附件引用，绑定新附件到队项。
5. 插入队列控制记录和队项，递增队列修订。
6. 提交后发布 `chat_queue_changed` 并唤醒 manager。

#### 认领事务

- 插话先 `ClaimForInterrupt`，不占 Engine 前台槽。
- 普通项先由 manager 取得 Engine 前台预留，再 `ClaimForStart`。
- 条件更新必须匹配 `conversation_id + item_id + expected_revision + state + lease_token`。
- 认领失败释放本次预留并重读，不算业务失败。

#### 物化事务

扩展 `storage.PrepareRunInput`：

```go
type ChatQueueRunClaim struct {
    ConversationID string
    ItemID         string
    LeaseToken     string
    QueueRevision  int64
}

type PrepareRunInput struct {
    // ...existing fields...
    QueueClaim *ChatQueueRunClaim
}
```

`RunRepo.Prepare` 在以下时点调用 `bindChatQueueRun(ctx, tx, claim)`：

- 正常创建 Run、消息、任务、附件、进度 manifest 之后，`tx.Commit` 之前；
- `TaskContinuation` 命中幂等重放、返回既有 Run 的分支，同样先绑定再提交。

`agent.RunOptions` 增加包内字段 `chatQueueClaim *storage.ChatQueueRunClaim`，仅 `DesktopChatRunner.RunReserved` 等受信入口可设置；Wails DTO 不能直接传租约或 Run grant。

绑定 SQL 必须满足：

```sql
UPDATE chat_input_queue_items
SET state = 'started', run_id = ?, lease_token = '', started_at = ?, finished_at = ?, updated_at = ?
WHERE id = ? AND conversation_id = ? AND state = 'starting' AND lease_token = ?;
```

`RowsAffected != 1` 时整个 Prepare 回滚。

#### 收尾

- Run 终态仍由现有 `RunRepo.Finish` 事务处理。
- Engine 释放前台后通知 manager。
- manager 查询持久 Run 状态和队列快照，再决定暂停或派发下一项。
- 队项绑定清理使用 `active_item_id` 条件匹配，迟到通知不能清除新活动项。

---

## 9. Engine 前台预留与并发算法

### 9.1 拟议接口

```go
var ErrConversationBusy = errors.New("conversation is already generating")

type ForegroundReservation struct {
    ConversationID string
    RunID          string
    Token          string
}

func (e *Engine) ReserveForeground(ctx context.Context, conversationID string) (*ForegroundReservation, error)
func (e *Engine) ReleaseForeground(reservation *ForegroundReservation)
func (e *Engine) ForegroundRunID(conversationID string) (string, bool)
func (e *Engine) SetForegroundObserver(observer func(conversationID, runID string, running bool))
```

约束：

- `ReserveForeground` 只在 `e.mu` 内写 `active`，不执行 SQL、模型或 IO。
- 预留时立即创建并登记 cancel context，消除“刚启动就取消”的窗口。
- `ReleaseForeground` 使用 `sync.Once`，并仅在 `active[conversationID] == reservation.RunID` 且令牌匹配时删除。
- observer 在锁外调用，只发提示；manager 必须重新查询数据库，不能把通知当事实。
- 现有 `run`、`RunPrepared`、Plan/Goal 前台入口统一改用预留令牌。
- 队列 Dispatcher 通过 `DesktopChatRunner.RunReserved` 采用已有预留，不能再次占用。

拟议桌面预留入口：

```go
func (r *DesktopChatRunner) RunReserved(
    ctx context.Context,
    reservation *ForegroundReservation,
    conversationID, content, modelRef, presetID string,
    options RunOptions,
) (*storage.Message, *storage.Message, <-chan RunResult, error)

func (r *DesktopChatRunner) RunFullAccessReserved(
    ctx context.Context,
    reservation *ForegroundReservation,
    content string,
    attachmentIDs []string,
    scope *FullAccessScope,
    authorization storage.FullAccessAuthorization,
    finalizeAttachments func([]storage.RunAttachmentRefInput) (string, error),
    validateScope func(context.Context) error,
    onScopeChanged func(),
    continuation *RunTaskContinuation,
) (*storage.Message, *storage.Message, <-chan RunResult, *tools.FullAccessGrant, error)
```

`agent` 定义、`services` 实现的调度器窄接口：

```go
type ChatQueueDispatcher interface {
    CheckDispatch(ctx context.Context, item storage.ChatQueueItem) error
    Dispatch(ctx context.Context, reservation *ForegroundReservation, claim storage.ChatQueueClaim) (storage.ChatQueueDispatchResult, error)
    CancelTarget(ctx context.Context, conversationID, runID string) error
}
```

`CheckDispatch` 在持有前台预留后执行 Plan/Goal、任务、工作区、模型、预设、附件和完全访问复核；`CancelTarget` 只做内部让位，不暂停队列。

### 9.2 每会话 worker

每个有待办的会话最多一个 worker：

```text
循环：
  读取队列快照
  若队列空且无在途托管 Run：退出
  若 paused：等待唤醒
  若队头 blocked：保持暂停，等待用户处理
  若队头 steer：
      若同批次首项：ClaimForInterrupt → 内部取消目标 Run
      等待目标 Run 释放
      若目标已变成无关 Run：blocked(steer_target_changed)
      若同批次后续项：等待前序队列 Run 结束，不取消它
  若队头 auto/可启动 steer：
      ReserveForeground
      若 busy：释放/等待前台释放通知
      ClaimForStart
      Dispatcher.CheckDispatch
      Dispatcher.Dispatch
      等待 Engine 前台释放通知
      查询 Run 持久终态
      按暂停矩阵继续或暂停
```

实现要求：

- worker 不持 DB 事务或 Engine 锁等待模型、工具、取消或附件交付。
- 唤醒源：提交、编辑、移动、删除、恢复、Engine 前台变化、Plan/Goal 状态变化、窗口恢复焦点。
- 使用合并唤醒信号；事件丢失不能导致永久停滞，需低频快照对账。
- worker 退出与新建在同一管理锁下交接，避免丢唤醒。
- worker 通过 `lifecycle.Manager.Begin` 登记，停机时先停止认领，再等待退出。

拟议 Manager 对外接口：

```go
func (m *ChatQueueManager) Wake(conversationID string)
func (m *ChatQueueManager) TryStart(ctx context.Context, conversationID string) (*storage.ChatQueueDispatchResult, bool, error)
func (m *ChatQueueManager) BeginStop(ctx context.Context) error
func (m *ChatQueueManager) Wait(ctx context.Context) error
```

`TryStart` 只尝试当前会话队头，不等待其他队列；第二个返回值表示是否已启动。忙、暂停、特殊模式或队头不可认领时返回 `started=false, err=nil`，由提交接口按 queued 处理；只有内部异常才返回 error。

### 9.3 Plan/Goal 与队列的互斥

- 队列取得前台预留后，Dispatcher 再检查 Plan/Goal 状态。
- Plan/Goal 激活必须在设置活跃状态前先取得同一会话前台预留或等价位；不得先写 `active` 再等待 Run。实施时重点核对 `internal/agent/goal.go`、`internal/services/goal_service.go`、`internal/services/plan_service.go` 的激活与 Run 启动顺序。
- Goal 两轮之间的空档仍保持 Goal active，队列检查后拒绝派发。
- 后台 Run 继续按现有隔离策略执行，不占用普通前台队列位。

### 9.4 取消竞态

- cancel 函数在 goroutine 启动前登记。
- 用户停止与插话让位竞争时，用户停止优先：先写 `paused=user_cancelled`，再取消目标。
- 插话取消只调用内部 `cancelRunInternal`，不得调用会暂停队列的公开停止入口。
- 取消目标前再次核对 `expectedActiveRunID`；目标已变化时返回 `steer_target_changed`，绝不误停新 Run。

---

## 10. 统一提交与派发流程

### 10.1 拟议 Wails DTO

```go
type ChatInputSubmitInput struct {
    ConversationID        string
    RequestID             string
    Delivery              string // auto / steer
    Content               string
    ModelRef              string
    PresetID              string
    ReasoningEffort       string
    ApprovalMode          string
    AttachmentIDs         []string
    ExpectedActiveRunID   string // steer 必填
    TaskID                string
    LegacyRunID           string
    TaskAction            string // continue / supplement
    ExpectedTaskRevision  int64
    FullAccessSessionID   string
}

type ChatInputSubmitResultDTO struct {
    OK                  bool
    Disposition         string // started / queued / rejected
    ErrorCode           string
    Message             string
    Snapshot            *ChatQueueDTO
    ItemID              string
    RunID               string
    UserMessageID       string
    AssistantMessageID  string
    Revision            int64
}
```

预期业务冲突通过 DTO 的 `OK/ErrorCode/Message/Snapshot` 返回，Go `error` 只用于取消、存储、内部失败等异常，避免前端解析英文错误字符串。

#### 队列快照与变更 DTO

```go
type ChatQueueItemDTO struct {
    ID                    string   `json:"id"`
    Delivery              string   `json:"delivery"`
    State                 string   `json:"state"`
    Position              int      `json:"position"`
    Revision              int64    `json:"revision"`
    ContentPreview        string   `json:"contentPreview"`
    AttachmentCount       int      `json:"attachmentCount"`
    ModelRef              string   `json:"modelRef,omitempty"`
    PresetID              string   `json:"presetId,omitempty"`
    TaskID                string   `json:"taskId,omitempty"`
    TaskAction            string   `json:"taskAction,omitempty"`
    TargetRunID           string   `json:"targetRunId,omitempty"`
    RunID                 string   `json:"runId,omitempty"`
    ReasonCode            string   `json:"reasonCode,omitempty"`
    AllowedActions        []string `json:"allowedActions"`
    CreatedAt             int64    `json:"createdAt"`
}

type ChatQueueAttachmentDTO struct {
    ID        string `json:"id"`
    Name      string `json:"name"`
    MediaType string `json:"mediaType"`
    Size      int64  `json:"size"`
    Source    string `json:"source"`
}

type ChatQueueItemDetailDTO struct {
    Item        ChatQueueItemDTO       `json:"item"`
    Content     string                 `json:"content"`
    Attachments []ChatQueueAttachmentDTO `json:"attachments"`
}

type ChatQueueDTO struct {
    ConversationID   string            `json:"conversationId"`
    Revision         int64             `json:"revision"`
    Paused           bool              `json:"paused"`
    PauseReason      string            `json:"pauseReason,omitempty"`
    ActiveItemID     string            `json:"activeItemId,omitempty"`
    ActiveRunID      string            `json:"activeRunId,omitempty"`
    ActiveMessageID  string            `json:"activeMessageId,omitempty"`
    Items            []ChatQueueItemDTO `json:"items"`
    CanSubmit        bool              `json:"canSubmit"`
    CanSteer         bool              `json:"canSteer"`
    CanQueueAttachments bool          `json:"canQueueAttachments"`
}

type ChatQueueMutationResultDTO struct {
    OK         bool          `json:"ok"`
    ErrorCode  string        `json:"errorCode,omitempty"`
    Message    string        `json:"message,omitempty"`
    Snapshot   *ChatQueueDTO `json:"snapshot,omitempty"`
}
```

`ContentPreview` 只返回服务端截断后的安全摘要；完整正文和附件元数据通过 `GetChatQueueItem` 按需读取。`AllowedActions` 由服务端计算，前端不自行推导。

#### 其他输入结构

```go
type UpdateChatQueueItemInput struct {
    ConversationID       string
    ItemID               string
    ExpectedQueueRevision int64
    ExpectedItemRevision int64
    Content              string
    AttachmentIDs        []string
    ModelRef             string
    PresetID             string
    ReasoningEffort      string
    ApprovalMode         string
}

type MoveChatQueueItemInput struct {
    ConversationID        string
    ItemID                string
    ExpectedQueueRevision int64
    ExpectedItemRevision  int64
    Direction             string // up / down / top
}

type DeleteChatQueueItemInput struct {
    ConversationID        string
    ItemID                string
    ExpectedQueueRevision int64
    ExpectedItemRevision  int64
}

type ClearChatQueueInput struct {
    ConversationID        string
    ExpectedQueueRevision int64
    Confirm               bool
}

type SetChatQueuePausedInput struct {
    ConversationID        string
    ExpectedQueueRevision int64
    Paused                bool
}

type StopChatQueueCurrentInput struct {
    ConversationID      string
    ExpectedQueueRevision int64
    ExpectedActiveRunID string // 可空；用于防止停止迟到的新 Run
}
```

#### ChatService 方法

所有方法挂在现有 `ChatService`，避免新增 Wails Service 注册面：

```go
func (s *ChatService) SubmitChatInput(input ChatInputSubmitInput) (*ChatInputSubmitResultDTO, error)
func (s *ChatService) GetChatQueue(conversationID string) (*ChatQueueDTO, error)
func (s *ChatService) GetChatQueueItem(conversationID, itemID string) (*ChatQueueItemDetailDTO, error)
func (s *ChatService) UpdateChatQueueItem(input UpdateChatQueueItemInput) (*ChatQueueMutationResultDTO, error)
func (s *ChatService) MoveChatQueueItem(input MoveChatQueueItemInput) (*ChatQueueMutationResultDTO, error)
func (s *ChatService) DeleteChatQueueItem(input DeleteChatQueueItemInput) (*ChatQueueMutationResultDTO, error)
func (s *ChatService) ClearChatQueue(input ClearChatQueueInput) (*ChatQueueMutationResultDTO, error)
func (s *ChatService) SetChatQueuePaused(input SetChatQueuePausedInput) (*ChatQueueMutationResultDTO, error)
func (s *ChatService) StopChatQueueCurrent(input StopChatQueueCurrentInput) (*ChatQueueMutationResultDTO, error)
```

`StopChatQueueCurrent` 覆盖“starting 尚无 RunID”的停止场景：暂停队列、取消前台预留或精确停止已物化 Run；目标变化时返回冲突，不误停新 Run。旧 `CancelRun` 保留兼容，并在有待办时增加用户停止的暂停语义。

所有队列方法都必须校验会话归属；涉及 itemId 的方法还要校验 item 属于该会话。跨会话 ID 只能定位，不能返回正文、附件或变更权限。


### 10.2 普通发送时序

`SubmitChatInput` 始终先持久化，再尝试空闲快速派发。`Manager.TryStart` 与后台 worker 共用同一会话派发互斥：空闲且准入通过时同步完成 Reserve/Claim/Dispatch 并返回 `started`；忙、暂停或特殊模式活跃时立即返回 `queued`。快速派发失败但输入已接收时，返回 blocked/queued 快照，不把已持久化输入当作未提交。

```text
Composer
  → ChatService.SubmitChatInput(auto)
  → QueueRepo.Submit（持久化）
  → 返回 queued 或 started
  → Manager.Wake
  → Engine.ReserveForeground
  → QueueRepo.ClaimForStart
  → Dispatcher.CheckDispatch
  → Dispatcher.Dispatch
  → DesktopChatRunner.RunReserved
  → RunRepo.Prepare（原子绑定队项）
  → 发布 chat_queue_changed（携带 Run/消息 ID）
  → 启动 ADK goroutine
  → Run 终态提交
  → Engine 释放前台并通知 Manager
  → Manager 查询终态并派发下一项
```

### 10.3 立即插话时序

```text
Composer(Ctrl+Enter, expectedActiveRunId=A)
  → SubmitChatInput(steer)
  → 校验 A 属于当前会话、普通桌面 Run、无 Plan/Goal
  → 持久化 S，steerBatchId=A
  → Manager.ClaimForInterrupt(S)
  → 再次核对当前前台仍是 A
  → cancelRunInternal(A)（不暂停队列）
  → A 保存真实终态、任务检查点、操作证据
  → Engine 释放前台
  → Manager.ReserveForeground
  → ClaimForStart(S)
  → 查询 A 的 Task，默认 supplement
  → RunRepo.Prepare 创建 R2 并绑定 S
  → R2 携带 S 和 A 的持久历史/检查点执行
```

### 10.4 连续插话

S1、S2 都在 A 活跃时提交：

```text
A（目标 Run）
 ↓ 被 S1 精确取消
S1 → R2
 ↓ S2 不取消 R2，等待 R2 结束
S2 → R3
 ↓
普通队列 B → C
```

实现上以 `steer_batch_id=A` 识别同批次：

- 首项负责取消 A。
- 后续项只等待同批次前序 Run，不把前序 Run 当作“目标变化”。
- 若等待期间出现批次外的无关 Run，后续项 blocked。
- 用户停止优先于整个批次；未派发项保留，恢复后不再自动取消其他 Run。

---

## 11. 任务续作与上下文

### 11.1 普通排队项

- 未显式关联任务：按普通新 Run 发送，共享会话历史，不自动继承旧 Task。
- 显式关联任务：保存 `TaskID + Action`；入队时的 `ExpectedRevision` 用于审计和提交时检查，派发时读取最新修订并重新执行领域准入。

### 11.2 插话项

目标 Run 收尾后：

1. `taskRepo.GetByRun(conversationID, targetRunID)` 查任务。
2. 有普通 `chat/legacy` 任务且允许补充：使用 `supplement` 和派发时最新任务修订。
3. 任务 `needs_review`、写冲突阻塞、熔断不允许补充、任务已完成/已结束：队项 blocked，不静默脱离任务。
4. 无任务可用：按普通新 Run 接续。
5. 用户可选择“作为新任务发送”，显式清除任务关联后重新入队。

### 11.3 复用能力

- 复用 `prepareTaskContinuation` 的实时准入。
- 复用工作区漂移核对、检查点加载、操作事实注入和新审批。
- 复用 `RequireFreshApproval`，插话不继承旧 Run grant。
- 不自动重放未知副作用；只有领域规则明确允许时才继续。

---

## 12. 附件、配置与完全访问

### 12.1 附件

- 排队期间不交付到工作区。
- 只有 `starting` 且通过附件认领后，现有 `deliverWorkspaceAttachments` 才执行。
- 编辑队项时原子替换附件引用；旧新附件释放，历史引用保留。
- 取消队项时只清理该项独占的新附件。
- 重启测试必须验证附件字节和顺序可读，不只验证数据库行存在。

### 12.2 模型、预设与审批

- 入队冻结 `modelRef/presetId/reasoningEffort/approvalMode`。
- 派发重新验证模型、预设、工作区和附件能力。
- 预设删除、模型路由变化、附件不兼容时 blocked，不静默替换。
- 入队不撤权、不改变当前 Run 审批档位；档位在真正启动时生效。
- 普通审批项启动时若需要切换完全访问会话，沿用现有撤权语义；提交阶段不做副作用。

### 12.3 完全访问

- 队项必须显式携带 `FullAccessSessionID`。
- 提交时只做基础会话归属与活跃检查；派发时完整复核范围、修订、模型、预设、工具身份、Hook 和工作区。
- 每个新 Run 独立签发 grant；停止当前 Run 只结束当前 grant，保留会话授权。
- 授权撤回、范围漂移或重启后：队项 blocked，不降级、不后台弹确认。
- 首次完全访问确认仍走前台原流程，不进入后台队列。
- 队列 manager 不消费完全访问 `done`，只依赖 Engine 前台释放通知和持久状态。

---

## 13. 事件契约与前端接管

### 13.1 新事件

```go
EventChatQueueChanged EventType = "chat_queue_changed"

type ChatQueueChangedPayload struct {
    ConversationID  string `json:"conversationId"`
    Revision        int64  `json:"revision"`
    ItemID          string `json:"itemId,omitempty"`
    State           string `json:"state,omitempty"`
    ReasonCode      string `json:"reasonCode,omitempty"`
    ActiveRunID     string `json:"activeRunId,omitempty"`
    ActiveMessageID string `json:"activeMessageId,omitempty"`
}
```

规则：

- 事务提交后经 `eventbus.Publish("chat:event", ...)` 发布。
- 只含安全 ID、修订和原因码，不含正文、附件名、路径或授权材料。
- `OmitDiagnostics=true`；补充测试确认诊断轨迹不记录队列事件。
- 事件只提示刷新，不能作为业务状态来源。

### 13.2 启动事件竞态

`RunRepo.Prepare` 提交后、ADK goroutine 启动前，由 Engine 发布带 `activeRunId/activeMessageId` 的队列事件，避免纯问答增量早于队列事件到达。

前端仍需维护有界“未认领流事件”缓存：

- 按 `conversationId + runId + messageId` 缓存 delta/thinking/usage/done。
- 队列事件到达后按身份接管并回放。
- 缓存有条目数和字节上限；超出丢最旧，并通过持久消息对账恢复。

### 13.3 前端改造

#### `Composer.vue`

- `inputDisabled` 不再由 `sending` 推导。
- 区分 `running`、`submitting`、`queuePending`。
- 运行中允许输入、粘贴、添加/移除附件。
- Enter 普通提交，Ctrl+Enter 插话，Shift+Enter 换行，IME 组合期间忽略。
- 停止与发送按钮并存；发送按钮在忙时显示“排队”。
- 每次提交捕获草稿快照和稳定 RequestID；确认接收后才消费对应草稿。
- 超时显示“提交结果待确认”，同快照同键重试。

#### `stores/chatQueue.ts`

- 按会话缓存快照、修订和查询代次。
- 迟到修订直接丢弃。
- 后台刷新失败静默，不写全局错误横幅。
- 提交、编辑、移动、删除、暂停、恢复、清空统一走 store。

#### `stores/conversation.ts`

- 提取 `adoptForegroundRun(conversationId, runId, messageId, revision)`。
- 队列事件与发送回执共用接管逻辑。
- 旧 Run 的 done 只能结束自己的绑定。
- `resumeConversationRun` 优先检查队列快照中的活跃 Run，再检查任务。
- 非当前会话只更新运行状态，切回后按持久快照恢复。

---

## 14. 恢复、停机与异常

### 14.1 启动恢复

在 `recoverInterrupted` 中、Run/任务恢复之后增加队列恢复：

1. `starting` 且 `run_id IS NULL`：重置 queued，清租约。
2. `starting` 且已有 `run_id`：核对 Run 归属和终态，不重复派发。
3. `interrupting`：清租约并回到 queued，不重发取消。
4. 非空等待队列：`paused=restart`。
5. 完全访问队项：会话授权不跨进程恢复，标 blocked `full_access_session_unavailable`。
6. 单会话恢复失败只记脱敏日志并暂停该会话，不阻断其他会话和应用启动。

重启后绝不自动调用模型、工具或交付附件。

### 14.2 停机

1. 停止接收新队列提交。
2. Manager 停止认领并取消 worker。
3. 取消在途准备与 Run，沿用现有 FinishContext 落终态。
4. 等待 worker、Run、工具收尾。
5. 关闭 SQLite，最后释放数据目录锁。

### 14.3 崩溃点

| 崩溃点 | 恢复要求 |
|---|---|
| 接收提交后未回包 | RequestID 可找回队项，不重复插入 |
| 认领后未 Prepare | starting 无 run_id，重启回 queued |
| Prepare 提交后未启动 | started 有唯一 run_id，重启不重派 |
| Run 已结束未清 active | 按持久终态恢复，队列暂停待用户继续 |
| 附件已绑定队项未物化 | 启动清理不得删除，用户可继续或移除 |

---

## 15. 错误码与用户文案

| 错误码 | 推荐中文文案 |
|---|---|
| `queue_full` | 当前对话待执行消息已达上限，请先处理部分消息。 |
| `queue_revision_conflict` | 队列已更新，请刷新后重试。 |
| `request_conflict` | 同一请求标识已用于不同内容，请重新提交。 |
| `steer_target_required` | 当前没有可插话的运行，请使用普通发送。 |
| `steer_target_changed` | 当前运行已变化，未停止新的运行，请刷新后再选择。 |
| `queue_item_locked` | 该消息正在启动或停止，暂时不能修改。 |
| `queue_paused` | 队列已暂停，请先继续队列。 |
| `special_mode_active` | 当前计划或目标尚未结束，消息会在可执行时继续。 |
| `full_access_session_unavailable` | 完全访问会话授权已失效，请重新确认或改用普通审批。 |
| `task_review_required` | 当前任务有操作需要核对，请先处理。 |
| `workspace_changed` | 工作区已变化，请重新核对后再继续。 |
| `attachment_unavailable` | 附件已失效，请重新添加。 |
| `model_route_changed` | 模型配置已变化，请重新选择。 |
| `run_prepare_failed` | 消息启动失败，队列已暂停，请查看详情后重试。 |

后端错误文案与前端映射保持同一口径；SQL、堆栈、URL、路径和英文错误不得进入用户可见文本。

---

## 16. 测试设计

### 16.1 单元测试

- `internal/agent/chat_queue_policy_test.go`
  - steer/auto 排序、同批次 FIFO、置顶边界。
  - 状态转换合法矩阵。
  - 暂停矩阵与用户停止优先级。
  - Request digest 一致/冲突。
- `internal/agent/engine_foreground_reservation_test.go`
  - 并发预留只有一个成功。
  - 取消在准备态可用。
  - 条件释放不误删新 Run。
  - observer 不在锁内执行。

### 16.2 真实 SQLite 测试

- `internal/storage/chat_queue_repo_test.go`
  - 升级、CRUD、CAS、幂等、容量上限。
  - Prepare 绑定失败全事务回滚。
  - 错误租约不能绑定 Run。
- `internal/storage/chat_queue_attachment_test.go`
  - 队列附件重启后保留。
  - Discard 不删除队列附件。
  - 普通发送不能抢走队列附件。
  - 取消只清理独占新附件。

### 16.3 Engine/Service E2E

使用临时 `WALLE_DATA_DIR`、真实迁移、fake 模型和阻塞工具：

- 连排 A/B/C，严格一对一消息和 Run。
- 纯问答无任务事件时也能接管流。
- 输出、审批、写文件、Shell 四类插话。
- S1/S2 同批次只取消 A。
- 用户停止与插话竞争。
- Goal 两轮间隙和 Plan 活跃时不抢占。
- 完全访问续接、撤权、重启和 watcher 不抢读 done。
- 事件丢失、增量早到、旧 done 迟到。
- 停机时 worker、Run 和 SQLite 关闭顺序。

### 16.4 前端测试

- `frontend/src/stores/chatQueue.test.ts`
- `frontend/src/components/ChatQueueBar.test.ts`
- `frontend/src/components/Composer.queue.test.ts`
- `frontend/src/stores/conversation.queue.test.ts`

覆盖 IME、Shift+Enter、Ctrl+Enter、迟到回执不清新草稿、修订丢弃、队列事件接管和切会话恢复。

### 16.5 验收矩阵

| 编号 | 场景 | 通过条件 |
|---|---|---|
| Q01 | A 输出中发送 B/C，切会话再回来 | 最多一个前台 Run；A/B/C 各一对消息；B/C 执行前不进模型历史 |
| Q02 | 同键并发、超时重试、删除后重试、同键改正文 | 最多一个项和一个 Run；删除不复活；不同 digest 冲突 |
| Q03 | 并发移动/删除、50 条上限 | 旧修订拒绝；草稿和当前 Run 不受影响 |
| Q04 | 输出/审批/写文件/Shell 中插话 | 无新旧副作用并发；修改保留；未知结果不重放 |
| Q05 | S1/S2 指向 A，旧停止事件迟到 | 只取消 A；S1/S2 各执行一次；旧事件不解绑新 Run |
| Q06 | 暂停、停止、让位交错，A 恰好自然结束 | 用户停止优先；自然完成不伪装取消 |
| Q07 | 错误租约、Prepare 失败、崩溃注入 | 无孤立消息、无双认领；重启零自动调用 |
| Q08 | 新附件+历史引用、丢弃草稿、重启、删除 | 文件内容与顺序正确；未派发不写工作区；历史对象不误删 |
| Q09 | 完全访问续接、撤权、范围变化、重启 | 每 Run 独立 grant；失效阻塞；watcher 正常 |
| Q10 | Goal 间隙、Plan 激活、后台并行 | 特殊模式不被抢占；等待项不丢 |
| Q11 | 通知丢失、增量早到、旧 done、极速纯问答 | 历史与忙闲一致，不串流、不重复气泡 |
| Q12 | IME、换行、快速提交后继续打字、切会话 | 组合键不误发；迟到回执不清除新草稿 |
| Q13 | 关机时有 worker、命令和待执行项 | SQLite 在收尾后关闭；重启显示暂停与真实原因 |

---

## 17. 开发工作包

### P0：规则与设计评审

- [ ] 确认插话深度、停止语义、普通队列任务关联默认值。
- [ ] 在 `.rule/engineering-contract.md` 新增队列条款并更新 `contract-index.md`。
- [ ] 规则修订独立评审、独立提交。
- [ ] 核对 Plan/Goal/对比/后台所有启动入口。

退出条件：评审通过，规则与本文一致；不改业务行为。

### P1：存储底座

- [ ] 追加 `0056_chat_input_queue.sql`。
- [ ] 实现 `chat_queue_repo.go` 和模型。
- [ ] 实现幂等、CAS、租约、排序、容量、恢复。
- [ ] 修改附件归属、启动清理、Discard、claim 和对象引用检查。
- [ ] 扩展 `PrepareRunInput` 与 Prepare 原子绑定。
- [ ] 完成真实 SQLite 升级、回滚和附件测试。

退出条件：Q02、Q03、Q07、Q08 的存储部分通过。

### P2：Engine 执行协调

- [ ] 新增 `ErrConversationBusy`。
- [ ] 实现 `ReserveForeground/ReleaseForeground/ForegroundRunID`。
- [ ] 统一 `run` 与 `RunPrepared` 的预留。
- [ ] cancel 登记前移，释放改为条件删除。
- [ ] 增加前台 observer，不消费 `done`。
- [ ] Plan/Goal 激活与队列共享前置预留。
- [ ] 拆分公开停止与内部让位取消。

退出条件：无双占位、无取消窗口、无误删、无 done 抢读。

### P3：普通文本队列闭环

- [ ] 实现 Manager、Dispatcher 接口和服务实现。
- [ ] 实现 `SubmitChatInput/GetChatQueue/GetChatQueueItem/Update/Move/Delete/Clear/SetPaused/StopCurrent`。
- [ ] 新增 `chat_queue_changed` 事件和绑定生成。
- [ ] 实现 `chatQueue` store 与 `ChatQueueBar`。
- [ ] Composer 开放忙时输入、Enter 排队、停止与发送并存。
- [ ] 实现队列事件接管、未认领流缓存和恢复对账。
- [ ] 接入启动恢复和停机。

退出条件：普通文本 Q01/Q02/Q03/Q06/Q11/Q12/Q13 通过；这是首个可试用里程碑。

### P4：立即插话

- [ ] 实现 steer batch、目标核对、精确取消。
- [ ] 实现同批次后续项等待，不误取消前序 Run。
- [ ] 实现默认 `supplement`、任务阻塞和“作为新任务发送”。
- [ ] 实现用户停止优先和交接中停止。
- [ ] 优化被接替 Run 的展示和重复决策卡。

退出条件：Q04/Q05/Q06/Q07 的插话部分通过。

### P5：完整输入能力

- [ ] 开放附件排队和编辑。
- [ ] 开放已激活完全访问会话的显式复用。
- [ ] 实现授权失效、范围漂移和重启阻塞。
- [ ] 完成附件字节级验收和完全访问 E2E。

退出条件：Q08/Q09 全部通过。

### P6：加固与发布

- [ ] 并发、race、故障注入、长文本和 50 条压力测试。
- [ ] 全量门禁。
- [ ] Windows 原生 EXE 真机验收。
- [ ] 灰度开关、观测和回退演练。

退出条件：Q01–Q13 全通过，回退方案验证可执行。

---

## 18. 发布与回退

### 18.1 发布顺序

1. 先合并存储和 Engine 协调，不改变用户入口。
2. 再开放普通文本队列。
3. 再开放插话。
4. 最后开放附件、编辑和完全访问队列。

建议增加服务端能力开关，前端只在 `GetChatQueue` 的 `canSubmit/canSteer/canQueueAttachments` 等能力字段允许时显示对应入口。

### 18.2 回退顺序

1. 停止接收新队列输入。
2. 暂停待办并保留查看、复制、删除能力。
3. 等待在途准备和 Run 安全收尾。
4. 恢复旧发送入口。
5. 保留追加迁移，不删表、不删用户输入。

**不能直接运行带旧附件清理逻辑的二进制**：旧逻辑会删除 `message_id IS NULL` 的排队附件。回退版本必须包含附件保护，或先经用户确认完成待办和附件迁移并验证备份可恢复。

### 18.3 观测

记录以下安全字段，不记录正文、附件内容、令牌或完整路径：

- 队列深度、最老等待时长。
- 插话接收到目标释放的耗时。
- Prepare/派发耗时。
- RequestID 重复命中数。
- blocked 原因分布。
- 恢复项数和恢复失败数。

出现重复 Run、误取消、越权或重启自动执行时，立即停止新认领并保留现场。

---

## 19. 主要风险与对策

| 风险 | 对策 |
|---|---|
| 前端监听 done 后立刻发送，撞上后端仍忙 | 只由 Engine 释放通知驱动队列 |
| 队列与完全访问 watch 抢读 done | 队列不读 done，只查持久终态 |
| 准备阶段取消找不到 handle | 预留时登记 cancel，启动前复核 |
| 旧 release 删除新 Run | 条件匹配 RunID/Token，release once |
| Goal 两轮间隙被普通队列插入 | Goal active 状态与队列共用前置预留 |
| 重启自动执行 | 所有非空队列 paused=restart |
| 队列附件被启动清理删除 | 增加 queue_item_id，修改清理和 Discard |
| 同批次第二个插话误取消 R2 | steer_batch_id + 后续项等待策略 |
| 任务修订在排队期间变化 | 入队修订仅审计，派发读取最新修订并重新准入 |
| 完全访问授权失效后静默降级 | blocked，不降级、不后台确认 |
| Prepare 提交结果未知后重试 | RequestID/RunID 查询，不直接重派 |

---

## 20. 实施前检查清单

- [ ] 已重新读取 `.rule/project-charter.md`、`.rule/engineering-contract.md`、`.rule/package-structure.md`。
- [ ] 已确认当前最大迁移号。
- [ ] 已确认工作区未提交改动，避免覆盖无关修改。
- [ ] P0 规则条款已评审并独立提交。
- [ ] 所有新增 Service 方法有中文注释，DTO 使用 `{Xxx}DTO`。
- [ ] 前端绑定通过 `wails3 generate bindings -ts -d frontend/bindings ./...` 生成，未手改。
- [ ] 存储层不发事件，Service 不写领域状态机，agent 不反向依赖 services。
- [ ] 队列事件不含正文和敏感信息，诊断轨迹忽略该事件。
- [ ] 附件启动清理、Discard、claim、对象回收全部覆盖队列归属。
- [ ] 停止、插话让位、失败、重启四类语义分别测试。
- [ ] 提交前执行 `go build ./...`、`go vet ./...`、`go test ./...`、`pnpm --dir frontend build`、`pnpm --dir frontend test`、`gofmt -l`。
- [ ] Windows 原生 EXE 按 Q01/Q04/Q06/Q08/Q09/Q12/Q13 逐项验收并保存结果。

---

## 21. 最终推荐

按 **P0 → P1/P2 → P3 → P4 → P5 → P6** 推进。

先交付“忙时消息可以连续发送并可靠排队”，再交付“立即插话并接续任务”。不重构 Eino 执行循环，不把队列放进前端，不绕过现有 Run/任务/权限/证据模型。

这样既解决目前只能单次发送的问题，也能逐步获得接近 Codex、Claude Code 的连续纠偏体验，同时保持 walle 已有的安全边界和可审计性。
