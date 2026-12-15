# walle M1 · 对话基座 —— 详细设计与任务拆解

> 所属里程碑：M1（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标：**填 Key 后与任意 OpenAI 兼容端点多轮流式对话，重启保留历史；`StreamEvent` 契约冻结**
> 原始设计 v1.0（2026-11-26）。本文的示例和任务拆解保留 M1 阶段范围。2026-12-14 复核时，GUI 与 CLI 已共用 [internal/app](../internal/app/app.go)，事件已扩展至任务、进度、计量和模型重试。最新接口以[事件契约](../internal/events/stream_event.go)和[生成绑定](../frontend/bindings/walle-agent/internal/services/)为准。

---

## 1. 范围

### 1.1 本阶段交付

- Wails v3 + Vue 3 桌面应用，首次构建和本地热重载的前提见 [README](../README.md#快速开始)。
- SQLite 存储层（会话/消息/消息片段/Provider/设置），含迁移机制
- 事件总线 + `StreamEvent` 前后端契约（**冻结**）
- Provider 层：OpenAI 兼容协议接入（DeepSeek/GLM/Kimi/OpenAI 等共用），Key 存 OS Keychain，连通性测试
- 对话闭环：发送消息 → 后端流式调用模型 → 事件推送 → 前端增量渲染 → 落库
- 会话管理：新建/重命名/删除/列表，重启后历史恢复
- 设置页：Provider 与模型管理

### 1.2 明确不做（后续里程碑）

- 工具调用、Agent/ReAct、审批（M2）
- Skills/Hooks/记忆（M2）、Goal/子智能体/定时任务（M3）
- 插件/MCP/PTC（M4）、RAG/多模型对比/Artifacts（M5）
- Claude 原生协议、Ollama 特殊适配（M1 仅 OpenAI 兼容；Ollama 本身有 OpenAI 兼容端点，可直接用）
- 消息分支、编辑重生成（数据结构预留 `parent_id`，UI 不做）

### 1.3 关键约束

- M1 初期直接调用 Eino ChatModel。当前普通对话已复用 ADK 执行引擎，见 [§3.5](#35-chatservice-与执行引擎t5)。
- `StreamEvent` 自 M1 冻结。保留既有字段和类型，允许兼容地新增字段与事件。

---

## 2. M1 架构视图（历史阶段）

```
┌────────────────────────────────────────────────────┐
│ Vue 3 前端                                          │
│  ├─ ChatView（消息流 + 流式渲染 + 输入区）          │
│  ├─ ConversationSidebar（会话列表）                 │
│  ├─ SettingsView（Provider/模型管理）               │
│  └─ stores: conversation / config                   │
├────────────────────────────────────────────────────┤
│ Wails Bindings（ChatService / ConfigService）       │
│ Events: "chat:event"（StreamEvent 推送）            │
├────────────────────────────────────────────────────┤
│ Go 后端                                             │
│  ├─ services.ChatService ──► agent.Engine（简版）   │
│  │                             ├─ 历史组装          │
│  │                             └─ ChatModel.Stream  │
│  ├─ services.ConfigService ──► provider.Registry    │
│  ├─ eventbus.Bus（chat:event → Wails Events）       │
│  └─ storage（SQLite + migrate + Keychain）          │
└────────────────────────────────────────────────────┘
```

---

## 3. 后端详细设计

### 3.1 模块与包结构（M1 初始设计）

```
walle/
├── main.go
├── go.mod
├── wails.json
├── internal/
│   ├── services/
│   │   ├── chat_service.go      # T5
│   │   └── config_service.go    # T8
│   ├── agent/
│   │   └── engine.go            # T5：M1 简版执行引擎（非 ADK）
│   ├── provider/
│   │   ├── registry.go          # T4
│   │   ├── openai.go            # T4：OpenAI 兼容实现
│   │   └── models.go            # T4：内置端点/模型模板
│   ├── storage/
│   │   ├── db.go                # T2：打开/迁移/ WAL
│   │   ├── models.go            # T2：结构体
│   │   ├── conversation_repo.go # T2
│   │   ├── message_repo.go      # T2
│   │   └── provider_repo.go     # T2
│   ├── secret/
│   │   └── keychain.go          # T4：Keychain 读写
│   ├── eventbus/
│   │   └── bus.go               # T3
│   └── events/
│       └── stream_event.go      # T3：契约定义
└── frontend/                    # T1/T6/T7/T8
```

### 3.2 存储层（T2）

**驱动**：`modernc.org/sqlite`（纯 Go，免 CGO）。开启 `PRAGMA journal_mode=WAL`、`foreign_keys=ON`。

**数据目录。** [storage.DataDir](../internal/storage/db.go) 优先使用 `WALLE_DATA_DIR`，否则使用用户主目录下的 `.walle`（Windows 通常为 `%USERPROFILE%\.walle`）。目录包含 `walle.db` 与 `logs/`。`storage.Open` 规范化目录并取得独占锁后才打开数据库和迁移。

**迁移机制**：`schema_migrations(version INTEGER, applied_at DATETIME)`，启动时按版本号顺序执行嵌入式 SQL 文件（`embed.FS`）。M1 只有 `0001_init.sql`。

**M1 表结构**：

```sql
CREATE TABLE conversations (
  id            TEXT PRIMARY KEY,           -- uuid
  title         TEXT NOT NULL DEFAULT '新会话',
  model_id      TEXT,                        -- provider_id + model 的引用，见 providers.models_json
  system_prompt TEXT NOT NULL DEFAULT '',    -- M1 仅支持会话级自定义 system
  created_at    DATETIME NOT NULL,
  updated_at    DATETIME NOT NULL,
  pinned        INTEGER NOT NULL DEFAULT 0,
  archived      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE messages (
  id              TEXT PRIMARY KEY,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  role            TEXT NOT NULL,             -- user / assistant / system
  status          TEXT NOT NULL,             -- streaming / done / error / cancelled
  parent_id       TEXT,                      -- 预留：消息分支（M1 不用）
  run_id          TEXT,                      -- M1 每次回答生成一个 run_id（uuid）
  created_at      DATETIME NOT NULL
);
CREATE INDEX idx_messages_conv ON messages(conversation_id, created_at);

CREATE TABLE message_parts (
  id          TEXT PRIMARY KEY,
  message_id  TEXT NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL,              -- 同消息内有序
  type        TEXT NOT NULL,                 -- text / thinking / error（M1 仅这三种）
  content     TEXT NOT NULL DEFAULT '',
  created_at  DATETIME NOT NULL
);
CREATE INDEX idx_parts_msg ON message_parts(message_id, seq);

CREATE TABLE providers (
  id          TEXT PRIMARY KEY,
  type        TEXT NOT NULL,                 -- openai-compatible（M1 唯一类型）
  name        TEXT NOT NULL,                 -- 显示名，如 "DeepSeek"
  base_url    TEXT NOT NULL,
  models_json TEXT NOT NULL DEFAULT '[]',    -- [{id, name, contextWindow, capabilities, reasoningEfforts, reasoningEffort}]
  enabled     INTEGER NOT NULL DEFAULT 1,
  created_at  DATETIME NOT NULL
);

CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
```

说明：

- M1 对话就是"一条 user 消息 + 一条 assistant 消息（含若干 text part）"。`message_parts` 的 `tool_name/tool_input/tool_output` 等列**M1 不建**，M2 迁移再加——避免过度设计；但 `StreamEvent` 契约里保留这些事件的定义
- 会话标题：首条用户消息前 30 字自动生成，可重命名
- `usage_records` 表 M1 不建；`StreamEvent.usage` 事件类型保留定义，M1 只在内存中透传显示

**Repo 层**：每个表一个 repo 文件，暴露类型化方法（`CreateConversation`、`ListConversations(ctx, filter)`、`AppendMessagePart`、`UpdateMessageStatus`…）。事务：一次回答的"消息定稿 + part 落库 + 会话 updated_at"在一个事务内完成。

### 3.3 事件总线与 StreamEvent 契约（T3，冻结）

**事件总线**（M1 极简实现，M2 再加订阅者）：

```go
package eventbus

type Bus struct { /* map[topic][]chan Event + RWMutex */ }

func (b *Bus) Publish(topic string, payload any)   // 非阻塞，订阅者慢则丢弃并计日志
func (b *Bus) Subscribe(topic string) (<-chan any, func()) // 返回 channel 与退订函数
```

当前由 `internal/app` 桥接 `chat:event` 到桌面前端，诊断记录器按配置订阅总线。工具守卫在调用链中执行同步 Hook。下例展示 M1 的事件子集。

**StreamEvent 契约（完整定义，M1 实现加粗子集）**：

```go
package events

type StreamEvent struct {
    ConversationID string      `json:"conversationId"`
    MessageID      string      `json:"messageId"`
    RunID          string      `json:"runId"`
    Type           EventType   `json:"type"`
    Seq            int64       `json:"seq"`        // 同一 RunID 内单调递增，前端排序/去重依据
    Payload        interface{} `json:"payload"`
    Timestamp      int64       `json:"timestamp"`  // unix ms
}

type EventType string
const (
    EventDelta         EventType = "delta"          // ★ M1：{text: string}
    EventThinking      EventType = "thinking"       // M2+：{text: string}（推理流）
    EventToolCall      EventType = "tool_call"      // M2+：{toolCallId, name, input, status}
    EventToolResult    EventType = "tool_result"    // M2+：{toolCallId, output, error, durationMs}
    EventInterrupt     EventType = "interrupt"      // M2+：{toolCallId, name, input, riskLevel}
    EventSubagentStart EventType = "subagent_start" // M3+：{childRunId, brief}
    EventSubagentEnd   EventType = "subagent_end"   // M3+：{childRunId, summary}
    EventGoalProgress  EventType = "goal_progress"  // M3+：{goalId, turn, status, detail}
    EventPluginChanged EventType = "plugin_changed" // M4+：{pluginId, action}
    EventUsage         EventType = "usage"          // ★ M1：{inputTokens, outputTokens}
    EventDone          EventType = "done"           // ★ M1：{status: "done"|"cancelled", finishReason}
    EventError         EventType = "error"          // ★ M1：{code, message, retryable}
)
```

**契约规则**：

1. 一个 assistant 消息的生命周期事件序列：`delta`* → `usage`? → `done` | `error`（M2 起中间可穿插 `tool_call` 等）
2. 前端以 `MessageID` 定位消息、`Seq` 排序去重；`delta` 的 `text` 为**增量**而非全量
3. `done`/`error` 到达前，消息 `status=streaming`；异常退出（应用崩溃）后，启动时将 `streaming` 状态消息标记为 `error`（"运行中断"）
4. **冻结承诺**：字段只增不改不删；新增事件类型向后兼容，前端忽略未知类型

### 3.4 Provider 层（T4）

- [Registry](../internal/provider/registry.go) 从供应商仓储加载配置，`ChatModelWithEffort` 按供应商、模型和推理强度缓存实例。端点模板和模型元数据见 [models.go](../internal/provider/models.go)。
- `TestConnection(ctx, providerID)` 选择该供应商的第一个模型发送 `ping`，超时为 30 秒。连通性测试针对对话模型，不能据此确认嵌入接口可用。
- [Keychain](../internal/secret/keychain.go) 以 `provider/<id>` 标识密钥。供应商列表只返回是否存在密钥，配置与密钥变更后刷新缓存。

### 3.5 ChatService 与执行引擎（T5）

1. [ChatService](../internal/services/chat_service.go) 的 `CreateConversation(modelRef, presetID)` 创建普通未绑定会话。项目内创建和显式绑定目录由 [ProjectService](../internal/services/project_service.go) 提供。
2. `SendMessage` 接收会话、正文、模型引用、预设和推理强度。`SendMessageWithApproval` 可指定当轮审批档位。服务先检查会话计划占用，再通过 `Engine.RunWithOptions` 创建本次执行。
3. 普通 Run、用户消息、正文与助手占位在准备事务中建立。返回 `userMessageId`、`assistantMessageId`、`runId` 后，前端按 `chat:event` 接收流式更新。停止按 `CancelRun(runID)` 定位。前台执行占用与后台任务分别管理。
4. 已提交消息按服务端快照恢复，诊断轨迹独立于业务进度。分段、工具批次与重启回查详见[对话进度](conversation-progress-design.md)，工作项和跨轮恢复见 [M7](m7-work-items.md)。

### 3.6 ConfigService（T8 后端部分）

[ConfigService](../internal/services/config_service.go) 提供供应商列表、保存、删除、连通性测试、模板和运行模式列表，以及设置读写。保存时留空密钥保留原值。密钥写入、删除或注册表刷新失败时的处理见[配置回归测试](../internal/services/config_service_test.go)。

## 4. 前端详细设计

### 4.1 技术栈落地（T1/T6）

Vite、Vue 3、TypeScript、Pinia、Vue Router、Naive UI 与 UnoCSS。依赖版本以 [package.json](../frontend/package.json) 和锁文件为准。Wails 绑定由工具生成，组件经 [API 出口](../frontend/src/api/index.ts) 调用。

### 4.2 组件结构（T7）

- [路由](../frontend/src/router/index.ts) 在 `MainLayout` 中挂载 `/` 对话和 `/tasks` 任务中心。供应商与模型管理在设置弹窗内。
- [ChatView](../frontend/src/views/ChatView.vue) 组织消息列表、输入区、审批与工作区。消息分支按钮禁用，数据库的 `parent_id` 保留兼容字段。
- [MessageList](../frontend/src/components/MessageList.vue) 支持回到最新消息。用户上滚查阅历史时保留当前阅读位置。

### 4.3 Store 设计（T6/T7）

[会话 store](../frontend/src/stores/conversation.ts) 管理会话、消息、流式事件和对比组。[配置 store](../frontend/src/stores/config.ts) 管理供应商、模板和可用模型。消息进度与会话计量分别通过 [messageProgress](../frontend/src/stores/messageProgress.ts) 和 [conversationObservability](../frontend/src/stores/conversationObservability.ts) 按来源和修订恢复。

---

## 5. 子任务拆解（原始计划）

> 建议顺序：T1 → T2 → T3 → T4 可并行 T6 → T5 → T7 → T8 → T9。
> T3（契约）必须在 T5/T7 之前完成并评审，这是冻结点。

| # | 子任务 | 产出物 | 依赖 | 验收标准 |
|---|---|---|---|---|
| **T1** | 项目脚手架 | `wails3 init` 骨架、前端 Vite+Vue3+TS+Pinia+NaiveUI+UnoCSS、目录结构、`.gitignore`、dev 脚本 | — | `wails3 dev` 启动，前端页面能通过绑定调用到 Go 的 ping 方法 |
| **T2** | 存储层 | `storage/` 全部、迁移机制、`0001_init.sql`、DataDir 解析 | T1 | 单测覆盖 repo CRUD；重启进程数据不丢；级联删除会话时消息一并删除 |
| **T3** | 事件总线 + StreamEvent 契约 | `eventbus/bus.go`、`events/stream_event.go`、契约说明（本文 3.3 节定稿） | T1 | 单测：Publish/Subscribe/退订无泄漏；契约评审通过并冻结 |
| **T4** | Provider 层 + Keychain | `provider/`、`secret/keychain.go`、内置模板 | T2 | 对真实端点（或 mock server）能创建 ChatModel 并流式返回；Key 只出现在 Keychain，DB 与日志无明文 |
| **T5** | ChatService + 执行引擎 | `services/chat_service.go`、`agent/engine.go` | T2/T3/T4 | 单测 mock ChatModel：delta 顺序、done/error/cancel 三路径、同会话并发拒绝、buffer 定时落库 |
| **T6** | 前端框架 | 路由/布局/api 封装/store 骨架、Wails 事件订阅入口 | T1/T3 | 页面路由可用；能收到后端手动 Emit 的测试事件 |
| **T7** | 会话 UI | Sidebar、MessageList、Composer、流式渲染 | T5/T6 | 流式渲染流畅不卡顿；停止按钮生效；切换会话/重启后历史完整 |
| **T8** | 设置页 | ProviderPanel、ConfigService | T4/T6 | 选模板填 Key 保存 → 测试通过 → 模型出现在对话选择器；删除 Provider 后 Keychain 同步清除 |
| **T9** | 端到端联调与验收 | 验收清单全过（见第 6 章） | 全部 | 第 6 章清单 100% 通过 |

**工作量粗估**（1 人全栈）：T1(0.5d) / T2(1d) / T3(0.5d) / T4(1d) / T5(1.5d) / T6(0.5d) / T7(1.5d) / T8(1d) / T9(0.5d) ≈ **8 人日**。

---

## 6. 端到端验收清单（T9）

以下保留原生窗口及真实模型验收目标。现有 [Agent 回归](../internal/agent/engine_test.go)和[应用恢复测试](../internal/app/recovery_test.go)覆盖部分行为。模拟模型结果不能代替真实端点逐项验证。

**配置链路**

- [ ] 全新启动（无数据目录）→ 引导到设置页 → 选 DeepSeek 模板填 Key → 测试连通成功
- [ ] 自定义 OpenAI 兼容端点（如本地 Ollama `localhost:11434/v1`）免 Key 可用
- [ ] 填错 Key → 测试返回明确错误（401 识别为"密钥无效"），不 crash
- [ ] DB 文件与日志中搜索不到 API Key 明文

**对话链路**

- [ ] 新建会话 → 发送消息 → 打字机式流式输出 → 完成后消息定稿
- [ ] 连续多轮对话，模型能看到历史上下文（问"我上一句说了什么"可验证）
- [ ] 生成中点停止 → 已生成内容保留，状态为"已取消"，可继续对话
- [ ] 模型返回 reasoning 内容时（如 DeepSeek-R1）不混入正文（M1 可丢弃或按 thinking part 存储）
- [ ] 网络中断 → error 事件与错误提示，消息状态为 error，会话可继续
- [ ] 同一会话生成中再次发送 → 明确提示"正在生成中"

**持久化**

- [ ] 对话中途杀掉进程 → 重启后：历史消息完整，streaming 状态消息标记为"运行中断"
- [ ] 会话重命名/删除/置顶生效；删除会话后其消息级联删除
- [ ] 会话列表按更新时间排序

**性能**

- [ ] 长回复（>5000 token）流式渲染 UI 不卡（rAF flush 生效）
- [ ] SQLite 写入频率符合预期（500ms/2KB flush，非逐 token）

---

## 7. M1 风险与注意点

| 风险 | 对策 |
|---|---|
| Wails v3 绑定生成器问题 | 按工程契约 §6.2 重新生成并检查绑定，在 `frontend/src/api/index.ts` 统一导出，禁止手写调用协议 |
| Eino openai 组件对某些端点的兼容性（如 reasoning 字段） | T4 用真实 DeepSeek/Kimi 端点各测一次；reasoning_content 按扩展字段处理 |
| Windows 上 WebView2 缺失/过旧 | 启动检测并给出安装引导链接 |
| Keychain 在无桌面环境不可用 | 测试可显式选择进程内密钥存储，应用默认使用系统凭据库。内存模式不会跨进程保存密钥 |
| SQLite 并发写 | 单写连接 + WAL；所有写操作走 repo 层串行化 |
| 契约蔓延（M1 就想实现 M2 事件） | 评审时坚守：M1 只发 delta/usage/done/error 四种事件 |

---

## 8. M1 完成定义（原始验收目标）

1. 第 6 章验收清单全部通过（真实 DeepSeek 或 Kimi 端点实测）
2. T2–T5 后端单测通过，`go build ./...` 与 `wails3 build` 成功
3. `StreamEvent` 契约文档（3.3 节）标记为 **frozen**，后续变更只允许新增
4. 代码合入主分支，M2 设计文档可以开始编写
