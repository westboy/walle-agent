# walle 架构设计文档

> **walle** —— 住在你电脑里、替你干活的个人智能体。
>
> 技术栈：Wails v3 + Eino（Go）/ Vite + Vue 3 + TypeScript（前端）
> 文档版本：v4.2（2026-11-30）
>
> **本次更新（v4.1 → v4.2）**：文件树面板（Phase 1）落地——能力地图补「文件」，§8.1 记录已实现的 FileService、双路径校验、目录/读取上限与前端抽屉结构；会话级工作区与快捷键面板仍为后续方向。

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
| **本地优先** | 数据全部存本地 SQLite；密钥存 OS Keychain；可完全离线运行（本地模型）；不依赖任何云端服务 |
| **一切执行皆 Run** | 对话、Goal 迭代、子智能体、定时任务统一抽象为 Run（一次 Agent 运行），全链路可追踪、可恢复、可回放 |
| **模式即预设** | 标准/计划/创造/极简等运行模式不做特判，统一为"提示词 + 工具集 + 权限 + 技能"的预设组合 |
| **放手但不失控** | 自主执行必须配预算上限、权限审批、计划先行；Agent 生成的代码必须经人工确认才能固化 |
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
| 产物 | Artifacts 产物面板（文档/代码/HTML 侧栏编辑预览）、预设导入导出 |
| 文件 | 工作区文件树（目录浏览 + 文本预览 + 分段加载，`FileService`） |
| 远程 | IM 远程控制：飞书长连接 inbound 指令 + 群机器人 Webhook outbound 回推（`internal/remote`） |
| 双形态 | GUI（Wails v3）+ CLI headless（`cmd/walle`：serve / run / update），共享 `internal/app` 装配 |

---

## 2. 总体架构

### 2.1 架构图

```
┌──────────────────────────────────────────────────────────┐
│  Frontend · Vue 3 + Vite + TS + Pinia                    │
│  会话 / 对比 / 产物面板 / Goal 面板 / 任务中心            │
│  插件与技能管理 / 知识库 / 设置                           │
├──────────────────────────────────────────────────────────┤
│  Wails Bindings（请求-响应） + Events（流式推送）         │
├──────────────────────────────────────────────────────────┤
│  Backend · Go（Wails Services）                          │
│                                                          │
│  ┌──────────────── 事件总线 EventBus ────────────────┐   │
│  │   UI 推送 · Hooks 触发 · 轨迹落盘 · 审计           │   │
│  └───────────────────────────────────────────────────┘   │
│                                                          │
│  Run 管理层                                              │
│  ├─ Agent Runtime（Eino ADK：ReAct / 多智能体 / 中断恢复）│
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

**D1 · LLM 调用全部在 Go 后端。** 前端纯渲染。密钥不进入渲染进程；Eino 编排能力完整可用；UI 卡顿不影响 Agent 循环；同一后端未来可支撑 CLI/Headless 形态。

**D2 · Run 是统一执行单元。** 任何一次 Agent 执行——无论来自用户对话、Goal 迭代、子智能体委派还是定时触发——都创建 Run，分配 `run_id`。消息、事件、轨迹、用量全部挂在 `run_id` 下。这一个抽象同时解决了追踪、恢复、回放、成本核算四个问题。

**D3 · 事件总线是中枢神经。** Agent 产生的事件统一翻译为 `StreamEvent` 进入总线；UI 推送、Hooks、轨迹落盘都是总线的订阅者。组件之间不直接耦合。

**D4 · 存算分离。** 会话、Run、Goal、任务状态全部落 SQLite；Agent 运行依赖 Eino checkpoint。应用崩溃或重启后，任务可恢复、历史不丢失。

**D5 · 三层扩展而非插件内核。** 不引入动态插件运行时（Go 缺乏成熟的进程内热插拔机制，且个人应用维护成本过高）。编译期扩展用 Go 接口注册表；运行期扩展用脚本插件；外部生态用 MCP。

**D6 · 预设统一运行模式。** 预设 = 系统提示词 + 工具白名单 + 模型 + 权限档位 + 技能组合 + 迭代上限。内置六个预设：标准（全量工具，balanced）、计划（只读工具，先规划后执行，strict）、创造（启用插件元工具，balanced）、编排/PTC（`run_program` 程序化编排，balanced）、极简（仅 Shell + 文件编辑，用于模型评测，strict）、自动（全工具直接执行无审批，auto，headless 默认档）。预设可导入导出为单 JSON 文件。输入区模式芯片以预设语义呈现：计划（只读分析）/ 必要时询问（标准）/ 完全自动（自动）；专用预设（极简/创造/编排）在菜单内单独分区。

---

## 3. 领域模型与存储

### 3.1 核心概念

| 概念 | 职责 | 关键关系 |
|---|---|---|
| **Conversation** | 一次会话，绑定工作区与预设 | 1─n Message |
| **Message / MessagePart** | 消息与其有序组成（文本/思考/工具调用/错误） | Message 通过 `parent_id` 支持分支 |
| **Run** | 一次 Agent 执行的统一单元 | 关联 Message、Goal、Task、RunEvent、UsageRecord |
| **Preset** | 运行模式与智能体预设 | 被 Conversation / Task 引用 |
| **Goal** | 目标驱动执行：目标 + 完成标准 + 预算 | 1─n Run（每轮迭代一个 Run） |
| **Task** | 后台/定时/闲时任务 | 触发时产生 Run |
| **Plugin** | 脚本插件，含声明与执行体 | 注册进工具门面，三态生命周期 |
| **Skill / Hook** | 声明式扩展（Markdown / 脚本配置） | 项目 > 用户 > 内置作用域 |
| **Memory** | 跨会话个人记忆条目 | 索引注入 + 按需召回 |
| **RunEvent** | Run 的 append-only 轨迹事件 | 按 RunID 时间轴回放 |

### 3.2 SQLite Schema

```sql
conversations(id, title, preset_id, model_id, system_prompt, workspace_path, compare_group_id, created_at, updated_at, pinned, archived)
messages(id, conversation_id, role, status, parent_id, run_id, created_at)
message_parts(id, message_id, seq, type, content, tool_name, tool_input, tool_output, error)
presets(id, name, icon, system_prompt, model_id, tools_json, permission_mode, skills_json, max_iterations, builtin, created_at)
providers(id, type, base_url, models_json, enabled)
goals(id, conversation_id, objective, criterion, budget_json, status, progress_json, created_at, updated_at)
tasks(id, type, status, run_id, preset_id, prompt, schedule_cron, idle_only, result_summary, created_at, finished_at)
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

