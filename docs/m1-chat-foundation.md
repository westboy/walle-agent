# walle M1 · 对话基座 —— 详细设计与任务拆解

> 所属里程碑：M1（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标：**填 Key 后与任意 OpenAI 兼容端点多轮流式对话，重启保留历史；`StreamEvent` 契约冻结**
> 文档版本：v1.0（2026-11-26）

---

## 1. 范围

### 1.1 本阶段交付

- Wails v3 + Vue 3 项目脚手架，`wails3 dev` 前后端联调可用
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

- **M1 直接用 Eino 的 ChatModel 流式调用，不接 ADK。** ADK 的 ReAct/工具循环是 M2 内容；但消息历史组装、事件翻译的代码要按"M2 可复用"来设计（见 3.5）
- `StreamEvent` 协议一次设计完整（含 M2+ 的事件类型），M1 只实现子集，但**字段结构不允许再改**——这是前后端并行开发的前提

---

## 2. M1 架构视图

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

### 3.1 模块与包结构（M1 子集）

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

**数据目录**：`~/.walle/`（Windows：`%APPDATA%/walle/`），含 `walle.db`、`logs/`。目录路径由 `storage.DataDir()` 统一解析，允许 `WALLE_DATA_DIR` 环境变量覆盖（方便开发隔离）。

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

M1 只有一个订阅者：main.go 中把 `chat:event` 转发给 `app.Event.Emit("chat:event", payload)`。轨迹落盘（M3）、Hooks（M2）后续作为新订阅者接入，不改总线。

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

```go
package provider

type ModelMeta struct {
    ID               string   `json:"id"`
    Name             string   `json:"name"`
    ContextWindow    int      `json:"contextWindow"`
    Capabilities     []string `json:"capabilities"` // tools / vision / reasoning
    ReasoningEfforts []string `json:"reasoningEfforts,omitempty"`
    ReasoningEffort  string   `json:"reasoningEffort,omitempty"`
}

type Provider struct {
    ID, Type, Name, BaseURL string
    Models   []ModelMeta
    Enabled  bool
    // APIKey 不存结构体也不落库，运行时从 Keychain 取
}

type Registry struct { /* providers map + repo + keychain */ }

func (r *Registry) ChatModel(ctx context.Context, providerID, modelID string) (model.ChatModel, error)
func (r *Registry) TestConnection(ctx context.Context, p Provider, apiKey string) error // 发一条 1-token 请求
```

- **实现**：用 `github.com/cloudwego/eino-ext/components/model/openai` 的 `ChatModel`，`BaseURL`/`APIKey`/`Model` 可配即覆盖全部 OpenAI 兼容端点
- **内置模板**（`models.go`）：DeepSeek（`https://api.deepseek.com`）、GLM（`https://open.bigmodel.cn/api/paas/v4`）、Kimi（`https://api.moonshot.cn/v1`）、OpenAI、Ollama（`http://localhost:11434/v1`，免 Key）。模板预填 base_url 与推荐模型列表，用户选模板 → 填 Key → 即可用；也允许完全自定义
- **Keychain**：`zalando/go-keyring`，service=`walle`，account=`provider/<id>`；`ConfigService` 的保存接口接收 Key 后只写 Keychain，DB 永不落明文；日志中对 `Authorization` 头脱敏
- **缓存**：`ChatModel` 实例按 `providerID+modelID` 缓存，配置变更时失效重建

### 3.5 ChatService 与执行引擎（T5）

```go
package services

type ChatService struct { /* repos, engine, bus */ }

// ---- 会话管理（同步 API，Wails 绑定直接生成）----
func (s *ChatService) ListConversations() ([]ConversationDTO, error)
func (s *ChatService) CreateConversation(modelRef string) (ConversationDTO, error)
func (s *ChatService) RenameConversation(id, title string) error
func (s *ChatService) DeleteConversation(id string) error
func (s *ChatService) ListMessages(conversationID string) ([]MessageDTO, error) // 含 parts

// ---- 对话（核心）----
func (s *ChatService) SendMessage(conversationID, content, modelRef, presetID, reasoningEffort string) (SendResult, error)
// 同步返回 SendResult{userMessageId, assistantMessageId, runId}；
// 后续流式过程全部走 chat:event，前端按 assistantMessageId 接收
func (s *ChatService) CancelRun(runID string) error
```

**SendMessage 流程**：

```
1. 校验会话/Provider/模型；创建 user 消息落库
2. 创建 assistant 消息（status=streaming）与 run_id，落库，同步返回三元组
3. 启动 goroutine 执行 engine.Run：
   a. 读取会话历史（system_prompt + 全部 done 状态消息），组装 []*schema.Message
   b. provider.Registry.ChatModel 获取模型实例
   c. model.Stream(ctx, history) 逐 chunk 读取：
      - 每 chunk → bus.Publish("chat:event", delta) + 内存 buffer 累积
      - 每 500ms 或每 2KB 将 buffer flush 为 message_part 追加写库（避免逐 token 写 SQLite）
   d. 正常结束：事务内完成 part 定稿 + status=done + 会话 updated_at → 发 done 事件
   e. 出错：status=error + error part 落库 → 发 error 事件（含 retryable 标记）
   f. CancelRun：context cancel → 已生成内容保留，status=cancelled → 发 done{cancelled}
```

