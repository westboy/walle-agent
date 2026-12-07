# walle M6 · 高级与发布 —— 详细设计与任务拆解

> 所属里程碑：M6（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标：**双子智能体独立 worktree 并行；手机（IM）下发任务；`walle3 build` 出三平台产物**
> 文档版本：v1.0（2026-11-26）

---

## 1. 范围

### 1.1 本阶段交付

- **Git Worktree 并行子智能体**：M3 的串行单层级 `task` 工具之上，新增批量并行派生与 Git Worktree 文件隔离，支持 diff 审查、合并/丢弃
- **IM 远程控制**：飞书事件订阅长连接（inbound，下发任务/查询/取消）+ 飞书/企业微信群机器人 Webhook（outbound，结果回推）
- **多模型故障转移**：基于 Eino ADK `ModelFailoverConfig` 的配置化故障转移链（eino v0.9.23 已具备能力，本里程碑做配置化与接线）
- **上下文压缩**：超窗阈值时中间历史小模型摘要压缩（架构文档 §4.12 策略落地，M6 验收行含此项）
- **CLI/Headless 形态**：CLI 的 `serve` 启动 GUI，`run` 在无界面模式下执行一次。历史方案中的常驻 HTTP 服务待实现。
- **OS 级系统通知**：Wails v3.1.0 无桌面通知 API（已核实 `pkg/application` 仅 iOS mobile 有 `PostNotification`），补平台实现
- **自动更新**：GitHub Releases 检查/下载/校验/重启替换
- **三平台打包签名**：windows / darwin / linux 产物 + 签名公证配置 + CI

### 1.2 明确不做

- 微信个人号协议接入（违反 ToS、稳定性差）；inbound 只做飞书，outbound 做飞书 + 企业微信
- IM 内的富交互（审批弹层、Artifacts 查看）——只做文本指令与结果回传，留后续里程碑
- 自动更新的增量差分（整包下载，个人应用带宽可接受）
- 远程 MCP 的 OAuth 认证（M4 文档已声明推迟，本里程碑维持不做）
- 签名证书采购（工程侧完成签名/公证脚本与配置，证书与 Apple 凭据由用户提供，禁入库）

### 1.3 关键设计决策

**D1 并行经新工具 `task_batch`，不改动串行 `task` 与 ToolsNode 配置。** 引擎 `runADK` 中 `ExecuteSequentially: true` 是为审批场景可控性设的（`internal/agent/engine.go:459`）；并行派发若改全局串行开关会波及审批语义。`task_batch` 一次接受多个子任务，由 `internal/agent` 并发执行（默认上限 3，架构文档 §4.5），全部完成后按序返回聚合摘要；单个失败不影响其余。子智能体仍保持单层级（预设剔除 `task`/`task_batch` 防递归）。

**D2 Worktree 目录固定 `<workspace>/.worktrees/<task-id>`。** 分支命名 `walle/task-<task-id>`。隔离子 Run 的内置文件工具以该 checkout 为根，Shell 以该目录作为初始工作目录。任意 Shell 命令、插件和 MCP 仍由各自权限规则管理。无法创建已请求的 worktree 时，该子任务报错，调用方可以另行选择以共享工作区重试。

**D3 IM 分 inbound / outbound 双通道。** inbound（手机下发任务）只做飞书：飞书"事件订阅长连接"模式由 SDK 主动出站连接，**不需要公网与webhook 落地**，适合本地优先形态；微信/企业微信的群机器人 Webhook 是单向推送，只能做 outbound（任务结果回推群）。配对码绑定机制防滥用：未绑定 open_id 的指令一律忽略。

**D4 故障转移用 Eino ADK 原生 `ModelFailoverConfig`。** `adk.ChatModelAgentConfig.ModelFailoverConfig`（eino v0.9.23 `adk/chatmodel.go:414`）提供 `MaxRetries` / `ShouldFailover` / `GetFailoverModel`，在 `engine.runADK` 装配 `adk.NewChatModelAgent` 处接线。转移链配置存 `settings`（`failover.chain`：JSON 数组，主模型在前），不新增表。触发策略：网络错误/429/5xx/401/402 触发；用户取消与 Hook 中断不触发；**已产生部分输出的流错误不触发**（`LastOutputMessage` 非空即停），避免前端已渲染的 delta 被备用模型重头生成造成重复。

