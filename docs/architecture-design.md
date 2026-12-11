# walle 架构设计文档

> **walle** —— 住在你电脑里、替你干活的个人智能体。
>
> 技术栈：Wails v3 + Eino（Go）/ Vite + Vue 3 + TypeScript（前端）
> 文档版本 v4.7 · 2026-12-08
>
> Phase 2 拟交付持久项目、计划确认与实施，以及右侧工作区审阅。本版收敛对话入口、工作目录授权、执行归属和交付证据。

---

## 1. 产品概述

### 1.1 定位

walle 是一款**本地优先的个人智能体工作台**。它以桌面应用形态运行，把大模型的对话能力、工具执行能力和可扩展的工程能力整合在一个统一环境里。

walle 不是聊天客户端，也不是单纯的编程工具。它的目标是覆盖个人使用智能体的完整光谱：

- **聊**：多模型对话、多模型对比、知识库问答
- **干**：Agent 调用工具完成真实任务（读写文件、执行命令、操作浏览器）
- **盯**：给定目标后自主迭代，定时/闲时自动执行任务，完成主动通知
- **长**：能力可以生长——用户写技能、装插件，Agent 也能为自己造工具

### 1.2 设计原则

以下五条原则是全部架构决策的依据，正文不再赘述动机：

| 原则 | 含义 |
|---|---|
| **本地优先** | 工作、会话及确认记录由本机存储，密钥存入系统凭据库。模型请求发送至所选服务，完全本地的模型与工具组合可以离线运行。 |
| **一切执行皆 Run** | 对话、Goal 迭代、子智能体、定时任务统一抽象为 Run（一次 Agent 运行），按 Run 追踪过程、回放已保存记录和核算用量 |
| **流程、模型与执行权限分开** | 用户选择普通对话、计划或目标等发起方式，再由模型和预设确定该 Run 的执行策略。计划流程显式确认版本后实施。 |
| **授权与结果可核对** | 文件工作基于明确的目录，使用工具按权限规则审批。目标受预算约束。执行结果可按来源 Run 回查。 |
| **能力可生长** | 扩展分为声明式（技能）、脚本级（插件）、生态级（MCP）三层，脚本化使 Agent 自生成插件成为可能 |

### 1.3 能力地图

| 域 | 能力 |
|---|---|
| 对话 | 多模型对话与切换、多模型同屏对比/接力、流式输出、消息分支、会话搜索 |
| Agent | ReAct 工具循环、内置工具（文件/Shell/搜索/浏览器）、工具审批、过程可视化 |
| 自主 | Goal 目标模式（可校验完成标准 + 预算控制）、子智能体、后台任务、cron 定时与闲时任务 |
| 扩展 | Skills 技能、Hooks 事件钩子、脚本插件（热插拔）、创造模式（Agent 自生成插件）、PTC 程序化编排、MCP Host |
| 知识 | 跨会话记忆、项目记忆（AGENTS.md）、本地知识库（RAG + 引用溯源） |
| 可观测 | 运行轨迹（回放/分叉）、token 与成本统计、用量报表 |
| 产物 | Artifacts 产物面板（文档/代码/HTML 侧栏编辑预览） |
| 工作区 | 现有目录浏览、文件搜索和分段文本预览由 `FileService` 提供。Phase 2 计划由项目组织会话，在右侧审阅当前项目的文件、Git 变更和产物。 |
| 远程 | IM 远程控制：飞书长连接 inbound 指令 + 群机器人 Webhook outbound 回推（`internal/remote`） |
| 双形态 | Wails GUI 与 CLI 共用 `internal/app` 装配。`serve` 打开 GUI，`run` 执行单次无窗口任务，`update` 为预留入口。 |

---

## 2. 总体架构

### 2.1 架构图

```
┌──────────────────────────────────────────────────────────┐
│  Frontend · Vue 3 + Vite + TS + Pinia                    │
│  会话 / 对比 / 产物面板 / 执行概览 / Goal 决策卡片        │
│  插件与技能管理 / 知识库 / 设置                           │
├──────────────────────────────────────────────────────────┤
│  Wails Bindings（请求-响应） + Events（流式推送）         │
├──────────────────────────────────────────────────────────┤
│  Backend · Go（Wails Services）                          │
│                                                          │
│  ┌──────────────── 事件总线 EventBus ────────────────┐   │
│  │   UI 通知 · 脱敏诊断轨迹                          │   │
│  └───────────────────────────────────────────────────┘   │
│                                                          │
│  Run 管理层                                              │
│  ├─ Agent Runtime（Eino ADK：ReAct / 多智能体）          │
│  ├─ 执行守卫（工具白名单 / 目录 / 审批 / 同步 Hook）      │
│  ├─ Goal Engine（目标循环 / 完成校验 / 预算控制）         │
│  ├─ TaskManager（后台任务 / 子智能体）                    │
│  └─ Scheduler（cron / 闲时 / 一次性）                     │
│                                                          │
│  扩展层                                                  │
│  ├─ 内置工具与 Provider（Go 接口注册表，编译期）          │
│  ├─ 脚本插件（热插拔）+ 元工具（创造模式）+ PTC 运行时    │
│  ├─ Skills / Hooks（声明式，作用域：项目 > 用户 > 内置）  │
│  └─ MCP Client Manager（外部生态，stdio / HTTP）          │
│                                                          │
│  存储层                                                  │
│  ├─ SQLite：会话 / 消息 / Run / 事件 / Goal / 任务 / 记忆 │
│  ├─ 向量检索：embedding BLOB + Go 内余弦（internal/rag）  │
│  └─ OS Keychain：API Key                                  │
└──────────────────────────────────────────────────────────┘
```

### 2.2 核心设计决策

**D1 · LLM 调用在 Go 后端。** 界面通过服务接口触发请求和接收状态，密钥由后端读取。GUI 和 CLI 共用 Eino 运行时与应用装配。

**D2 · Run 是统一执行单元。** 用户对话、Goal 迭代、子智能体委派和定时触发都创建 Run 并分配 `run_id`。通过该标识关联消息、事件、轨迹和用量，支持追踪与回放。

**D3 · 事件传递状态变化。** Agent 事件经 `StreamEvent` 和总线通知界面及轨迹订阅者。计划确认、实施认领和终态以领域层的持久记录为准，工具许可由守卫链同步检查，阻断型 Hook 也在该链执行。