**M2 可复用性**：`engine.Run` 的"历史组装""chunk→StreamEvent 翻译""buffer 落库"三个函数独立，M2 把 `model.Stream` 换成 ADK Runner 即可，事件翻译层直接复用。

**并发约束**：同一会话同时只允许一个活跃 Run（`map[conversationID]runID` + mutex），重复发送返回明确错误；取消以 run_id 为单位。

### 3.6 ConfigService（T8 后端部分）

```go
func (s *ConfigService) ListProviders() ([]ProviderDTO, error)        // DTO 不含 Key，含 hasKey: bool
func (s *ConfigService) SaveProvider(p ProviderInput) (ProviderDTO, error) // apiKey 写 Keychain
func (s *ConfigService) DeleteProvider(id string) error               // 同时删 Keychain 条目
func (s *ConfigService) TestProvider(id string) (TestResult, error)   // {ok, latencyMs, error}
func (s *ConfigService) ListProviderTemplates() ([]ProviderTemplate, error)
func (s *ConfigService) GetSetting(key string) (string, error)
func (s *ConfigService) SetSetting(key, value string) error
```

---

## 4. 前端详细设计

### 4.1 技术栈落地（T1/T6）

- `wails3 init` 生成骨架，前端替换为 **Vite + Vue 3 + TypeScript + Pinia + Vue Router + Naive UI + UnoCSS**
- 视觉样式遵循《walle UI 设计规范》（`docs/ui-design-spec.md`）：设计令牌、暗色模式、Naive UI 主题集成在 T6 落地
- Wails v3 生成 TS 绑定（`wails3 generate bindings` 或 dev 自动），封装在 `frontend/src/api/` 下统一导出，组件不直接 import 生成的文件
- 路由：`/`（ChatView）与 `/settings`；M1 只有这两个页面

### 4.2 组件结构（T7）

```
App.vue
├── layouts/MainLayout.vue
│   ├── ConversationSidebar.vue     # 会话列表：新建/置顶/重命名/删除/选中
│   └── router-view
├── views/ChatView.vue
│   ├── MessageList.vue             # 虚拟滚动（M1 消息量小，可先用普通列表 + 自动滚动）
│   │   ├── UserMessage.vue
│   │   └── AssistantMessage.vue    # markdown-it 渲染 + 流式打字机 + 状态标识
│   └── Composer.vue                # 输入框 + 模型选择器 + 发送/停止按钮
└── views/SettingsView.vue
    └── ProviderPanel.vue           # Provider 列表 + 编辑弹窗 + 测试按钮 + 模型表
```

- Markdown：`markdown-it` + `dompurify`；M1 不引入 shiki/katex（M2 再加，控制依赖体积）
- 空态：无会话时显示引导页（"先配置 Provider"链接到设置页）
- 发送快捷键：Enter 发送、Shift+Enter 换行；生成中按钮变"停止"（调 `CancelRun`）

### 4.3 Store 设计（T6/T7）

```ts
// stores/conversation.ts
state: {
  conversations: ConversationDTO[]
  activeId: string
  messages: Record<string, MessageDTO[]>        // conversationId → 消息树
  streaming: Record<string, StreamingState>     // messageId → {buffer, status, lastSeq}
}
actions: {
  loadConversations / selectConversation / send / cancel
  onStreamEvent(e: StreamEvent)                 // 唯一事件入口
}

// stores/config.ts
state: { providers: ProviderDTO[], templates: ProviderTemplate[] }
actions: { load / save / test / remove }
```

**onStreamEvent 处理逻辑**：

1. 按 `type` 分发，未知类型直接忽略（契约向前兼容）
2. `delta`：`streaming[messageId].buffer += text`，**不立即触发响应式更新**；用 `requestAnimationFrame` 每帧把 buffer flush 到消息内容（约 60fps 上限）
3. `done`/`error`：flush 剩余 buffer，更新消息状态，重新拉取该消息最终内容（以后端落库为准，避免前端累积误差）
4. `usage`：更新消息上的 token 显示
5. 事件 `Seq <= lastSeq` 的丢弃（去重）

---

## 5. 子任务拆解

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
| Wails v3 绑定生成器问题 | T1 就先验证 ping 绑定；异常时退回手写 `app.Event` + JSON RPC，不阻塞主线 |
| Eino openai 组件对某些端点的兼容性（如 reasoning 字段） | T4 用真实 DeepSeek/Kimi 端点各测一次；reasoning_content 按扩展字段处理 |
| Windows 上 WebView2 缺失/过旧 | 启动检测并给出安装引导链接 |
| Keychain 在无桌面环境（CI/服务器）不可用 | `secret` 包提供内存实现 fallback + 启动警告，便于自动化测试 |
| SQLite 并发写 | 单写连接 + WAL；所有写操作走 repo 层串行化 |
| 契约蔓延（M1 就想实现 M2 事件） | 评审时坚守：M1 只发 delta/usage/done/error 四种事件 |

---

## 8. M1 完成定义（DoD）

1. 第 6 章验收清单全部通过（真实 DeepSeek 或 Kimi 端点实测）
2. T2–T5 后端单测通过，`go build ./...` 与 `wails3 build` 成功
3. `StreamEvent` 契约文档（3.3 节）标记为 **frozen**，后续变更只允许新增
4. 代码合入主分支，M2 设计文档可以开始编写