**D5 GUI 与 CLI 共享应用装配。** 根 `main.go` 是 GUI 入口。`cmd/walle` 解析 `serve`、`run` 和 `update`，GUI 与 CLI 均复用 `internal/app`。常驻部署的原方案见 §3.1。

**D6 自动更新自实现，不引入第三方更新库。** Wails v3 无内置更新能力；`go-update` 等库能力大于需求（多渠道、签名验证体系）。自实现约 300 行：GitHub Releases API 取最新版 → semver 比较 → 下载 → sha256 校验（对 `checksums.txt`）→ 平台原子替换（Windows：运行中 exe 重命名为 `.old` 后 move，下次启动清理；Unix：`rename` 原子替换）→ 重启。证书/签名由 CI 侧处理（T10），更新器只验 hash。

**D7 系统通知用 `internal/notify` 平台拆分（build tag，同 `internal/task/idle_windows.go` 模式）。** Windows 引入 `github.com/go-toast/toast`（纯 Go + COM，自带 AUMID 注册；PowerShell toast XML 方案需手工写注册表，不稳）；macOS 用 `osascript -e 'display notification ...'`；Linux 用 `notify-send`。三平台均探测依赖缺失并降级为日志。`task.Manager` 的 `Notifier`（`internal/task/manager.go:16`，当前 main.go 注入的是日志桩）切到 `notify.Send`，OS 通知与 IM outbound 共用同一通知点。首版通知展示摘要。后续按平台实现点击完成通知打开结果，沿用 M3 的会话 ID 与本次 Run ID。 [M3 后台任务](m3-autonomy.md#35-后台任务t5)

**D8 上下文压缩纳入 M6。** 架构文档第 8 章 M6 验收行含"上下文压缩"，本文档据此纳入（prompt 范围描述未列，以架构文档为准并在 E2E 清单对齐）。范围：`engine.buildMessages` 超阈值时中间历史用小模型摘要（Eino Chain 或单次 Generate 摘要 prompt），system + 最近 N 轮保留；`shell_exec`/`grep` 等工具输出上限截断并在结果中提示可分段（`file_read` 的 offset/limit 分段 M2 已具备，复用其惯例）。阈值、摘要模型、保留轮数走 settings 可配。

**D9 迁移编号预分配，防多代理并行冲突。** 现有迁移 `0001–0006`。预分配：`0007`（documents/chunks，M5）、`0008`（model_prices，M5）、`0009`（im_channels/im_bindings，M6 T7）、`0010`（worktrees，M6 T5）。规则：落地时以 `schema_migrations` 现有最大版本 +1 顺延；本文档声明的是**区间占用**，冲突时后落地者重编号（迁移未应用前重命名无风险，`db.go` 按文件名版本号执行）。

**D10 事件契约只增不改。** 新增 `model_failover` 事件类型；`subagent_start`/`subagent_end` payload 增加可选字段 `worktree`/`branch`（前端忽略未知字段，契约 §6.1 兼容规则）。其余能力（IM、通知、更新）复用既有 `task_notify` 事件与 Service 绑定，不新开事件类型。

---

## 2. 子任务拆解

| # | 子任务 | 产出物 | 依赖 | 验收标准 |
|---|---|---|---|---|
| **T1** | M6 设计文档 | 本文档 | — | 评审通过 |
| **T2** | CLI/Headless 骨架 | `internal/app/` 共享装配，`cmd/walle/` 提供子命令 | M1–M5 装配现状 | CLI 的 `serve` 启动 GUI，`run --prompt` 单次执行并流式输出。历史 HTTP 部署方案另行验收。 |
| **T3** | 系统通知 | `internal/notify/`（notify.go + 三平台文件）、`main.go` notifier 接线、通知开关设置 | — | 三平台任务完成弹出 OS 通知；依赖缺失降级日志不崩溃；单测覆盖降级路径 |
| **T4** | 并行子智能体 | `task_batch` 工具（`internal/agent/subagent_parallel.go`）、并发上限与聚合 | M3 `SubagentSpawner` | E2E：一批 3 个子任务并发执行（mock 模型记录并发度），聚合摘要按序返回；单个失败不影响其余；子预设剔除 `task`/`task_batch` |
| **T5** | Worktree 隔离 | `internal/agent/worktree.go`（WorktreeManager）、迁移 `0010`、审阅/合并/丢弃工具、`.worktrees` 清理 | T4 | 临时 Git 仓库中子任务使用独立文件根。已审阅提交可合并。快照失效或 checkout 含本机内容时保留成果 |
| **T6** | 多模型故障转移 | `engine.runADK` 装配 `ModelFailoverConfig`、failover 链 settings CRUD、`model_failover` 事件 | M2 | E2E：主模型 mock 服务器返回 429 → 自动切备用模型完成本轮；已输出部分内容的流错误不切换；用户取消不切换 |
| **T7** | IM 远程控制 | `internal/im/`（飞书长连接 inbound + Webhook outbound）、迁移 `0009`、`IMService`、配对码绑定 | 独立（server 可被 T2 挂载） | E2E：httptest mock 飞书事件 → 绑定 → 下发任务 → TaskManager 执行 → 结果回推 mock webhook；未绑定 open_id 忽略；App Secret 走 Keychain |
| **T8** | 上下文压缩 | `engine.buildMessages` 压缩链、工具输出截断、settings 配置 | M2 | E2E：超长历史触发摘要压缩后仍可对话（mock 模型验证输入消息数下降）；关闭压缩时行为不变 |
| **T9** | 自动更新 | `internal/updater/`、`AutoUpdateService`、版本注入（ldflags）、设置页更新区 | 独立 | E2E：httptest mock GitHub Release → 检查到新版本 → 下载 → sha256 校验 → 替换二进制 → 版本号变化；校验失败拒绝替换 |
| **T10** | 三平台打包签名 | `build/` Taskfile 补齐（windows/darwin/linux）、CI workflow、签名公证文档（`docs/` 或 `build/README`） | T2（同一二进制） | `wails3 build` 三平台产物齐全；签名脚本可配（证书路径走环境变量）；CI 绿 |
| **T11** | 前端 | IM 设置页、故障转移链编辑、通知开关、worktree 面板（任务中心内）、更新设置区、`task_batch` 并行子智能体卡片 | T3–T9 Service 绑定 | 页面可用；`npm run build` 通过 |
| **T12** | E2E 验收 | 验收清单执行记录 | 全部 | 第 5 章清单通过 |

工作量粗估（1 人）：T2(2.5d) T3(1d) T4(1.5d) T5(2d) T6(1d) T7(3d) T8(1.5d) T9(2d) T10(2d) T11(3d) T12(1.5d) ≈ **22 人日**（T1 已由本文档完成）。

---

## 3. 详细设计

### 3.1 CLI/Headless 与装配抽取（T2）

```
go run .                                      # GUI
go run ./cmd/walle serve                       # CLI 启动 GUI
go run ./cmd/walle run --prompt "..." [--preset <id>] [--model p::m]
go run ./cmd/walle update [--check]             # 更新占位命令
```

- 当前 `internal/app.App` 统一装配数据库、事件总线、引擎和各服务。GUI 启动调度器。CLI 的 `run` 经 `App.RunOnce` 单次执行，流式内容写入 stdout。
- 同一数据目录的 GUI 与 CLI 当前共用数据库。待在打开数据库前取得该目录的唯一执行权，再执行迁移与恢复。第二实例收到目录占用提示并退出，已有进程继续运行。需要并行时，可通过 `WALLE_DATA_DIR` 显式选择另一数据目录。 [数据目录执行归属](architecture-design.md#421-数据目录执行归属)
- **历史 HTTP 常驻部署方案，待实现。** 原 `RunServer(addr, token)` 设计包含 `POST /api/tasks`、`GET /api/tasks/{id}` 和 `GET /api/events`，部署目标为本地监听与可选 Bearer 认证。现行 `serve` 用于 GUI。
- 版本注入：`-ldflags "-X main.version=x.y.z"`，供 `walle --version` 与自动更新比较。

### 3.2 系统通知（T3）

```go
// internal/notify/notify.go
// Package notify 提供跨平台 OS 级系统通知（任务完成/Goal 完成/待审批）。
package notify

func Send(title, body string) error   // 平台实现见 notify_windows.go / notify_darwin.go / notify_linux.go
func Available() bool                 // 平台依赖探测（go-toast COM / osascript / notify-send）
```

- Windows：`go-toast/toast`（新依赖，需过契约 §1.1 评审：已确认 Wails v3.1.0 无同等能力）；macOS：`exec osascript -e 'display notification ...'`；Linux：`exec notify-send`。均限时（10s）与输出限长，失败降级 `log.Printf`。
- 接线点：`main.go` 中 `task.NewManager(..., notify.Send)` 替换日志桩；待审批 interrupt 与 Goal 完成的通知在 T11 前端设置中可分别开关（settings：`notify.taskDone`/`notify.approval`/`notify.goal`，缺省开）。
- 脱敏：body 只放任务摘要前 120 字符（复用 `task` 包既有截断），不含密钥与完整轨迹。

### 3.3 并行子智能体 task_batch（T4）

```go
// internal/agent/subagent_parallel.go
type batchTask struct {
    Brief    string `json:"brief"`
    PresetID string `json:"presetId,omitempty"`
    Worktree bool   `json:"worktree,omitempty"`  // T5：请求 Git Worktree 隔离
}
type batchInput struct {
    Tasks       []batchTask `json:"tasks" jsonschema_description:"批量子任务（2-5 个独立子问题）"`
    MaxParallel int         `json:"maxParallel,omitempty" jsonschema_description:"并行上限，默认 3，最大 5"`
}
```

- 复用 `SubagentSpawner.spawn` 的单任务逻辑（隐藏子会话、防递归预设、摘要回收），用 `errgroup` + 信号量并发执行；每个子任务独立发 `subagent_start`/`subagent_end`（payload 增加 `worktree`/`branch` 可选字段，D10）。
- 并行语义约束：模型一次派发多个**相互独立**的子任务；有依赖关系的子任务应由模型自行拆分轮次（工具描述中明示）。
- 聚合返回：`[1] <brief 前 20 字>: <summary>` 按输入序拼接，截断上限沿用 `maxSubagentSummaryChars`。
- 工具注册：`task_batch` 中风险（同 `task`）；`minimal` 等子预设白名单剔除 `task_batch`。

### 3.4 Git Worktree 隔离（T5）

```go
// internal/agent/worktree.go
type WorktreeManager struct{ workspace string; repo *storage.WorktreeRepo }
func (m *WorktreeManager) Create(ctx context.Context, taskID string) (*storage.Worktree, error)
func (m *WorktreeManager) Diff(ctx context.Context, id string) (string, error) // 文件清单、增删行数和可选审阅快照
func (m *WorktreeManager) Merge(ctx context.Context, id, snapshot string) error // 合并已审阅的提交，冲突时保留现场
func (m *WorktreeManager) Discard(ctx context.Context, id string) error // 丢弃干净 checkout 与分支
func (m *WorktreeManager) CleanupStale(ctx context.Context, maxAge time.Duration) // 清理干净、已纳入当前分支的超期 checkout
```

- 流程为创建独立 checkout、按该目录运行子任务、回传 `Diff` 摘要。`worktree_review` 可刷新摘要。只有干净的 checkout 才返回快照，绑定该 worktree、源提交、目标分支和目标提交。`worktree_merge` 需要该快照，合并时再次核对并使用准确的源提交。
- 当前快照复核和 Git 合并分开执行，外部 Git 命令仍可在其间切换分支或移动目标引用。待将目标分支与预期旧提交作为 Git 更新的前置条件。条件不满足或无法验证时停止合并，保留 checkout 供重新审阅。
- 子任务执行期间保留 checkout。未提交、未跟踪或被 Git 忽略的本机内容均阻止合并和清理。分支冲突、目录锁定等 Git 失败保留原目录。合并和清理均使用 Git 的非强制 checkout 移除。
- worktree 并发上限为 5，超限拒绝创建。应用启动时检查超期 checkout，自动清理只处理干净且源提交已纳入当前分支的 checkout。用户可通过高风险 `worktree_discard` 工具显式丢弃其他干净 checkout。
- 状态落库（迁移 `0010`）：`worktrees(id, task_id, run_id, conv_id, path, branch, status, summary, created_at, finished_at)`，`status ∈ active/merged/discarded/failed`。
- `.worktrees/` 建议加入用户仓库 `.gitignore`（工具描述与文档提示；walle 不替用户改 `.gitignore`）。

### 3.5 多模型故障转移（T6）

`engine.runADK` 装配处（`internal/agent/engine.go:451` 附近）增加：

```go
failoverCfg := e.buildFailoverConfig(ctx, providerID, modelID) // 读 settings failover.chain；为空返回 nil
agent, err := adk.NewChatModelAgent(bgCtx, &adk.ChatModelAgentConfig{
    ...
    ModelFailoverConfig: failoverCfg,
})
```

- `ShouldFailover`：`ctx.Err() != nil`、`compose.ExtractInterruptInfo` 命中、`LastOutputMessage` 非空（已产出内容）→ false；其余错误（网络/429/5xx/401/402）→ true。
- `GetFailoverModel`：从链上取下一个 `providerID::modelID`，经 `provider.Registry.ChatModel` 创建（缓存复用）；链耗尽返回错误，错误按 §4.2 分类转述后上浮。
- 每次触发发 `model_failover` 事件（`{fromModel, toModel, reason, attempt}`，D10），前端消息流内显示"已切换至 <模型>"；用量记录按实际模型归属（`usage` 事件已带 `providerId`/`model`，trajectory recorder 无需改）。
- 配置 UI（T11）：设置页故障转移链编辑器（从已启用 provider 的模型列表拖选排序）；`failover.enabled` 总开关，缺省开。

故障转移以同一逻辑请求关联每次实际派发，分别保存备用模型的窗口与输入估算。模型和端点选择继续遵守来源 Run 的授权。 [对话观测设计](conversation-observability-design.md)

### 3.6 IM 远程控制（T7）

```
飞书 App（事件订阅·长连接）
  → internal/im.FeishuListener（oapi-sdk-go/v3）
  → 指令解析（bind/run/status/list/cancel/help）
  → task.Manager.RunBackground（复用 M3 后台任务链路）
  → 完成事件 task_notify → im.Outbound（飞书/企微 Webhook 回推）
```

- 依赖：`github.com/larksuite/oapi-sdk-go/v3`（飞书官方 SDK，长连接 + 消息发送；需过契约 §1.1 评审）。企微 outbound 为普通 HTTP POST，无依赖。
- 存储（迁移 `0009`）：

```sql
CREATE TABLE im_channels (
  id          TEXT PRIMARY KEY,
  platform    TEXT NOT NULL,            -- feishu / wecom
  name        TEXT NOT NULL,
  direction   TEXT NOT NULL,            -- inbound / outbound
  app_id      TEXT NOT NULL DEFAULT '', -- 飞书 inbound：App ID
  webhook_url TEXT NOT NULL DEFAULT '', -- outbound：群机器人 Webhook（内含 key，掩码显示、日志禁打印）
  secret_ref  TEXT NOT NULL DEFAULT '', -- Keychain 引用：飞书 App Secret
  bind_code   TEXT NOT NULL DEFAULT '', -- inbound 配对码（6 位，可重置）
  enabled     INTEGER NOT NULL DEFAULT 1,
  created_at  DATETIME NOT NULL
);
CREATE TABLE im_bindings (
  id         TEXT PRIMARY KEY,
  channel_id TEXT NOT NULL REFERENCES im_channels(id) ON DELETE CASCADE,
  open_id    TEXT NOT NULL,
  bound_at   DATETIME NOT NULL,
  UNIQUE(channel_id, open_id)
);
```

- 安全：inbound 指令必须来自已绑定 open_id；`bind <配对码>` 一次性绑定（可解绑）；指令白名单制；单用户并发任务上限 3；指令与回推内容脱敏（禁密钥）。
- `IMService`（services 层）：`ListChannels/SaveChannel/DeleteChannel/ResetBindCode`；inbound 启停随应用生命周期（`app.App` 持有 listener）。
- 隔离：IM 下发的任务走独立隐藏会话（复用 M3 任务会话模式），不污染用户对话列表。

### 3.7 上下文压缩（T8）

以下保留 M6 的方案条目。

- `engine.buildMessages` 增加估算与压缩：以 rune 数粗估 token（阈值 `context.maxTokens`，缺省按模型 contextWindow 的 80%，未知模型 32000）；超阈值时保留 system + 最近 `context.keepTurns`（缺省 4）轮，中间历史经 `context.summarizeModel`（缺省第一个可用模型）生成压缩摘要作为一条 user 消息注入，摘要 prompt 固定（"用不超过 500 字概括以下对话历史的关键决策与状态"）。
- 工具输出：`shell_exec`/`grep` 结果超 `context.toolOutputLimit`（缺省 8000 字符）截断并附"输出已截断，请缩小范围或用 offset/limit 分段"（与 `file_read` 既有 offset/limit 惯例一致）。
- 压缩事件：发 `usage` 之外不新增事件；压缩发生时消息内不展示（内部机制），轨迹中落一条 `context_compressed` 类型事件（trajectory 落盘用，非 StreamEvent 契约，不走前端）。
- 开关：`context.compressEnabled`，缺省开；关闭时维持现状（超窗由模型自身报错）。

普通 Run 在会话历史准备时依设置尝试摘要。预设指令和工作区资料在组装时加入，工具返回结果随 Run 进入后续调用。固定模型路径由计划实施和完全访问各自管理端点授权。每次实际请求分别记录最终输入估算、供应商上报用量和压缩状态，重启后可从业务记录恢复。 [对话观测设计](conversation-observability-design.md)

### 3.8 自动更新（T9）

- `internal/updater/updater.go`：`Check(ctx) (*Release, error)`（GET `https://api.github.com/repos/{owner}/{repo}/releases/latest`，配置走 settings `update.repo`，缺省 walle-agent 仓库）、`Apply(ctx, rel) error`（下载 asset → sha256 对 `checksums.txt` → 平台替换 → 返回"需重启"）。
- 版本：构建时 ldflags 注入 `version`；开发构建为 `dev` 时跳过检查。
- 触发：设置页手动"检查更新" + 启动静默检查（间隔 `update.checkIntervalHours`，缺省 24h，上次检查时间存 settings）；发现新版本发 `task_notify` 之外的应用内通知（前端弹层由 T11 做，OS 通知复用 T3）。
- 平台替换细节：Windows 将运行中 `walle.exe`  rename 为 `walle.exe.old`（move-in-place 失败时提示退出后手动替换），新二进制 move 到位，下次启动删 `.old`；macOS/Linux `rename` 直接覆盖（Unix 允许替换运行中文件 inode）。`.dmg`/`.AppImage` 等安装包形态不在更新器范围（包管理器自管），仅覆盖裸二进制/解压部署。

### 3.9 三平台打包签名（T10）

- 补齐 `build/{windows,darwin,linux}/Taskfile.yml`（Wails v3 标准结构，当前仓库缺失，`Taskfile.yml` 已 include）：`task package` 出三平台产物。
- 纯 Go 链路（`modernc.org/sqlite` 免 CGO）→ 交叉编译可行；darwin 产物在 macOS  Runner 或 Wails 交叉环境构建，文档说明。
- 签名：Windows Authenticode（`signtool`，证书路径/密码走环境变量，禁入库禁日志）；macOS Developer ID 签名 + `xcrun notarytool` 公证（Apple ID 凭据走环境变量）；Linux 产 `tar.gz` + `sha256`（随 Release 供 T9 校验）。
- CI：`.github/workflows/release.yml`（tag 触发，matrix 三平台，产物 + checksums 上传 Release）。
- 文档：签名与公证步骤写入 `docs/`（附录或独立小节），证书申请外链说明。

---

## 4. 与现有模块的集成点与文件冲突预防（多代理并行）

### 4.1 集成点

| 模块 | 集成方式 |
|---|---|
| `agent.Engine` | T4/T5 复用 `SubagentSpawner.spawn`；T6 改 `runADK` 装配点；T8 改 `buildMessages` |
| `task.Manager` | T7 复用 `RunBackground` 与 `notifyDone`；T3 替换 `Notifier` 注入 |
| `provider.Registry` | T6 `GetFailoverModel` 经 `ChatModel` 创建备用模型（缓存复用） |
| `trajectory.Recorder` | T6 用量按实际模型归属无需改；T8 压缩落 `context_compressed` 轨迹事件 |
| `events`（冻结） | T6 新增 `model_failover`；T4 payload 加可选 `worktree`/`branch`（只增） |
| `main.go` | T2 全权重构（装配抽取 + 子命令分发）；T3/T5/T7 仅增量注册行 |
| `frontend/bindings/` | 各 Service 新增后统一 `wails3 generate bindings` 重新生成，**禁止手改** |
| M5（RAG/用量报表） | 迁移 `0007`/`0008` 归 M5；`usage_records`（0004 已有）由 M5 `model_prices` 关联，M6 不重复建表 |

### 4.2 冲突预防规则（包级切分）

1. **`main.go` 单写者原则**：仅 T2 可整体重构 `main.go`；T3/T5/T7 对 `main.go` 只做追加式小改动（各不超过 20 行），独立提交，合并冲突时以 T2 版本为基底重新打补丁。
2. **迁移号互斥**：按 D9 预分配表执行；任何子任务新增迁移前先查 `schema_migrations` 最大版本，重命名只允许在迁移未应用时。
3. **`internal/events/stream_event.go` 只增**：T4/T6 的字段/类型新增各自独立提交，允许并行合并；若冲突，保留双方新增项（都是纯追加）。
4. **前端路由表收口**：`frontend/src/router/index.ts` 由 T11 统一修改；各后端子任务只交付 view 组件文件与路由条目说明，不自行改路由。
5. **`package-structure.md` 登记**：T2 新增 `internal/app`、`internal/cli` 两个包时同步登记（契约 §5 流程）；T3/T7/T9 新增 `internal/notify`、`internal/im`、`internal/updater` 同理，各任务提交时自行登记，冲突时合并双方条目。
6. **新依赖评审点**：`go-toast/toast`（T3）、`larksuite/oapi-sdk-go/v3`（T7）需在各自提交中说明契约 §1.1 核查结论（Wails/Eino 无同等能力）。
7. **settings key 命名空间**：按子任务分段防覆盖——`failover.*`（T6）、`context.*`（T8）、`notify.*`（T3）、`update.*`（T9）、`im.*`（T7）。

---

## 5. E2E 验收清单（T12）

> 2026-11-27 阶段记录覆盖 22 个测试包（含 `cmd/walle`）和四平台交叉编译。下列未勾选项仍待验证，历史 HTTP 常驻部署方案待实现。

> 对齐架构文档第 8 章 M6 验收标准：**双子智能体独立 worktree 并行；手机下发任务；`walle3 build` 出三平台产物**。

**Worktree 并行子智能体**

- [ ] `task_batch` 两个 `worktree:true` 子任务并发执行，各自分支独立修改同一文件互不覆盖（临时 git repo + mock 模型）
- [ ] 子任务完成后 diff 摘要（文件清单 + 增删行）回传主 Agent
- [ ] `worktree_merge` 合并成功、状态落库 `merged`；`worktree_discard` 清理分支与目录
- [ ] 合并冲突时返回明确错误且 worktree 保留待人工处理
- [ ] 请求隔离时创建 worktree 失败，该子任务报错且没有在共享工作区执行
- [x] 含未提交、未跟踪或忽略文件时保留 checkout，已审阅源提交或目标分支变化时拒绝合并
- [ ] 在快照复核后、Git 更新前从外部切换分支或推进目标引用。验证合并安全停止，外部刚更新的引用、其他分支和 worktree 成果均保留。
- [ ] 并行上限生效（超过上限的任务排队）；单个失败不影响其余

**IM 远程控制**

- [ ] 未绑定 open_id 的飞书指令被忽略
- [ ] `bind <配对码>` 绑定成功后 `run <prompt>` 创建后台任务（httptest mock 飞书事件回调）
- [ ] 任务完成结果回推 mock 飞书/企微 Webhook
- [ ] `status`/`cancel` 指令生效；App Secret 存 Keychain 不入库

**多模型故障转移**

- [ ] 主模型 mock 返回 429 → 自动切链上下一模型并完成本轮，消息流显示"已切换模型"
- [ ] 链耗尽后错误按 §4.2 分类转述（非裸英文堆栈）
- [ ] 已产生部分输出的流错误不触发切换；用户取消不触发切换
- [ ] 关闭 `failover.enabled` 后行为与现状一致

**上下文压缩**

- [ ] 超长历史触发摘要压缩（mock 模型断言输入消息数下降、含摘要消息）
- [ ] 关闭压缩开关后行为不变；压缩事件落轨迹

**CLI/Headless**

- [ ] `walle run --prompt "..."` 一次性执行并流式输出，退出码正确
- [ ] `walle serve` 启动 GUI，调度由 GUI 实例管理。
- [ ] GUI 或 CLI 已占用数据目录时，另一入口提示占用，未运行恢复且未改变活跃 Run。改用另一个 `WALLE_DATA_DIR` 后可启动独立实例。首实例退出后，重开才恢复遗留状态。
- [ ] 历史 HTTP 部署方案实现后验证任务提交、事件订阅和 Bearer 认证。
- [ ] GUI（无参数启动）行为与 M5 一致（回归）

**系统通知**

- [ ] 任务完成弹 OS 通知（三平台分别验证；Windows 实机，macOS/Linux CI 或人工）
- [ ] 通知依赖缺失时降级日志，不崩溃

**自动更新**

- [ ] httptest mock GitHub Release：检查到新版本 → 下载 → sha256 校验通过 → 二进制替换 → `--version` 变化
- [ ] 校验失败/下载中断不替换原二进制，错误可读
- [ ] 已是最新版本时静默无操作

**三平台打包**

- [ ] `wails3 build`（windows/darwin/linux）产物齐全，CI 通过
- [ ] 签名/公证脚本就绪（证书经环境变量注入），产物附 sha256

---

## 6. 风险与注意点

| 风险 | 对策 |
|---|---|
| `main.go` 装配抽取引入回归（GUI 行为变化） | T2 保持启动顺序与依赖图逐行对照；GUI 冒烟（M1–M5 核心路径）纳入 T12 回归 |
| 多代理并行改 `main.go`/迁移号/事件契约冲突 | §4.2 七条规则：单写者、迁移预分配、只增原则、路由收口、依赖评审留痕 |
| 并行子智能体写冲突（非 git 目录降级） | brief 显式风险提示 + 默认建议 git 仓库使用；共享模式下文档警示 |
| worktree 磁盘膨胀与残留 | 并发上限 5 + 启动/批量结束 `CleanupStale`（24h）+ 状态可查 |
| git merge 冲突处理不当丢代码 | 冲突即停并保留 worktree 与分支，人工处理；`Merge` 不做 force 操作 |
| 故障转移造成前端 delta 重复 | 已产出部分输出的流错误不触发转移（D4）；切换事件显式提示用户 |
| 摘要压缩丢失关键信息 | 保留最近 N 轮原文 + 摘要 prompt 强调关键决策/状态；压缩可关闭；压缩事件落轨迹可审计 |
| 飞书 SDK 体积与供应链风险 | 锁定 minor 版本；SDK 仅用于长连接与消息，业务逻辑不深入 SDK 抽象；评审记录在案 |
| IM 通道被滥用（陌生人下发任务） | 配对码绑定 + 指令白名单 + 单用户并发上限 + 内容脱敏 |
| Webhook URL 内含密钥泄露 | 设置页掩码显示；日志与轨迹禁打印 URL 全串（T7 单测覆盖脱敏） |
| 自动更新替换运行中二进制失败（Windows） | rename-to-.old 策略 + 下次启动清理；失败路径明确提示手动替换 |
| 三平台签名证书/公证凭据管理 | 全部走环境变量与 CI Secrets，禁入库禁日志；文档化申请流程 |
| Wails v3.1.0 能力缺口（通知）已验证 | `internal/notify` 平台实现隔离，Wails 后续提供 API 时可整体替换为官方实现 |
| 工作量估计偏乐观（T7 飞书联调） | T7 预留 3d；E2E 用 mock 优先，真机联调单列人工验证项 |

---

## 附：与架构文档验收标准对照自检

| 架构文档 M6 验收项 | 本文档覆盖 |
|---|---|
| Worktree 并行子智能体 | T4/T5 + D1/D2 |
| IM 远程控制（飞书/微信 Bot） | T7 + D3（微信仅 outbound，理由见 §1.2） |
| 故障转移 | T6 + D4 |
| 上下文压缩 | T8 + D8 |
| CLI/Headless | T2 + D5 |
| 自动更新 | T9 + D6 |
| 三平台打包 | T10 |
| 双子智能体独立 worktree 并行（验收标准原文） | E2E 清单第 1 组 |
| 手机下发任务（验收标准原文） | E2E 清单第 2 组 |
| `walle3 build` 出三平台产物（验收标准原文） | E2E 清单第 8 组 |
| OS 级系统通知（prompt 补充范围） | T3 + D7 |