**D4 · 区分历史持久化与执行恢复。** 已确认的计划、Run 状态和结果引用保留为业务记录。Phase 2 的恢复操作由数据目录的唯一执行者完成。待确认版本继续等待用户，已中断实施保留原 Run 和已有改动，用户重新规划并确认新版本后再启动。 [数据目录执行归属](#421-数据目录执行归属)

**D5 · 三层扩展而非插件内核。** 不引入动态插件运行时（Go 缺乏成熟的进程内热插拔机制，且个人应用维护成本过高）。编译期扩展用 Go 接口注册表；运行期扩展用脚本插件；外部生态用 MCP。

**D6 · 运行模式定义单次 Run 的执行策略。** 运行模式是程序内置资产，由 `internal/agent/presets/*.json` 声明并经 `go:embed` 随应用发布；数据库只保存会话或任务选择的稳定 ID。模式组合系统提示词、工具白名单、可选默认模型、权限档位、技能和迭代上限。用户只选择模式，不编辑其内部配置。只读 `plan` 模式提供生成计划的工具策略。计划版本的确认与启动由计划流程处理。

**D7 · 项目提供独立的目录入口（Phase 2）。** 项目有稳定 ID 与有效目录，项目内创建的会话绑定该目录。全局新建的普通对话初始未绑定目录，可按需选定。项目关闭与重开管理导航状态，文件权限取决于会话实际的目录绑定。 [项目与分组](workspace-design.md#31-项目与分组)

**D8 · 用户确认具体计划版本后启动实施（Phase 2）。** 规划与实施使用各自的 Run。确认与启动复核目录、相关文件基线、实施模型和有效工具权限。确认一次版本即绑定一个实施 Run；过期或中断后，以新版本重新审阅与确认。实施固定使用已确认模型，工具调用仍须通过当前守卫。 [计划确认与实施](m2-agent-core.md#361-计划确认与实施)

**D9 · 同一会话内的会话任务跨 Run 保存进度（M7）。** 普通消息先启动普通 Run，首次创建工作项、获准发起需记录结果的副作用或发生可续作中断时才建立会话任务。来自同一个 `PlanID` 或 `GoalID` 的工作沿用已关联的任务。每次实际执行或续作各有 Run ID，旧 Run 的记录和证据继续按原来源查看。 [会话任务设计](m7-work-items.md)

**D10 · 有序执行流是过程展示的唯一事实来源。** 思考、正文、工具调用和子任务都必须保留可恢复的相对位置。思考不得聚合到首个执行块，子任务不得嵌套在思考中；运行中首个执行块标题直接显示当前活动与目标，终态显示执行摘要，不保留右侧元信息。运行中默认只显示当前活动块，折叠策略可配置为默认折叠、跟随活动或全部展开，用户手动覆盖优先。诊断轨迹只用于审计和补充详情，不能替代业务执行顺序。

---

## 3. 领域模型与存储

### 3.1 核心概念

| 概念 | 职责 | 关键关系 |
|---|---|---|
| **Project（Phase 2）** | 独立保存的本地目录入口 | 0─n Conversation，可关闭后重开 |
| **Conversation** | 用户交互的上下文，按需绑定工作目录 | 1─n Message，可归属项目 |
| **Plan（Phase 2）** | 会话内同一件计划工作的持久标识及不可变版本 | 同一 `PlanID` 串联版本和续作，每个确认版本最多绑定一个实施 Run |
| **Message / MessagePart** | 消息及持久化片段（文本、思考、错误） | Message 通过 `parent_id` 支持分支。有序助手回复关联正文、思考、工具批次与子任务步骤，并保留它们的相对位置。 |
| **Run** | 一次 Agent 执行尝试，保存唯一来源 | 可关联计划版本、Goal 轮次或自动化触发。后续也可与同一会话任务关联。消息、证据和用量仍归属实际执行的 Run。 |
| **Preset** | 程序内置运行模式 | 定义随应用发布；Conversation / Task 只保存稳定 ID |
| **Goal** | 目标驱动执行：目标 + 带来源和修订的完成标准 + 证据 + 活动时间预算 | 1─n Run（每轮迭代一个 Run）；完成标准、证据与执行配置按修订关联 |
| **Task** | 后台执行或自动化触发配置 | 每次触发关联一个 Run。任务列表查看最近一次，完成通知定位本次。 |
| **会话任务（M7 后续设计）** | 在原会话内持久保存同一件工作的进度和续作归属 | 可关联多次 Run。同一明确来源的续作沿用原任务。Run 的终态、快照和证据按原记录保留。 |
| **WorkItem** | Agent 使用的工作清单条目 | 已有条目按来源 Run 留存。后续由会话任务维护可续作清单，每次操作保留实际来源 Run。 |
| **Plugin** | 脚本插件，含声明与执行体 | 注册进工具门面，三态生命周期 |
| **Skill / Hook** | 声明式扩展（Markdown / 脚本配置） | 项目 > 用户 > 内置作用域 |
| **Memory** | 跨会话个人记忆条目 | 索引注入 + 按需召回 |
| **RunEvent** | Run 的 append-only 轨迹事件 | 按 RunID 时间轴回放 |

### 3.2 SQLite Schema

```sql
conversations(id, title, preset_id, model_id, system_prompt, workspace_path, compare_group_id, created_at, updated_at, pinned, archived)
messages(id, conversation_id, role, status, parent_id, run_id, created_at)
message_parts(id, message_id, seq, type, content, created_at, progress_part_id)
presets(id, name, icon, system_prompt, model_id, tools_json, permission_mode, skills_json, max_iterations, builtin, created_at) -- 旧版自定义预设兼容表；内置模式不再落库
providers(id, type, base_url, models_json, enabled)
goals(id, conversation_id, objective, criterion, budget_json, status, progress_json, created_at, updated_at)
tasks(id, type, status, run_id, preset_id, prompt, schedule_cron, idle_only, result_summary, created_at, finished_at)
work_items(id, conversation_id, run_id, subject, description, active_form, status, created_at, updated_at)
plugins(id, name, version, scope, path, status, risk_level, created_by, manifest_json, created_at, updated_at)
memories(id, category, content, summary, source, enabled, created_at, updated_at)
run_events(id, run_id, seq, type, payload_json, created_at)          -- append-only
usage_records(id, run_id, provider_id, model, input_tokens, output_tokens, cost_estimate, created_at)
documents(id, name, path, status, chunk_count)
chunks(id, document_id, seq, content, embedding BLOB)               -- 向量：Go 内余弦检索（未引入 sqlite-vec）
settings(key, value)
artifacts(id, conversation_id, run_id, title, type, current_version, created_at)               -- M5：产物头记录
artifact_versions(id, artifact_id, version, content, created_at)                               -- append-only，更新即 version+1
mcp_servers(id, name, transport, command, args, env, url, headers, enabled, status, last_error, tool_count, created_at)
im_channels(id, platform, name, direction, app_id, webhook_url, secret_ref, bind_code, enabled, created_at)   -- M6：飞书 inbound / Webhook outbound
im_bindings(id, channel_id, open_id, bound_at)                                                  -- inbound 配对绑定
worktrees(id, task_id, run_id, conv_id, path, branch, status, summary, created_at, finished_at) -- M6：并行子智能体隔离
model_prices(provider_id, model, input_per_million, output_per_million, currency, note, updated_at)  -- M5：成本估算唯一事实来源
```

约束与说明：

- 本表为摘要，schema 以 `internal/storage/migrations/` 为唯一权威。Phase 2 的项目、会话归属和计划版本通过后续追加迁移定义。
- 现有 `work_items` 行保留其 Run 归属。会话任务、续作关联和历史兼容的后续数据设计见 [M7](m7-work-items.md)。
- `run_events` 追加写入并按保留期清理。计划确认与执行结果由业务记录保存。
- `plugins.status`：`staging / active / disabled`；staging 仅存内存，固化才落库
- API Key 不入库，`providers` 存 Keychain 引用；`im_channels.webhook_url` 内含密钥，日志与轨迹禁打印全串；SQLite 驱动用 `modernc.org/sqlite`（纯 Go，免 CGO）
- 对比影子会话：`archived=1` + 同 `compare_group_id`，`ConversationRepo.List` 的 `archived=0` 过滤保证其不进会话列表（M5 D6）
- 项目记忆 `AGENTS.md`、技能文件、插件目录存文件系统，不入库

---

## 4. 后端设计

### 4.1 模块结构

```
walle-agent/
├── main.go                     # GUI 薄入口（内嵌 frontend/dist → internal/app 装配 → Run）
├── cmd/walle/                  # CLI 入口：serve（GUI）/ run（headless 单次）/ update（占位）
├── internal/
│   ├── app/                    # 应用装配：依赖创建、生命周期、GUI/Headless 入口
│   ├── services/               # Wails Services（生成 TS 绑定）
│   │   ├── chat_service.go     # 会话/消息/发送/取消/审批恢复/对比 fan-out
│   │   ├── compare_service.go  # 多模型对比与接力（M5 D6）
│   │   ├── config_service.go   # Provider/运行模式/设置
│   │   ├── goal_service.go
│   │   ├── task_service.go
│   │   ├── plugin_service.go
│   │   ├── skill_service.go
│   │   ├── memory_service.go
│   │   ├── mcp_service.go
│   │   ├── rag_service.go
│   │   ├── artifact_service.go
│   │   ├── trajectory_service.go
│   │   ├── usage_service.go
│   │   ├── remote_service.go   # IM 远程控制（飞书）
│   │   ├── ping_service.go
│   │   └── errors.go
│   ├── agent/
│   │   ├── engine.go           # Run 生命周期管理
│   │   ├── goal.go             # Goal Engine
│   │   ├── subagent.go         # 子智能体派生与回收
│   │   ├── subagent_parallel.go# Worktree 并行子智能体
│   │   ├── context_compress.go # 长上下文压缩
│   │   ├── failover.go         # 模型故障转移
│   │   └── worktree.go
│   ├── provider/               # registry / openai 兼容 / embedder
│   ├── tools/
│   │   ├── registry.go         # 统一工具门面：内置+插件+MCP 聚合
│   │   ├── builtin/            # file/shell/grep/web/skill/memory/artifact/knowledge…
│   │   ├── task.go             # 子智能体委派
│   │   ├── meta.go             # create_tool / test_tool / register_tool
│   │   ├── ptc.go              # run_program（goja）
│   │   ├── memory.go           # save_memory / recall_memory
│   │   └── mcp/                # MCP → Eino tool 适配
│   ├── plugin/                 # manifest / loader / executor / sandbox
│   ├── ptc/                    # goja 运行时（独立于 tools 门面）
│   ├── mcp/                    # MCP Client Manager（stdio / SSE / Streamable HTTP）
│   ├── skills/  hooks/         # 声明式扩展（skills/builtin 内置技能嵌入）
│   ├── task/                   # manager（后台队列）/ scheduler（cron/闲时）
│   ├── memory/                 # 记忆读写与注入
│   ├── rag/                    # 知识库：chunker / parse / store（BLOB + 余弦）/ vector
│   ├── artifact/               # 产物领域：版本化存储与 artifact_* 事件
│   ├── trajectory/             # 轨迹记录器（append-only）
│   ├── storage/                # db / models / 各 repo / migrations
│   ├── remote/                 # IM 远程控制：飞书长连接 inbound + Webhook outbound
│   ├── secret/                 # OS Keychain 封装
│   ├── notify/                 # OS 级系统通知（Windows go-toast；其余 no-op）
│   ├── eventbus/               # topic pub/sub
│   └── events/                 # StreamEvent 契约
└── frontend/
```

**双形态入口**：`main.go`（GUI，`//go:embed all:frontend/dist` 内嵌资产）与 `cmd/walle`（CLI：`serve` / `run` / `update`）共享 `internal/app` 装配（`app.New(app.Options{Assets})` + `Run`）；CLI 的 `serve` 不内嵌资产，从磁盘 `frontend/dist` 加载。启动顺序（存储打开 → 崩溃恢复 → 装配 → 服务注册 → 窗口创建 → Run）为工程契约 §7.2 固定流程，GUI 与 headless 一致。GUI 使用独立的 32px 顶部 Chrome，左侧显示 walle logo 与应用名，侧栏与主区域位于其下方；Windows/Linux 在 Chrome 右侧渲染窗口按钮，macOS 通过 `MacTitleBarHidden` 保留左侧原生交通灯并预留安全区。侧栏采用 280px DeepSeek 式结构，页面页头最小高度 40px。

### 4.2 Agent 运行时

基于 Eino ADK 的 `adk.NewChatModelAgent` 运行 ReAct，使用框架的工具调用、结果回填和模型故障转移。当前 `Runner` 负责单次运行，跨进程恢复以应用持久状态和各流程的恢复契约为准。

```go
agent, _ := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
    Name:        preset.Name,
    Instruction: buildSystemPrompt(preset), // 预设提示词 + AGENTS.md + 记忆索引 + 技能索引
    Model:       chatModel,
    ToolsConfig: adk.ToolsConfig{
        ToolsNodeConfig: compose.ToolsNodeConfig{
            Tools: toolRegistry.Resolve(preset.Tools),
        },
    },
    MaxIterations: preset.MaxIterations,
})
runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent, ...})
iter := runner.Query(ctx, input)
for {
    event, ok := iter.Next()
    // → StreamEvent → EventBus（UI / 轨迹）
}
```

Run 持久状态为 `pending / running / done / failed / cancelled / interrupted`。有预留流程的 Run 从 `pending` 认领到 `running`。等待审批是执行中的一个阶段，可通过 `CancelRun` 停止该次执行。启动时收尾遗留 Run 和流式消息。计划、Goal 与周期调度按既有恢复规则处理。

Phase 2 的 Run 准备或认领事务写入用户消息、正文和助手占位。只有正文和终态成功落库后才发布完成事件，写入失败与取消分别回传可判定的状态。对话、Goal 和多模型对比共用这一约束。

M7 将步数到达上限与进程中断分别记录。用户从原会话任务继续时，新的 Run 读取已保存的进度和已知证据，并复核当前目录、配置和权限。对效果未知的操作先核验，重启或继续均不自动重放已执行或结果未知的操作。计划实施中断后仍须重新规划并确认新版本，Goal 仍由用户按完成标准验收。 [会话任务与续作](m7-work-items.md)

#### 4.2.1 数据目录执行归属

Phase 2 拟让每个规范化的 `WALLE_DATA_DIR` 同时只有一个执行进程。GUI 和 CLI 在打开存储及启动恢复前获取操作系统级独占锁，持有到后台 Run 收尾及数据库关闭。占用时，后启动的入口报告数据目录正在使用。需要并行运行时可显式配置另一个数据目录。

唯一执行者负责计划确认后的 Run 认领、调度和启动恢复。获得锁后可将上一执行者遗留的进行中记录标为中断。已确认待启动的计划也保留原 Run ID，由用户重新规划并确认新版本。锁按数据目录区分执行进程，同一进程内仍可按会话和调度规则处理多条 Run。

验收覆盖：GUI 正在运行时，以同一目录启动和退出 CLI，GUI 的 Run 继续；原执行者实际退出后，下一进程才标记遗留记录；重复启动和重开会话均保持原实施 Run 的唯一性。

### 4.3 事件总线与轨迹

Agent 事件沿用 `StreamEvent`。诊断轨迹按 Run 存入 `run_events`，落盘字段应按事件类型选择并脱敏，遵守工程契约 §10.1。完整原始事件与调试内容的落盘路径属于本节整改范围。

计划版本、确认结果、Run 状态、验证结果及产物版本引用属于业务记录。界面重开时查询服务端状态，流式事件用于刷新。关闭或清理诊断轨迹后，原会话仍能恢复待确认计划、实施状态与已保存结果。

[对话执行过程展示](conversation-progress-design.md) 以助手消息为归属。`message_progress`、`message_progress_parts` 和 `message_progress_calls` 保存展示版本、逻辑位置与脱敏调用状态；正文仍从 `message_parts` 读取。工具结果更新对应调用的状态，批次的位置保持稳定。重载以已提交的显示顺序为准，诊断轨迹按现有设置独立记录。没有可靠结果的已结束调用显示「结果未知」。旧消息沿用已有正文和可单独查看的过程记录。

#### 4.3.1 有序执行流与展示归属

- 思考、正文、工具调用和子任务统一视为有序执行流中的步骤。每段思考必须保留其产生时的相对位置，不得在读取时全部合并到首个执行块。
- 子任务通过父子 Run 关系关联来源，但在父消息执行流中与工具调用同级展示，不得挂载到思考块或作为思考的子项。
- 每段思考开启一个独立轻量执行块，后续工具批次可并入该块；正文或独立状态提示会分隔执行块，避免整条消息合成一个大分组。运行中首个块标题直接显示当前活动与真实目标；终态块标题显示「执行过程 / 执行工具 N 次 / 子任务」；不保留右侧元信息。
- 方案二已落地：迁移 `0022` 为 `message_progress_parts` 增加 `is_thinking` 判别列，`AppendProgressThinking` 将每轮 `ReasoningContent` 写为独立有序进度段；DTO 以 `kind = thinking` 返回。旧消息仍兼容 `ProgressPartDTO.thinking` 的聚合回退。
- 诊断轨迹 `run_events` 可以记录思考事件用于审计，但轨迹关闭或完全访问运行省略诊断时，已提交的业务执行顺序仍须可恢复。

### 4.4 Goal Engine

```go
type Goal struct {
    ID, ConversationID  string
    Objective           string  // 目标
    CompletionCriterion string  // 可校验的完成标准
    Budget              Budget  // maxTurns / maxTokens / maxDuration
    Status              string  // active/paused/blocked/awaiting_review/completed/failed/cancelled
}
```

执行机制：

1. 用户给出目标与完成标准，创建时确认执行模型、预设和预算。续跑沿用该目标保存的执行配置。
2. 每轮迭代创建一个 Run。验收模型根据该轮输出提出建议，目标进入待验收后由用户核验实际结果并确认达成。
3. 未达成且预算未耗尽：注入"当前状态 + 差距"继续迭代
4. 连续 3 轮无实质进展：置 `blocked`，通知用户介入
5. 时间预算从创建起计算，执行、审批和验收共用截止时间。每次模型调用前按剩余额度预估输入并限制输出，使用供应商报告或本地估算累计用量。实际计费以供应商为准。

### 4.5 子智能体

主 Agent 通过 `task` 工具派生子智能体：

- **上下文隔离**：子智能体只接收任务简报，不继承主会话历史；结果以摘要回收
- **独立预算**：每个子智能体有独立的轮次/token 上限
- **并行与隔离**：默认并行上限 3；代码修改类任务可选 Git Worktree 隔离（`.worktrees/<task-id>` 独立 checkout），完成后主 Agent 审查 diff 再合并
- **事件关联**：子智能体 Run 通过父 `run_id` 关联，在父消息执行流中与工具调用同级展示，不嵌套在思考中。单个 `task` 子 Run 失败时父工具调用同步失败；`task_batch` 按单项聚合失败，不因一个子任务失败而否定其余结果。

### 4.6 扩展体系

```
┌────────────────────────────────────────────────────────┐
│ 声明式扩展：Skills（SKILL.md）/ Hooks（hooks.json）     │
│ 作用域：项目 > 用户 > 内置                              │
├────────────────────────────────────────────────────────┤
│ 脚本级扩展：脚本插件（plugin.json + 执行脚本）          │
│ 热插拔 · 免编译 · Agent 可自生成（创造模式）            │
├────────────────────────────────────────────────────────┤
│ 生态级扩展：MCP Server（stdio / SSE / Streamable HTTP） │
├────────────────────────────────────────────────────────┤
│ 编译期扩展：内置工具 / Provider / 元工具（Go 接口）     │
└────────────────────────────────────────────────────────┘
```

脚本插件与 MCP 的分工：MCP 适合有状态、长连接、社区现成的服务；脚本插件适合轻量、一次性、个性化的小工具——单目录纯文本、可 diff、可 git 管理、Agent 能写。

### 4.7 脚本插件与创造模式

**插件清单 `plugin.json`**：

```json
{
  "name": "query_internal_db",
  "version": "0.1.0",
  "description": "查询内部订单数据库，返回最近 N 条订单",
  "parameters": { "type": "object", "properties": { "limit": { "type": "integer", "default": 10 } } },
  "entry": "run.py",
  "runtime": "python3",
  "riskLevel": "low",
  "timeoutMs": 30000
}
```

**加载**：用户级 `~/.walle/plugins/`、项目级 `<workspace>/.agent/plugins/`；监听目录变化热加载/卸载；重名项目级覆盖；支持逐个启停。

**执行**：fork 子进程，stdin 传参数 JSON、stdout 收结果 JSON；超时强杀、输出限长 64KB、环境变量白名单、工作目录限定 workspace。

**创造模式**——Agent 自生成插件的闭环：

```
需求描述
 → create_tool：生成 plugin.json + 脚本，临时注册（staging，仅本会话）
 → test_tool：样例输入试运行，失败则读错误自修复（限 N 次）
 → 用户审批（源码 diff 可见）
 → register_tool：固化落盘 + 全局注册（active）
```

安全约束：Agent 生成的插件默认 `riskLevel: high`，首次真实调用必审批；固化必人工确认；staging 插件崩溃自动注销，不影响主会话。配套内置"插件开发"技能，沉淀插件协议与最佳实践，提高一次生成成功率。

### 4.8 PTC 运行时

长链路任务（如"读 20 个文件提取接口并汇总"）逐轮工具调用会把中间结果灌满上下文。PTC 让模型写一段程序编排调用：

- 嵌入纯 Go JS 引擎 goja（无 CGO），提供 `run_program` 工具
- 向 JS 暴露 `callTool(name, params)` 桥（goja 事件循环 + Go channel）；`callTool` 走与直接调用相同的权限审批链
- 循环、聚合、条件判断在沙箱内完成，只有最终结果进入上下文
- 沙箱限制：执行超时、内存上限、工具调用次数上限；goja 无 IO 能力，天然隔离

```js
const files = await callTool("dir_list", { path: "./src" });
let apis = [];
for (const f of files.filter(f => f.endsWith(".go"))) {
  apis.push(...extractAPIs(await callTool("file_read", { path: f })));
}
return summarize(apis);   // 中间结果不占上下文
```

### 4.9 Skills 与 Hooks

**Skills**：`SKILL.md`（YAML frontmatter + Markdown 指令）。系统提示只注入技能名与描述索引，模型判断相关时用 `load_skill` 取全文；支持 `/skill-name` 斜杠命令手动触发；管理页按作用域启停。内置"代码审查""插件开发"两个技能。

**Hooks**：生命周期事件触发本地脚本。

| 事件 | 时机 | 用途示例 |
|---|---|---|
| `SessionStart` / `SessionEnd` | 会话创建/结束 | 注入上下文、审计 |
| `PreToolUse` / `PostToolUse` | 工具调用前/后 | 危险命令拦截、自动格式化 |
| `UserPromptSubmit` | 用户提交前 | 提示词预处理 |
| `GoalCompleted` / `GoalBlocked` | Goal 状态变更 | 通知、触发后续任务 |
| `PluginRegistered` | 插件固化后 | 安全扫描、备份 |
| `TaskScheduled` | 定时触发前 | 动态跳过本次执行 |

配置 `hooks.json`：`{event, matcher, command, timeoutMs}`。stdin 传事件 JSON，stdout 可回传注入内容，非零退出码阻断操作；超时强杀、输出限长；项目级 Hook 首次启用需用户确认。

### 4.10 记忆系统

双轨记忆：

- **项目记忆**：workspace 根目录 `AGENTS.md`，项目级指令与背景，随系统提示注入
- **个人记忆**：`memories` 表，category 为 `profile / preference / project / fact`

个人记忆机制：

- 写入：用户显式"记住…"；Agent 通过 `save_memory` 提议（走审批流）；设置页手动添加
- 注入：系统提示只放索引（category + summary），模型用 `recall_memory` 按需取全文
- 控制：条目全部可见/可编辑/可删除/可停用；可按会话关闭注入
- 红线：模型被指示拒绝写入密码密钥类信息；记忆内容在轨迹中脱敏

### 4.11 任务调度

- **后台任务**：任何 Run 可转后台，不阻塞对话；完成发系统通知
- **cron 定时**。`robfig/cron` 注册仍启用的周期规则，重启后等待下一个触发点。任务条目和完成通知可回到来源会话与对应 Run。
- **闲时任务**：监听系统空闲（Windows `GetLastInputInfo` / macOS CGEventSource），空闲超阈值时执行排队任务
- **一次性任务**。调度器处理指定时刻的执行，启动时补触发错过不超过一小时的待执行任务。
- **工作项与会话任务**。`TaskCreate/TaskList/TaskGet/TaskUpdate` 维护当前会话任务的清单。历史 Run 保留当次清单修订、来源和结果。后台任务与触发规则仍由任务中心管理。 [会话任务设计](m7-work-items.md)

### 4.12 Provider 与上下文管理

各家模型统一收敛到 Eino 的 `model.ToolCallingChatModel` 接口。DeepSeek、GLM、Kimi 等走 OpenAI 兼容协议，内置端点模板，填 Key 即用。

```go
type ProviderConfig struct {
    ID, Type, BaseURL string
    APIKeyRef string      // Keychain 引用
    Models    []ModelMeta // 上下文长度 / 视觉 / 工具调用 / 推理能力位
    Extra     map[string]any
}
```

长程上下文策略：

1. 超窗口阈值时保留 system + 最近 N 轮，中间历史用小模型摘要压缩（Eino Chain）
2. 工具输出超阈值截断，提示可用 offset 续读
3. 长链路编排引导使用 PTC，中间结果不进上下文
4. 子智能体上下文隔离，主会话不被中间过程污染
5. 按模型价格表估算成本，Run/Goal/会话三级可见

普通 Run 在准备会话历史时按文本估算决定是否压缩。Provider 使用实际请求中的历史、指令、工具定义及结果估算输入。模型窗口取自当次 Provider 配置。固定模型流程继续按自身的端点约束运行。 [历史压缩](m6-advanced.md#37-上下文压缩t8)

每次模型请求分别记录实际窗口、输入估算、供应商上报用量及压缩状态。备用模型重新读取自身的容量元数据，已固定的模型和端点继续遵守原 Run 的授权。会话用量和窗口快照独立持久化，重开应用后可按来源查询。 [对话观测设计](conversation-observability-design.md)

---

## 5. 前端设计

### 5.1 技术选型

| 项 | 选择 |
|---|---|
| 框架 | Vue 3 + TypeScript + Pinia + Vue Router |
| UI 库 | Naive UI |
| Markdown | markdown-it + highlight.js，dompurify 消毒（LLM 输出不可信） |
| 样式 | UnoCSS |
| 后端交互 | Wails v3 TS 绑定 + `Events.On("chat:event")` |

### 5.2 页面与交互

Phase 2 的对话页由三个区域组成。项目管理、目录绑定和右侧标签详见[工作区设计](workspace-design.md)。

| 区域 | 职责 |
|---|---|
| 左侧导航 | 直接新建普通对话，添加和重开项目，从项目创建或继续会话，以及进入搜索、任务中心和设置 |
| 对话 | 页头显示标题、目录和工作区开关。会话内显示消息、计划确认、任务进度、审批和输入区 |
| 右侧工作区 | 与对话并排，可调宽与折叠。目录视图展示当前文件与 Git 变更，结果与证据视图展示验证、文件和产物版本；Run 技术详情仅作为可选高级诊断。 |

关键交互：

- **空态与会话态**：无消息时问候语与输入卡整体垂直居中（悬浮态，带投影）；有消息后输入卡停靠消息流底部（停靠态）——同一张卡片两种形态，避免空态与输入区割裂
- **对比模式**：经输入区「+」菜单开启，一条消息 fan-out 到 1–4 个 Provider 并排渲染，显示各自耗时与 token；支持选某回答"接力"为下一轮输入（M5 D6）
- **并排审阅**。从消息、工具卡片或搜索结果打开文件与差异，右侧预览与对话独立滚动。产物在工作区复用已有预览、编辑和版本功能。
- **计划卡**。用户在原会话核对计划版本、相关基线、实施模型、预设及目录，再确认实施。中断时保留原 Run 和已有结果，用户可重新规划并确认下一版。
- **结果与证据**。从助手回复或任务概览直接打开验证结果、文件和产物版本，普通任务路径不提供 Run 技术详情；脱敏轨迹仅作为可选高级诊断。Git 差异标明实时来源，非 Git 目录按文件、产物和验证结果验收。[执行概览统一设计](execution-overview-design.md)
- **Goal 摘要与决策卡片**：概览只读展示目标、当前活动和预算；完成标准、逐项证据、Judge 理由及许可操作在对话决策卡片中提供
- **任务中心**。管理后台任务和触发规则，任务项与完成通知链接到来源会话和对应结果消息。
- **插件管理**：脚本插件列表（作用域/状态/风险级/创建者 user|agent）、源码 diff、staging 固化确认；MCP 含"发现"Tab（curated 社区 Server 一键导入）
- **设置**：Provider 管理（Key + 连通性测试）、权限默认值、记忆管理、用量图表、轨迹保留期
- **命令面板**。Ctrl/Cmd+K 全局唤起，支持会话导航、设置和文件搜索。Phase 2 中文件结果按当前会话目录查询，并在右侧工作区打开。

### 5.2.1 输入区（Composer）

单一悬浮卡片（输入框 + 底栏一个容器），视觉细节以 `docs/ui-design-spec.md` §3.5 为唯一事实来源；此处记录结构决策：

```
┌──────────────────────────────────────────────┐
│ 输入框（/ 触发技能浮层，锚定输入框顶部展开）    │
├──────────────────────────────────────────────┤
│ [+]  权限模式芯片        模型选择      [↑/■]  │
└──────────────────────────────────────────────┘
```

- **输入区「+」菜单放发起动作**。用户可为下一条消息选择计划。进入待确认后，原会话输入区接收该版本的计划反馈，实施由对应的确认操作启动。计划结束或显式取消后，原会话恢复普通发送。目标和对比各自沿用已有流程。
- **审批按钮显示当前会话生效的审批策略**。Agent 预设在设置中选择。计划生成固定使用只读工具，计划确认卡展示实施预设和审批策略。
- **斜杠技能浮层**：输入 `/` 触发，锚定输入框顶部展开，列表项 = 图标 + `/name` + 描述；`/skill-name 剩余文本` 发送时展开为技能全文
- **发送/停止**：Enter 发送、Shift+Enter 换行；生成中发送钮变为停止方块（danger）
- **跟随会话绑定**：模型与预设跟随会话（切换会话同步），用户可在发送前临时改选（按消息覆盖）

### 5.3 状态与性能

Pinia 八块 store：会话（消息树/流式增量/审批队列/子智能体/对比槽位）、Config（Provider/模型/预设）、Goal（目标进度）、Task（后台/定时任务）、IM（远程渠道与消息）、RAG（知识库文档）、Trajectory（轨迹查询）、Usage（用量统计）。跨组件状态只进 store，UI 细节归组件。

性能要点：token delta 用 buffer + `requestAnimationFrame` 批量 flush，避免逐 token 触发响应式；对比槽位事件按 `assistantMessageId` 归位（长列表虚拟化为预留优化，尚未实现）。

### 5.4 系统能力

Wails v3 提供：系统托盘 + 全局快捷键唤起（定时/闲时任务的前提）、单实例、开机自启、原生菜单、系统通知（Goal 完成/任务完成/待审批/待固化）。

---

## 6. 前后端契约

### 6.1 流式事件协议

前端订阅单一频道 `chat:event`：

```go
type StreamEvent struct {
    ConversationID string      `json:"conversationId"`
    MessageID      string      `json:"messageId"`
    RunID          string      `json:"runId"`
    Type           string      `json:"type"`
    Payload        interface{} `json:"payload"`
}
```

| Type | 说明 | 前端表现 |
|---|---|---|
| `delta` | 文本增量 | 打字机 |
| `thinking` | 推理流 | 按有序位置插入执行流的可折叠思考步骤 |
| `tool_call` / `tool_result` | 工具调用/结果 | 与思考同级的工具步骤 |
| `interrupt` | 待审批 | 审批弹层 → `ResolveApproval` |
| `subagent_start` / `subagent_end` | 子智能体派生/回收 | 与工具同级的子任务步骤，不嵌套在思考中 |
| `goal_progress` | Goal 进度 | 只读 Goal 摘要与决策卡片按修订回查 |
| `plugin_changed` | 插件注册/固化/卸载 | 管理页刷新 |
| `usage` | token 用量 | 成本展示 |
| `done` / `error` | 结束/失败 | 消息定稿 |

该契约在 M1 阶段冻结，前后端据此并行开发。

对话执行过程的实时更新采用兼容新增事件或字段，沿用 `chat:event`。历史及漏收事件后的显示使用服务端已提交的正文、思考、工具批次和子任务位置；运行中首个执行块标题直接展示当前活动，终态只展示执行摘要。 [对话执行过程展示](conversation-progress-design.md) · [消息执行块设计](message-execution-block-design.md)

### 6.2 Service API 概览

| Service | 主要方法 |
|---|---|
| ChatService | 会话 CRUD、发送消息、CancelRun、ResolveApproval（审批决策）、消息列表 |
| 项目接口（Phase 2 草案） | 添加或重开项目、重命名、关闭、列表及从项目创建会话 |
| 计划接口（Phase 2 草案） | 生成、读取与细化版本，显式确认实施或取消待确认计划 |
| CompareService | 多模型对比 fan-out、AdoptComparison（接力为主会话） |
| ConfigService | Provider CRUD、连通性测试、内嵌运行模式列表、设置 |
| GoalService | Goal 创建/查询、标准与证据验收、暂停/继续/终止、预算与目标修订 |
| TaskService | 后台/定时/闲时任务 CRUD、立即触发 |
| PluginService | 插件列表/启停/源码/固化确认/删除 |
| SkillService | 技能列表/启停/内容读取 |
| MemoryService | 记忆 CRUD、注入开关 |
| FileService | 目录列表、文件搜索和分段读取。Phase 2 草案增加会话目录参数、变更列表和逐文件 diff |
| MCPService | Server 配置/状态/发现目录 |
| RAGService | 文档导入/检索/知识库管理 |
| ArtifactService | 产物列表/版本/内容读写 |
| TrajectoryService | Run 事件查询（轨迹回放） |
| UsageService | 用量记录/成本报表、模型价格表 |
| RemoteService | IM 渠道 CRUD/配对/消息收发 |
| PingService | 连通性探测 |

---

## 7. 安全模型

### 7.1 权限与审批

工具按风险分级，注册时声明 `riskLevel`：

| 级别 | 工具 | 默认策略 |
|---|---|---|
| 低 | file_read、dir_list、grep | 常用预设直接放行 |
| 中 | task、task_batch、run_program、web_fetch | 标准预设请求审批 |
| 高 | file_write、shell_exec、插件试运行和固化 | 标准预设请求审批 |

权限模式按当前工具风险确定审批需求。`strict` 和 `balanced` 对中高风险工具走审批链。`auto` 放行中低风险工具，写文件、执行 Shell 等高风险工具仍走审批链。各档位都经过 Hook、工具白名单和工作目录校验。命令行单次运行无法请求人工批准，需要新授权的操作会被拒绝。

全局审批以发起请求的会话、Run、项目及有效目录为准。Phase 2 审批界面须展示这些信息，便于定位后台任务和独立 Worktree。「本会话总是允许」绑定请求会话。来源无法确认时提供定位和拒绝操作，暂停允许。 [审批界面规范](ui-design-spec.md#33-工具审批)

文件工具和右侧文件服务应在打开时约束工作区边界。Shell 设置会话的有效目录为初始目录，进程仍具宿主权限，工作区校验、审批与 Hook 仍适用。需要系统级隔离的命令场景应单独验收，Plan 阶段仅开放可落实只读约束的执行链。 [工作区工具边界](workspace-design.md#32-工具根目录传递)

单轮完全访问的宿主范围、审批、撤回和验收见 [完全访问权限设计](full-access-design.md)。

### 7.2 生成代码安全

- Agent 生成插件按高风险处理，固化需要独立审批。
- 脚本插件在子进程运行，入口路径应在落盘前经根目录校验，注册时拒绝无法识别的风险等级。子进程权限与工具工作区分别验收。
- goja 通过 `callTool` 执行的工具沿用当前 Run 的白名单、审批和 Hook，运行时限制执行时长与调用次数。
- 项目目录的扩展加载和信任范围见 [Phase 2 工作区设计](workspace-design.md#33-项目级扩展的过渡策略)。

### 7.3 密钥与隐私

- API Key 一律存 OS Keychain（`zalando/go-keyring`），数据库只存引用
- 日志与轨迹脱敏；记忆内容不入轨迹明文；敏感会话可关闭轨迹
- 模型被指示拒绝将密码密钥写入记忆

---

## 8. 开发路线图

六个里程碑，每个有明确验收标准：

| 里程碑 | 内容 | 验收标准 |
|---|---|---|
| **M1 对话基座** | Wails v3 脚手架、Service 绑定与事件总线、Provider 配置、流式对话、会话持久化、`StreamEvent` 契约冻结 | 填 Key 后与任意 OpenAI 兼容端点多轮对话，重启保留历史 |
| **M2 Agent 内核** | Eino ADK 接入、内置工具、审批与权限模式、过程可视化、Skills/Hooks、AGENTS.md、计划模式、记忆模块 | "读取目录并总结代码结构"端到端完成；危险命令被 Hook 拦截；跨会话记忆生效 |
| **M3 自主执行** | Goal Engine、子智能体、后台任务、cron/闲时调度、轨迹落盘与回放 | Goal 自主迭代直至达成；定时任务到点执行并通知；任意 Run 可回放 |
| **M4 扩展生态** | 脚本插件加载/执行、创造模式元工具与固化流程、PTC 运行时、MCP Host 与发现目录、内嵌运行模式 | 手写插件热加载可用；一句话让 Agent 自生成工具并固化；接入 2-3 个社区 MCP Server |
| **M5 知识与体验** | RAG 知识库（BLOB + Go 内余弦 + 引用溯源）、多模型对比/接力、Artifacts 产物面板、用量报表 | 导入 PDF/MD 可问答并展示引用；三模型同屏比稿 |
| **M6 高级与发布** | Worktree 并行子智能体、IM 远程控制（飞书/微信 Bot）、故障转移、上下文压缩、CLI/Headless、自动更新、三平台打包 | 双子智能体独立 worktree 并行；手机下发任务；三平台产物 |

M6 落地状态（2026-11-30）：Worktree 并行子智能体、飞书 IM 远程（长连接 inbound + Webhook outbound）、故障转移、上下文压缩、CLI/Headless（`cmd/walle`）已落地；微信 Bot、自动更新、三平台打包（脚本在 `scripts/build.sh`，CI 未接）待完成。

### 8.1 演进方向

1. **已有能力**。Phase 1 文件树提供目录浏览、文件搜索和分段文本预览，使用应用级路径校验与对话页头抽屉。M2 的 `plan` 预设可以生成只读计划文本，实际实施由用户另行发起。
2. **项目、计划实施和右侧审阅（Phase 2，设计中）**。先建立数据目录执行归属、项目管理与会话目录绑定，再接入版本化计划和确认认领，最后接通右侧审阅。发布验收包含 Git 项目的当前差异、非 Git 目录的产物交付，以及基线变化、跨进程启动和中断恢复。 [工作区设计](workspace-design.md) · [计划确认与实施](m2-agent-core.md#361-计划确认与实施) · [详细开发方案](phase2-implementation-plan.md)
3. **后续工作区能力**。终端和网页预览具备相应运行能力后可加入右侧标签，工作区切换快捷键在入口稳定后统一整理。

## 9. 风险与对策

| 风险 | 对策 |
|---|---|
| 流式事件适配工作量被低估 | M1 冻结 `StreamEvent` 契约并写联调 demo |
| Goal 自主循环超出预算 | 运行与校验共用截止时间，按模型能力设置输出上限并累计用量 |
| Agent 生成插件引入破坏性代码 | 默认高风险 + 固化人工审批 + diff 可见 + 子进程隔离 + `PluginRegistered` 安全扫描 Hook |
| 脚本插件质量参差（崩溃/死循环/大输出） | 超时强杀、输出限长、失败反馈 Agent 自修复 |
| 子智能体并行复杂度 | 初期限串行单层级；Worktree 并行放 M6 |
| Hooks/项目级扩展被恶意仓库利用 | 首次启用用户确认、超时强杀、输出限长 |
| goja 沙箱逃逸 | 无 IO 天然隔离 + 调用走审批链 + 资源限额 |
| MCP 子进程泄漏（Windows 启动慢） | 超时 + 健康检查 + 退出清理 + 崩溃自动重启 |
| 轨迹数据膨胀 | 保留期可配 + 定期归档 |
| 记忆隐私 | 条目全可见可删、写入走审批、轨迹脱敏、可按会话关闭 |
| 定时任务错过触发 | 重启恢复仍启用的周期计划，仅为满足时间条件的一次性任务补触发 |
| Wails v3 绑定与服务不一致 | 按锁定版本重新生成绑定，校验服务签名与既有事件契约 |
| 密钥泄露 | OS Keychain + 日志轨迹脱敏 |

### 9.1 复审整改

下列条目为工作区复审确认的待修复问题。先处理授权与持久化，再将对应回归纳入功能验收。

| 优先级 | 当前问题 | 修复验收 |
|---|---|---|
| P1 | 全局审批缺少会话和目录来源 | 在另一个项目中处理后台请求时，仍能定位实际 Run 和目录，授权绑定来源会话。 |
| P1 | 子任务预设可扩大父 Run 权限，插件风险值与入口路径校验不足 | 子任务按解析后的工具集及父 Run 审批上限约束，未知预设显式报错。插件风险无效时拒绝注册，入口路径先校验再写入。 |
| P1 | 启动 Run 的消息分多次落库，收尾可能在写入失败时报告成功 | 用户消息、正文与助手占位通过单个事务创建。正文和终态成功持久化后才发完成事件，写失败和取消保留可判定结果。 |
| P1 | GUI 与 CLI 共用数据目录，后启动的进程可能误标活跃 Run | 按数据目录取得独占执行权，只有取得执行权后才执行启动恢复。 [数据目录执行归属](#421-数据目录执行归属) |
| P1–P2 | Goal 预算参数与部分模型不兼容，重启遗留活动记录可能挡住会话 | 对普通模型与推理模型验证生成及校验请求参数。中断目标恢复到可人工续作状态。 [Goal 验收](m3-autonomy.md#33-goal-enginet3) |
| P2 | 提前停止对比可能显示失败，Worktree 目标可能在审阅后并发变化 | 停止与启动交错时显示取消。目标在检查与实际合并之间变化时保留成果并要求重新审阅。 [对比设计](m5-knowledge.md) · [Worktree 设计](m6-advanced.md) |
| P2 | 错误分类和对比生命周期分层不足 | 为认证失败、额度不足、限流提供可判定状态。对比组认领、取消与终态归领域层，Wails Service 负责参数和 DTO。 |

---

## 附录 A：竞品能力对照

设计过程中分析了六款主流产品，下表为主要能力来源对照（正文不赘述）：

| 能力 | 主要参考 |
|---|---|
| Goal 模式、Skills 格式、Hooks、权限档位 | Kimi Code CLI、智谱 ZCode |
| 长程任务上下文连续性、闲时任务、IM 远程控制、工作区能力管理 | 智谱 ZCode |
| 创造模式、PTC 编排、轨迹回放、模式即预设、Worktree 并行、存算分离、事件驱动 | DeepSeek Harness |
| 跨会话记忆、Artifacts 面板、MCP 发现目录、Projects 工作区 | Claude Desktop |
| 多模型对比/接力、嵌入模型可配 | Cherry Studio |
| 异步任务心智模型、状态可迁移、自动 Code Review（落地为 Skill） | OpenAI Codex |

明确不采纳的方向：Codex 云端执行（违背本地优先）、Cordis 式动态插件内核（Go 生态与维护成本不匹配）、Code Review 独立模块（用 Skill + 预设覆盖）。

## 附录 B：参考资料

**技术栈**

- [Wails v3.0.0 发布说明](https://wails.io/zh-cn/blog/wails-v3-released/) / [v2→v3 迁移指南](https://wails.io/zh-cn/migration/v2-to-v3/)
- [Eino ADK 文档](https://pkg.go.dev/github.com/cloudwego/eino/adk) / [cloudwego/eino](https://github.com/cloudwego/eino)
- [goja：纯 Go JS 引擎](https://github.com/dop251/goja)

**竞品分析**

- [Kimi Code Skills](https://moonshotai.org.cn/kimi-code/en/customization/skills) / [Kimi Code Hooks](https://www.kimi.com/code/docs/kimi-code-cli/customization/hooks.html) / [斜杠命令](https://moonshotai.github.io/kimi-code/zh/reference/slash-commands.html)
- [ZCode 官方文档](https://zcode.z.ai/cn/docs/welcome) / [更新日志](https://zcode.net.cn/en/changelog) / [Goal 与子智能体功能拆解](https://laodad.com/tools/7936.html)
- [DeepSeek Harness 官方仓库](https://github.com/deepseek-ai/deepseek-harness) / [Agent Preset 定义](https://github.com/deepseek-ai/deepseek-harness/blob/main/packages/preset/agent-preset/README.md) / [Preset Registry](https://github.com/deepseek-ai/deepseek-harness/blob/main/packages/preset/agent-preset-registry/README.md) / [Harness 四模式与插件架构实测](https://juejin.cn/post/7673438154771972130) / [自制插件实测](http://www.jxxy.net/ai/articles/deepseek-harness-four-modes-test/) / [创造模式教程](https://developer.cloud.tencent.com/article/2775299?policyId=1004) / [创造模式详解](https://offloop.org/zh-CN/learn/deepseek-harness-creator-mode) / [插件固化机制讨论](https://github.com/deepseek-ai/deepseek-harness/discussions/1720) / [技术全解析](https://intl.cloud.baidu.com/zh/article/8938998)
- [Claude 功能总览](https://suprmind.ai/hub/claude/features/) / [Claude Desktop Skills & MCP](https://www.verdent.ai/guides/claude-desktop-skills)
- [Cherry Studio 功能](https://cherrystudiocn.app/features/) / [工具与知识库文档](https://cherryai.com.cn/docs/zh-cn/advanced-basic/agent-workspace/tools-knowledge-skills-mcp/)
- [Codex DevDay 2026 更新](https://apifox.com/apiskills/codex-devday-2026-updates/) / [云端 vs 本地架构对比](https://jangwook.net/zh/blog/zh/openai-codex-api-release-vs-claude-code-comparison-may-2026/) / [客户端工作流](https://cloud.tencent.com/developer/article/2689134)