- 本表为摘要；**schema 以 `internal/storage/migrations/` 为唯一权威**（当前 0001–0012，只追加）
- `run_events` 只 INSERT，按保留期归档清理，保证轨迹完整性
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
│   │   ├── config_service.go   # Provider/预设/设置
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

基于 Eino ADK 的 `adk.NewChatModelAgent`（内置 ReAct 循环），不自写循环，直接获得：工具调用与结果回填、Runner/Session 状态管理、Interrupt/Resume 中断恢复、Checkpoint 持久化、模型故障转移。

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
    // → StreamEvent → EventBus（UI / Hooks / 轨迹）
}
```

Run 生命周期：`pending → running → (waiting_approval) → completed / failed / cancelled`。每次运行落 checkpoint，支持取消（`CancelRun`）与崩溃恢复。

### 4.3 事件总线与轨迹

所有 Agent 事件翻译为统一的 `StreamEvent`（契约见第 6 章）进入总线。轨迹订阅者将其 append-only 写入 `run_events`，记录范围包括：系统提示词快照、模型输入输出、思维链、工具调用与结果、子智能体调度、审批决策——**模型看到的一切都可追溯**。

轨迹视图支持按 RunID 时间轴回放，并可从任意事件点分叉出新会话。敏感会话可关闭轨迹落盘；记忆内容在轨迹中脱敏。

### 4.4 Goal Engine

```go
type Goal struct {
    ID, ConversationID  string
    Objective           string  // 目标
    CompletionCriterion string  // 可校验的完成标准
    Budget              Budget  // maxTurns / maxTokens / maxDuration
    Status              string  // active/paused/blocked/completed/failed
}
```

执行机制：

1. 用户给出目标与完成标准（缺省时模型辅助补全，用户确认）
2. 每轮迭代创建一个 Run，结束后用校验 prompt 或用户提供的校验脚本判断是否达成
3. 未达成且预算未耗尽：注入"当前状态 + 差距"继续迭代
4. 连续 3 轮无实质进展：置 `blocked`，通知用户介入
5. 全程预算硬约束，前端实时显示轮次与成本

### 4.5 子智能体

主 Agent 通过 `task` 工具派生子智能体：

- **上下文隔离**：子智能体只接收任务简报，不继承主会话历史；结果以摘要回收
- **独立预算**：每个子智能体有独立的轮次/token 上限
- **并行与隔离**：默认并行上限 3；代码修改类任务可选 Git Worktree 隔离（`.worktrees/<task-id>` 独立 checkout），完成后主 Agent 审查 diff 再合并
- **事件关联**：子智能体 Run 通过父 `run_id` 关联，前端嵌套展示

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
- **cron 定时**：`robfig/cron` 解析，到点向指定预设投递提示词；应用托盘常驻；错过触发在启动时合并补跑一次
- **闲时任务**：监听系统空闲（Windows `GetLastInputInfo` / macOS CGEventSource），空闲超阈值时执行排队任务
- **一次性任务**："30 分钟后提醒我…"统一走调度器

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

```
┌────────────────────────────────────────────────────┐
│ Sidebar          │  ChatView                       │
│ - 品牌/新会话    │ - 页头：标题/生成中/轨迹/产物    │
│ - 搜索(Ctrl+K)   │ - Goal 进度条                   │
│ - 会话列表       │ - 消息流                        │
│ - 任务中心       │   用户气泡/助手全文             │
│ - 设置/主题      │   思考/工具卡片/子智能体         │
│                  │   审批层/对比结果分列           │
│                  │ - 输入区(Composer 见 5.2.1)     │
├──────────────────┴─────────────────────────────────┤
│ 产物面板(右侧可收起)  轨迹抽屉  设置弹窗            │
└────────────────────────────────────────────────────┘
```

关键交互：

- **空态与会话态**：无消息时问候语与输入卡整体垂直居中（悬浮态，带投影）；有消息后输入卡停靠消息流底部（停靠态）——同一张卡片两种形态，避免空态与输入区割裂
- **对比模式**：经输入区「+」菜单开启，一条消息 fan-out 到 1–4 个 Provider 并排渲染，显示各自耗时与 token；支持选某回答"接力"为下一轮输入（M5 D6）
- **产物面板**：Agent 生成的长文档/代码/HTML/SVG 在右侧栏打开，可编辑、版本化、实时预览，不淹没消息流
- **Goal 面板**：目标、完成标准、轮次/预算进度条，暂停/继续/终止
- **任务中心**：后台任务、cron（含下次触发时间）、闲时队列统一管理
- **插件管理**：脚本插件列表（作用域/状态/风险级/创建者 user|agent）、源码 diff、staging 固化确认；MCP 含"发现"Tab（curated 社区 Server 一键导入）
- **设置**：Provider 管理（Key + 连通性测试）、权限默认值、记忆管理、用量图表、轨迹保留期
- **命令面板**：Ctrl/Cmd+K 全局唤起，会话切换/新建、设置分类跳转、页面导航、主题切换

### 5.2.1 输入区（Composer）

单一悬浮卡片（输入框 + 底栏一个容器），视觉细节以 `docs/ui-design-spec.md` §3.5 为唯一事实来源；此处记录结构决策：

```
┌──────────────────────────────────────────────┐
│ 输入框（/ 触发技能浮层，锚定输入框顶部展开）    │
├──────────────────────────────────────────────┤
│ [+]  权限模式芯片        模型选择      [↑/■]  │
└──────────────────────────────────────────────┘
```

- **「+」菜单只放"发起动作"**：设定目标（打开 Goal 创建弹窗）、对比模式（多模型并行回答）。轨迹、产物属**查看面板**，不放此处——放 ChatView 页头右侧图标按钮（无 Run 时轨迹禁用）。该分工是重构的核心决策：重构前四类语义（目标/技能/轨迹/产物）混排一行，是用起来"拼凑"的主因
- **运行模式芯片**：以预设语义为主语言——计划（只读分析：仅读取并输出计划）/ 必要时询问（标准档 balanced：高危操作仍会询问）/ 完全自动（自动档 auto：所有操作直接执行，计划模式仍只读）；芯片显示当前模式名。菜单内另有"专用模式"分区（极简/创造/编排等非权限语义的 workflow 预设），选模式即切到对应预设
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
| `thinking` | 推理流 | 可折叠思考区块 |
| `tool_call` / `tool_result` | 工具调用/结果 | 工具卡片 |
| `interrupt` | 待审批 | 审批弹层 → `ResolveApproval` |
| `subagent_start` / `subagent_end` | 子智能体派生/回收 | 嵌套卡片 |
| `goal_progress` | Goal 进度 | Goal 面板 |
| `plugin_changed` | 插件注册/固化/卸载 | 管理页刷新 |
| `usage` | token 用量 | 成本展示 |
| `done` / `error` | 结束/失败 | 消息定稿 |

该契约在 M1 阶段冻结，前后端据此并行开发。

### 6.2 Service API 概览

| Service | 主要方法 |
|---|---|
| ChatService | 会话 CRUD、发送消息、CancelRun、ResolveApproval（审批决策）、消息列表 |
| CompareService | 多模型对比 fan-out、AdoptComparison（接力为主会话） |
| ConfigService | Provider/预设 CRUD、连通性测试、预设导入导出、设置 |
| GoalService | Goal CRUD、暂停/继续/终止、进度查询 |
| TaskService | 后台/定时/闲时任务 CRUD、立即触发 |
| PluginService | 插件列表/启停/源码/固化确认/删除 |
| SkillService | 技能列表/启停/内容读取 |
| MemoryService | 记忆 CRUD、注入开关 |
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
| 低 | file_read、dir_list、grep、web_search | 放行 |
| 中 | task、schedule、run_program | 首次审批 |
| 高 | file_write、shell_exec、浏览器操作、元工具、新生成插件 | 逐次审批 |

权限模式三档：`strict`（逐条确认）/ `balanced`（只读放行、写确认）/ `auto`（全自动，仅 Hook 可拦截）。审批决策支持"允许一次 / 本会话总是允许 / 拒绝"。Shell 默认限定 workspace 内执行。

### 7.2 生成代码安全

- Agent 生成插件默认高风险级，固化必须人工确认，源码 diff 可见
- 脚本插件子进程隔离：超时、输出限长、环境变量白名单、workspace 限定
- goja 沙箱无 IO 能力，仅暴露 `callTool` 桥，限速限内存限调用次数
- 项目级 Skills/Hooks/插件首次启用需用户确认（防恶意仓库投毒）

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
| **M4 扩展生态** | 脚本插件加载/执行、创造模式元工具与固化流程、PTC 运行时、MCP Host 与发现目录、预设导入导出 | 手写插件热加载可用；一句话让 Agent 自生成工具并固化；接入 2-3 个社区 MCP Server |
| **M5 知识与体验** | RAG 知识库（BLOB + Go 内余弦 + 引用溯源）、多模型对比/接力、Artifacts 产物面板、用量报表 | 导入 PDF/MD 可问答并展示引用；三模型同屏比稿 |
| **M6 高级与发布** | Worktree 并行子智能体、IM 远程控制（飞书/微信 Bot）、故障转移、上下文压缩、CLI/Headless、自动更新、三平台打包 | 双子智能体独立 worktree 并行；手机下发任务；三平台产物 |

M6 落地状态（2026-11-30）：Worktree 并行子智能体、飞书 IM 远程（长连接 inbound + Webhook outbound）、故障转移、上下文压缩、CLI/Headless（`cmd/walle`）已落地；微信 Bot、自动更新、三平台打包（脚本在 `scripts/build.sh`，CI 未接）待完成。

### 8.1 演进方向

1. **文件树面板（Phase 1，已落地）**：`FileService`（`ListDirectory` / `ReadFile`）提供工作区目录浏览与文本预览；路径经 `tools.ResolvePath` + `EvalSymlinks` 双校验，二进制拒绝，目录最多 1000 项、单次最多 2000 行。前端为右侧可收起抽屉（目录树 + 只读预览 + 刷新 + 分段加载），入口在 ChatView 页头，与轨迹/产物并列。
2. **会话级工作区（Phase 2，未落地）**：激活 `conversations.workspace_path` 预留字段（当前仅建列、从未写入）——新建会话时选择工作目录，侧栏按工作区分组，即"轻量项目化"（不做独立 projects 表与迁移）。引擎侧工具构造需按会话解析 workspace（现为全局根），列为独立阶段，涉及 Agent 运行时改造。
3. **快捷键面板（暂缓）**：现有全局快捷键仅 Ctrl+K（命令面板），面板内容不足以支撑；待文件树/工作区落地带来新快捷键（如侧栏收起、面板切换）后一并实现。

## 9. 风险与对策

| 风险 | 对策 |
|---|---|
| 流式事件适配工作量被低估 | M1 冻结 `StreamEvent` 契约并写联调 demo |
| Goal 自主循环失控烧钱 | 预算硬上限 + 连续无进展自动 blocked + 实时成本展示 |
| Agent 生成插件引入破坏性代码 | 默认高风险 + 固化人工审批 + diff 可见 + 子进程隔离 + `PluginRegistered` 安全扫描 Hook |
| 脚本插件质量参差（崩溃/死循环/大输出） | 超时强杀、输出限长、失败反馈 Agent 自修复 |
| 子智能体并行复杂度 | 初期限串行单层级；Worktree 并行放 M6 |
| Hooks/项目级扩展被恶意仓库利用 | 首次启用用户确认、超时强杀、输出限长 |
| goja 沙箱逃逸 | 无 IO 天然隔离 + 调用走审批链 + 资源限额 |
| MCP 子进程泄漏（Windows 启动慢） | 超时 + 健康检查 + 退出清理 + 崩溃自动重启 |
| 轨迹数据膨胀 | 保留期可配 + 定期归档 |
| 记忆隐私 | 条目全可见可删、写入走审批、轨迹脱敏、可按会话关闭 |
| 定时任务错过触发 | 托盘常驻 + 启动合并补跑 |
| Wails v3 生态尚新 | 锁定 minor 版本；绑定异常时退回手写事件层 |
| 密钥泄露 | OS Keychain + 日志轨迹脱敏 |

---

## 附录 A：竞品能力对照

设计过程中分析了六款主流产品，下表为主要能力来源对照（正文不赘述）：

| 能力 | 主要参考 |
|---|---|
| Goal 模式、Skills 格式、Hooks、权限档位 | Kimi Code CLI、智谱 ZCode |
| 长程任务上下文连续性、闲时任务、IM 远程控制、工作区能力管理 | 智谱 ZCode |
| 创造模式、PTC 编排、轨迹回放、模式即预设、Worktree 并行、存算分离、事件驱动 | DeepSeek Harness |
| 跨会话记忆、Artifacts 面板、MCP 发现目录、Projects 工作区 | Claude Desktop |
| 多模型对比/接力、预设导入导出、嵌入模型可配 | Cherry Studio |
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
- [Harness 四模式与插件架构实测](https://juejin.cn/post/7673438154771972130) / [自制插件实测](http://www.jxxy.net/ai/articles/deepseek-harness-four-modes-test/) / [创造模式教程](https://developer.cloud.tencent.com/article/2775299?policyId=1004) / [创造模式详解](https://offloop.org/zh-CN/learn/deepseek-harness-creator-mode) / [插件固化机制讨论](https://github.com/deepseek-ai/deepseek-harness/discussions/1720) / [技术全解析](https://intl.cloud.baidu.com/zh/article/8938998)
- [Claude 功能总览](https://suprmind.ai/hub/claude/features/) / [Claude Desktop Skills & MCP](https://www.verdent.ai/guides/claude-desktop-skills)
- [Cherry Studio 功能](https://cherrystudiocn.app/features/) / [工具与知识库文档](https://cherryai.com.cn/docs/zh-cn/advanced-basic/agent-workspace/tools-knowledge-skills-mcp/) / [预设导入导出](https://temp53ai.uweb.net.cn/news/neirongchuangzuo/2025051993570.html)
- [Codex DevDay 2026 更新](https://apifox.com/apiskills/codex-devday-2026-updates/) / [云端 vs 本地架构对比](https://jangwook.net/zh/blog/zh/openai-codex-api-release-vs-claude-code-comparison-may-2026/) / [客户端工作流](https://cloud.tencent.com/developer/article/2689134)
