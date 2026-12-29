# walle 架构设计文档

> **walle** —— 住在你电脑里、替你干活的个人智能体。
>
> 技术栈：Wails v3 + Eino（Go）/ Vite + Vue 3 + TypeScript（前端）
> 文档版本 v4.8 · 2026-12-14 · 对照代码 `daee62d`
>
> 项目绑定、计划实施、右侧工作区和会话任务续作已接入。第 8 章区分现有能力、测试覆盖和待交付内容。

---

## 1. 产品概述

### 1.1 定位

walle 是一款**本地优先的个人智能体工作台**。它以桌面应用形态运行，把大模型的对话能力、工具执行能力和可扩展的工程能力整合在一个统一环境里。

walle 不是聊天客户端，也不是单纯的编程工具。它的目标是覆盖个人使用智能体的完整光谱：

- **聊**：多模型对话、多模型对比、知识库问答
- **干**：Agent 调用工具完成真实任务（读写文件、执行命令、抓取网页）
- **盯**：给定目标后自主迭代，定时/闲时自动执行任务，完成主动通知
- **长**：能力可以生长——用户写技能、装插件，Agent 也能为自己造工具

### 1.2 设计原则

以下五条原则是全部架构决策的依据，正文不再赘述动机：

| 原则 | 含义 |
|---|---|
| **本地优先** | 工作、会话及确认记录由本机存储，密钥存入系统凭据库。模型请求发送至所选服务，完全本地的模型与工具组合可以离线运行。 |
| **一切执行皆 Run** | 对话、Goal 迭代、子智能体、定时任务统一抽象为 Run（一次 Agent 运行），按 Run 追踪过程、回放已保存记录和核算用量 |
| **流程、模型与执行权限分开** | 用户选择普通对话、计划或目标等发起方式，再由模型和预设确定该 Run 的执行策略。计划流程显式确认版本后实施。 |
| **授权与结果可核对** | 文件工作基于明确的目录，使用工具按权限规则审批。目标可选预算，始终计量。执行结果可按来源 Run 回查。 |
| **能力可生长** | 扩展分为声明式（技能）、脚本级（插件）、生态级（MCP）三层，脚本化使 Agent 自生成插件成为可能 |

### 1.3 能力地图

| 域 | 能力 |
|---|---|
| 对话 | 模型切换、同屏对比与接力、流式输出、重试提示、回到最新消息和会话搜索。消息分支入口仍禁用 |
| Agent | ReAct 工具循环、文件读写、Shell、搜索、网页抓取、审批、计划实施、任务续作和有序进度 |
| 自主 | Goal 目标入口（可校验完成标准 + 预算控制）、子智能体、后台任务、cron 定时与闲时任务 |
| 扩展 | Skills 技能、Hooks 事件钩子、脚本插件（热插拔）、创造能力预设（Agent 自生成插件）、PTC 程序化编排、MCP Host |
| 知识 | 个人记忆、项目指令（`AGENTS.md`）、知识库检索与编号来源。文档分块可在设置中查看，回答内引用跳转待实现 |
| 可观测 | 脱敏轨迹回放、请求用量和费用、上下文窗口、输出速度 |
| 产物 | Artifacts 产物面板（文档/代码/HTML 侧栏编辑预览） |
| 工作区 | 项目绑定、文件树与搜索、会话级只读附加工作区、按轮次保存的变更快照、实时 Git 差异、产物版本、上下文与执行结果审阅 |
| 远程 | 飞书长连接接收指令，飞书和企业微信群机器人 Webhook 推送结果 |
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

**D6 · 能力预设定义单次 Run 的执行策略。** 能力预设是程序内置资产，由 `internal/agent/presets/*.json` 声明并经 `go:embed` 随应用发布；数据库只保存会话或任务选择的稳定 ID。预设组合系统提示词、工具白名单、可选默认模型、权限档位、技能和允许发起的任务入口。`MaxIterations` 退出普通预设，由引擎内部统一设置安全上限；Goal、计划等独立入口的显式限制不受影响。用户只选择预设，不编辑其内部配置。只读 `plan` 预设提供生成计划的工具策略。计划版本的确认与启动由计划流程处理。

**D7 · 项目提供独立的目录入口（Phase 2）。** 项目有稳定 ID 与有效目录，项目内创建的会话绑定该目录。全局新建落在当前激活对话所属的打开项目，否则建未绑定目录的普通对话，可按需选定；同一作用域只保留一个空对话，新建时先复用。项目关闭与重开管理导航状态，文件权限取决于会话实际的目录绑定。 [项目与分组](workspace-design.md#31-项目与分组)

**D8 · 用户确认具体计划版本后启动实施（Phase 2）。** 规划与实施使用各自的 Run。确认与启动复核目录、相关文件基线、实施模型和有效工具权限。确认一次版本即绑定一个实施 Run；过期或中断后，以新版本重新审阅与确认。实施固定使用已确认模型，工具调用仍须通过当前守卫。 [计划确认与实施](m2-agent-core.md#361-计划确认与实施)

**D9 · 同一会话内的会话任务跨 Run 保存进度（M7）。** 普通消息先启动普通 Run，首次创建工作项、获准发起需记录结果的副作用或发生可恢复中断时才建立会话任务。来自同一个 `PlanID` 或 `GoalID` 的工作沿用已关联的任务。一次桌面用户指令对应一个 Run；模型提前结束但仍有可执行待办时，只在该 Run 内分段推进。手动继续或补充指令创建新 Run，旧 Run 的记录和证据继续按原来源查看。 [会话任务设计](m7-work-items.md)

**D10 · 有序执行流是过程展示的唯一事实来源。** 思考、正文、工具调用和子任务都必须保留可恢复的相对位置。思考不得聚合到首个执行块，子任务不得嵌套在思考中；运行中默认折叠执行块，仅展示当前活动标题和需要处理的状态，折叠策略可配置为默认折叠、跟随活动或默认展开，终态默认折叠，用户手动覆盖优先。诊断轨迹只用于审计和补充详情，不能替代业务执行顺序。

**D11 · 关闭桌面主窗口默认进入系统托盘。** 窗口、托盘和退出动作由 `internal/app` 集中编排：普通关闭只隐藏窗口，托盘单击恢复，显式退出才销毁窗口并进入统一停机。macOS 保留 Dock 和原生窗口按钮，Windows/Linux 保留任务栏最小化行为。详见[桌面系统托盘设计](system-tray-design.md)。

---

## 3. 领域模型与存储

### 3.1 核心概念

| 概念 | 职责 | 关键关系 |
|---|---|---|
| **Project（Phase 2）** | 独立保存的本地目录入口 | 0─n Conversation，可关闭后重开 |
| **Conversation** | 用户交互的上下文，按需绑定工作目录 | 1─n Message，可归属项目 |
| **Plan（Phase 2）** | 会话内同一件计划工作的持久标识及不可变版本 | 同一 `PlanID` 串联版本和续作，每个确认版本最多绑定一个实施 Run |
| **Message / MessagePart** | 消息及正文、思考、错误和重试记录 | `parent_id` 预留给消息分支。有序进度按助手消息定位正文、思考和工具批次。 |
| **Run** | 一次用户发起的执行及其审计，保存唯一来源 | 可关联计划版本、Goal 轮次或自动化触发。自动推进是同一 Run 内的新段；消息、证据和用量仍归属实际执行的 Run。 |
| **Preset** | 程序内置能力预设 | 定义随应用发布；Conversation / Task 只保存稳定 ID |
| **Goal** | 目标驱动执行，含目标、可修订的完成标准、证据与可选预算 | 1─n Run，按工作轮记录。完成标准、证据与执行配置按修订关联。 |
| **Task** | 后台执行或自动化触发配置 | 每次触发关联一个 Run。任务列表查看最近一次，完成通知定位本次。 |
| **会话任务（M7）** | 在原会话内持久保存同一件工作的进度和恢复归属 | 可关联多次显式执行的 Run。自动段推进不新建 Run；Run 的终态、快照和证据按原记录保留。 |
| **WorkItem** | Agent 使用的工作清单条目 | 旧清单按来源 Run 留存。新清单按会话任务维护，每次操作保留修订和来源 Run。 |
| **Plugin** | 脚本插件，含声明与执行体 | 注册进工具门面，三态生命周期 |
| **Skill / Hook** | 声明式扩展（Markdown / 脚本配置） | 项目 > 用户 > 内置作用域 |
| **Memory** | 跨会话个人记忆条目 | 索引注入 + 按需召回 |
| **RunEvent** | Run 的 append-only 轨迹事件 | 按 RunID 时间轴回放 |

### 3.2 SQLite Schema

[迁移目录](../internal/storage/migrations/) 是表名、约束和升级顺序的唯一依据。下表按业务归类，编号对应已经入库的迁移。

| 迁移 | 业务记录 |
|---|---|
| `0001–0003` | 会话、消息和片段、供应商与设置、兼容预设表、个人记忆 |
| `0004–0005`、`0014–0015` | Goal、后台任务、调度启用状态、执行配置、诊断轨迹和旧用量记录 |
| `0006–0010` | MCP 服务、文档与向量分块、费率、IM 渠道与绑定、Worktree |
| `0011–0013` | 产物及版本、对比组、旧版 Run 工作项 |
| `0016–0018` | 项目与目录模式、计划版本、Run、验证和文件与产物引用、旧版单轮完全访问回执 |
| `0019`、`0023–0024` | [会话任务](m7-work-items.md)、工作项历史、检查点、操作与核验、显式续作请求、完成证据及旧自动续作预算字段 |
| `0020`、`0022`、`0040` | [助手消息进度](conversation-progress-design.md)、工具批次、有序思考片段及 Run 收尾原因 |
| `0021` | [模型请求尝试、Run 指标和会话计量修订](conversation-observability-design.md) |
| `0025` | [Goal 验收标准、逐项证据与判断记录](m3-autonomy.md) |
| `0026–0027` | 目标标准的验收方式、逐项判断、证据引用与会话查询索引 |
| `0028` | [聊天附件](chat-attachments-design.md) |
| `0048` | [附件对象存储](chat-attachments-design.md#4-数据边界与生命周期)，将附件字节迁出 SQLite，保存 provider、root、key 与 SHA-256 |
| `0029` | [本轮文件差异](workspace-design.md#341-写入差异的来源与边界)，随 `run_files` 保存状态、差异正文和增删统计 |
| `0030` | [本地文件撤销](workspace-design.md#342-本地文件快照与撤销)，保存原文和写后内容哈希及撤销状态，原文按内容去重存放于数据目录 `snapshots/` |
| `0031` | [写入冲突](workspace-design.md#342-本地文件快照与撤销)，在 Run 收尾事务中用 `run_files.undo_blocker` 记录阻止撤销的原因，保留受管写入差异和写后哈希 |
| `0032` | [文件写前拒绝](workspace-design.md#341-写入差异的来源与边界)，记录可信未启动标记、目标路径和操作键版本，支持同键重试与显式替代 |
| `0034` | [只读附加工作区](workspace-design.md#343-只读附加工作区)，登记会话显式授权的真实目录、平台 key、目录身份和撤销/失效状态 |
| `0035` | [会话任务工作区协调](workspace-scope-recovery-fix.md)，保存任务基线、回执过期标记和内容变化恢复记录 |
| `0043–0044` | [写前拒绝自动替代](m7-work-items.md#67-失败归属与会话授权迁移)，保存严格修订顺序的替代关系与尝试结果元数据 |
| `0045` | [会话级完全访问](full-access-design.md)，保存进程内会话授权与 Run 回执，兼容旧回执实际到期日期 |

- `run_events` 按保留期清理。计划、结果、任务进度和实际请求计量保存在独立业务记录中。
- 对比组的影子会话通过 `archived` 从主列表隐藏，接力不重复计算来源请求用量。
- 内置预设随应用发布。技能、插件和项目指令保存在文件系统中。API Key 由后端通过系统凭据库访问。Webhook URL 可能包含密钥，日志与轨迹禁止输出完整地址。

---

## 4. 后端设计

### 4.1 模块结构

完整目录及职责见[包结构](../.rule/package-structure.md)。[应用装配](../internal/app/app.go)集中创建领域对象、注册工具和服务，管理窗口及组件生命周期。文档生成领域位于 [internal/docgen](../internal/docgen)，负责统一 IR 校验、DOCX/XLSX/MD/HTML/TXT 渲染、可选 LibreOffice/ReportLab PDF 转换、可选 python-pptx 演示文稿渲染与产物自验；工具写入、交付证据和 GUI 文件操作分别由工具层与 FileService 承担。

| 入口 | 运行方式 |
|---|---|
| [根目录 main.go](../main.go) | GUI 从 `resources/frontend` 加载资源；开发环境回退到仓库 `frontend/dist` |
| [cmd/walle](../cmd/walle/main.go) 的 `serve` | 与 GUI 共用资源解析；安装包读取 `resources/frontend`，开发环境回退 `frontend/dist` |
| `run --prompt` | 无窗口执行一次，标准输出接收正文增量。可用 `--workspace` 绑定目录，不启动 MCP 管理器、调度器或 IM 长连接 |
| `update [--check]` | 输出版本及占位提示，尚未联网检查或替换程序 |

GUI 与单次执行均先规范化数据目录并取得独占锁，再打开 SQLite、执行迁移、恢复遗留状态和装配依赖。GUI 随后启动后台组件与原生窗口。停机顺序见[工程契约 §7](../.rule/engineering-contract.md#7-wails-应用契约)。

### 4.2 Agent 运行时

基于 Eino ADK 的 `adk.NewChatModelAgent` 运行 ReAct，使用框架的工具调用、结果回填和模型故障转移。当前 `Runner` 负责单次运行，跨进程恢复以应用持久状态和各流程的恢复契约为准。

[Engine](../internal/agent/engine.go) 根据运行来源、预设与授权确定可用工具，常规工具调用串行经过守卫。子任务并发由 `task_batch` 在工具内部管理。模型调用使用 ADK 的重试和故障转移配置，持久化与界面通知通过同一 Run 的消息、业务记录和事件关联。

Run 持久状态为 `pending / running / done / failed / cancelled / interrupted`。有预留流程的 Run 从 `pending` 认领到 `running`。等待审批是执行中的一个阶段，可通过 `CancelRun` 停止该次执行。启动时收尾遗留 Run 和流式消息。计划、Goal 与周期调度按既有恢复规则处理。

Phase 2 的 Run 准备或认领事务写入用户消息、正文和助手占位。只有正文和终态成功落库后才发布完成事件，写入失败与取消分别回传可判定的状态。对话、Goal 和多模型对比共用这一约束。

M7 将步数到达上限与进程中断分别记录。用户从原会话任务继续时，新的 Run 读取已保存的进度和已知证据，并复核当前目录、配置和权限。对效果未知的操作先核验，重启或继续均不自动重放已执行或结果未知的操作。计划实施中断后仍须重新规划并确认新版本，Goal 仍由用户按完成标准验收。 [会话任务与续作](m7-work-items.md)

#### 4.2.1 数据目录执行归属

每个规范化的 `WALLE_DATA_DIR` 同时只有一个执行进程。GUI 和 CLI 在打开存储及启动恢复前获取操作系统级独占锁，持有到后台 Run 收尾及数据库关闭。占用时，后启动的入口报告数据目录正在使用。需要并行运行时可显式配置另一个数据目录。

唯一执行者负责计划确认后的 Run 认领、调度和启动恢复。获得锁后可将上一执行者遗留的进行中记录标为中断。已确认待启动的计划也保留原 Run ID，由用户重新规划并确认新版本。锁按数据目录区分执行进程，同一进程内仍可按会话和调度规则处理多条 Run。

验收覆盖：GUI 正在运行时，以同一目录启动和退出 CLI，GUI 的 Run 继续；原执行者实际退出后，下一进程才标记遗留记录；重复启动和重开会话均保持原实施 Run 的唯一性。

### 4.3 事件总线与轨迹

Agent 事件沿用 `StreamEvent`。诊断轨迹按 Run 存入 `run_events`，只记录显式白名单：工具调用/结果、错误、中断、子代理起止、模型重试/故障转移、usage 和 done；`delta/thinking` 及已有业务表承载的刷新通知不进入轨迹。工具参数、结果、退出码、耗时与 stderr 仅对明确凭据脱敏并保留 90 天；完全访问不再统一省略详情。详见[工程契约 §5.8](../.rule/engineering-contract.md#58-对话进度与工具批次must)。

历史瞬时轨迹和精确重复 raw thinking 通过显式 `walle maintenance` 命令清理：默认 dry-run，`--apply` 前生成一致性备份，按 keyset 小批次提交并保存 checkpoint；启动迁移不执行大规模历史删除。retention 每批最多 500 条，时间索引在历史清理完成并验证迁移成本后再发布。

计划版本、确认结果、Run 状态、验证结果及产物版本引用属于业务记录。界面重开时查询服务端状态，流式事件用于刷新。诊断轨迹缺失或过期后，原会话仍能恢复待确认计划、实施状态与已保存结果。

[对话执行过程展示](conversation-progress-design.md) 以助手消息为归属。`message_progress`、`message_progress_parts` 和 `message_progress_calls` 保存展示版本、逻辑位置与脱敏调用状态；正文仍从 `message_parts` 读取。工具结果更新对应调用的状态，批次的位置保持稳定。重载以已提交的显示顺序为准，诊断轨迹默认独立记录工具详情。没有可靠结果的已结束调用显示「结果未知」。旧消息沿用已有正文和可单独查看的过程记录。

#### 4.3.1 有序执行流与展示归属

- 思考、正文、工具调用和子任务统一视为有序执行流中的步骤。每段思考必须保留其产生时的相对位置，不得在读取时全部合并到首个执行块。
- 子任务通过父子 Run 关系关联来源，但在父消息执行流中与工具调用同级展示，不得挂载到思考块或作为思考的子项。
- 每段思考开启一个独立轻量执行块，后续工具批次可并入该块；正文或独立状态提示会分隔执行块，避免整条消息合成一个大分组。运行中首个块标题直接显示当前活动与真实目标；终态块标题显示「执行过程 / 执行工具 N 次 / 子任务」；不保留右侧元信息。
- 方案二已落地：迁移 `0022` 为 `message_progress_parts` 增加 `is_thinking` 判别列，`AppendProgressThinking` 将每轮 `ReasoningContent` 写为独立有序进度段；DTO 以 `kind = thinking` 返回。旧消息仍兼容 `ProgressPartDTO.thinking` 的聚合回退。
- 有序 thinking 是唯一常规展示事实。重放允许已验证重叠前缀加未提交后缀；模型输出边界可从偏移 0 用完整文本补齐并 seal。持续写入失败时写内部 `thinking_fallback`，part 保持未 seal，异常终止边界也执行同样的封口或兜底；fallback 不进入模型上下文、摘要或日志。
- 诊断轨迹 `run_events` 不记录 `delta/thinking`。实时事件仍推送给前端，已提交的思考顺序从消息进度恢复。

### 4.4 Goal Engine

1. [迁移 0026](../internal/storage/migrations/0026_goal_review.sql) 保存标准验收方式和逐项判断。后端返回允许动作，需澄清和需确认的目标必须先处理相应决策。详见[目标与计划验收](goal-plan-acceptance.md)。
2. 从输入区发起目标。Goal v2 保存目标、可修订的验收标准、执行配置和预算。需要澄清的标准在对话中确认。
3. 每轮执行关联独立 Run，收集文件、验证、产物和工作项等证据。验收决策卡展示标准、证据和判断理由，待验收目标由用户确认完成。
4. 连续三轮无有效进展时阻断。恢复前复核目录、模型端点、预设、工具身份和结果未知的操作。
5. Goal 始终累计轮次、Token 和活动时间。三项上限分别选填，新目标默认均不限。旧目标沿用已保存的限制，暂停、受阻、待验收和应用关闭期间不计时。普通会话任务不设总时长或总 Run 次数预算，累计 Token 仅用于统计。

状态转换和原生窗口验证范围见 [M3 验收记录](m3-autonomy.md#41-2026-12-11-goal-v2-验收记录)。

### 4.5 子智能体

主 Agent 通过 `task` 工具派生子智能体：

- **上下文隔离**：子智能体只接收任务简报，不继承主会话历史；结果以摘要回收
- **执行边界**。子任务按子预设和父级权限限制工具，禁止递归派生。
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

**加载与执行。** 应用启动时扫描用户数据目录和全局工作区的插件目录。设置页支持查看清单、启停和手动重新扫描。脚本通过子进程读取 stdin 中的 JSON，stdout 返回结果。执行器有超时及输出长度限制，子进程并没有获得操作系统级目录隔离。

**创造模式。** `create_tool` 创建会话所属的暂存插件，`test_tool` 用样例输入试运行，`register_tool` 经专项审批后固化到用户插件目录。审批被拒绝时保留暂存状态。详见[M4 扩展](m4-extensions.md#32-创造模式t4)。

### 4.8 PTC 运行时

[run_program](../internal/ptc/runtime.go) 使用 goja 运行同步 JavaScript。通过 `callTool(name, params)` 调用当前 Run 允许的工具并取得字符串。工具调用仍经过审批和守卫，禁止递归调用 `run_program`。默认超时 60 秒，最多调用工具 50 次。最终结果赋给全局变量 `result`。

```js
const files = ["README.md", "AGENTS.md"]
result = files.map(path => ({
  path,
  length: callTool("file_read", { path }).length
}))
```

### 4.9 Skills 与 Hooks

- 技能由带 YAML 元数据的 `SKILL.md` 定义。模型可通过 `load_skill` 读取全文，用户可通过斜杠命令选择技能。内置技能包括 [code-structure](../internal/skills/builtin/code-structure/SKILL.md)、[document-authoring](../internal/skills/builtin/document-authoring/SKILL.md)、[plugin-dev](../internal/skills/builtin/plugin-dev/SKILL.md) 和 [walle-dev-skill](../internal/skills/builtin/walle-dev-skill/SKILL.md)。
- **标准 Claude 技能格式兼容与导入/删除**：`SKILL.md` frontmatter 同时接受 walle 扩展字段（`triggers`、`required_tools`）与 Claude 标准字段（`allowed-tools`、`license`、`metadata` 等；`allowed-tools` 仅作兼容元数据解析，不授予任何权限）。技能目录可包含 `references/`、`scripts/`、`assets/` 等资源文件：加载技能时在正文末尾追加资源清单，模型通过 `load_skill(name, file="相对路径")` 按需读取（限相对路径、UTF-8 文本、≤1 MiB，经 `os.Root` 约束在技能目录内）。设置页「技能」支持导入 `.zip` 技能包（单个顶层文件夹或根目录含 `SKILL.md`，也可为单个 `SKILL.md` 文件），导入时校验名称（小写字母/数字/连字符，≤64）、拒绝路径穿越、符号链接与特殊文件，限制条目 ≤200、单文件 ≤4 MiB、解压总量 ≤16 MiB；导入写入用户级技能目录（`<dataDir>/skills/<name>/`）并原子落盘。用户级/项目级技能可在设置页删除（同时移除资源目录），内置技能只读不可删除。
- [Hook 配置](../internal/hooks/hooks.go)按用户数据目录、全局工作区 `.agent` 的顺序加载。工具调用链接入 `PreToolUse` 和 `PostToolUse`，前置失败会阻断执行。尚无项目级首次信任确认，切换会话不会自动加载该目录的可执行扩展。详见[工作区加载策略](workspace-design.md#33-项目级扩展的过渡策略)。

### 4.10 记忆系统

- 项目指令来自会话有效根的 `AGENTS.md`，按执行来源和目录策略加载。
- 个人记忆通过 `save_memory` 写入。可用的记忆索引包含类别和摘要，模型可通过 `recall_memory` 召回。设置页提供[列表、启停和删除](../frontend/src/components/MemoryPanel.vue)。

### 4.11 任务调度

- **后台任务**。`TaskService.RunBackgroundNow` 创建后台工作。完成通知携带对应的会话和 Run，Windows 支持系统通知。
- **cron 定时**。`robfig/cron` 注册仍启用的周期规则，重启后等待下一个触发点。任务条目和完成通知可回到来源会话与对应 Run。
- **闲时任务**。Windows 通过 `GetLastInputInfo` 读取空闲时间。其他平台的 `IdleDuration` 返回零，不能触发需要正空闲时长的任务。
- **一次性任务**。调度器处理指定时刻的执行，启动时补触发错过不超过一小时的待执行任务。
- **工作项与会话任务**。`TaskCreate/TaskList/TaskGet/TaskUpdate` 维护清单，`TaskComplete` 提交完成证据。历史 Run 保留当次清单修订、来源和结果。后台任务与触发规则仍由任务中心管理。 [会话任务设计](m7-work-items.md)

### 4.12 Provider 与上下文管理

各家模型统一收敛到 Eino 的 `model.ToolCallingChatModel` 接口。DeepSeek、GLM、Kimi 等走 OpenAI 兼容协议，内置端点模板，填 Key 即用。Codex 账户登录采用独立的 OAuth + Responses 路径，不复用 models.dev 目录或 API Key 凭据；账号认证、协议适配、订阅计量与路由身份见 [Codex 官方 OAuth + Responses 接入实现方案](codex-oauth-responses-design.md)。

[模型重试](../internal/agent/model_retry.go)对可重试且尚未输出内容的错误默认最多重试 9 次（含首次共 10 次尝试）。用户取消、执行中断及已有部分输出时跳过。每次重试先写入助手消息片段，再发布 `model_retry`。故障转移另按备用链及该 Run 的模型约束处理，详见 [M6](m6-advanced.md#35-多模型故障转移t6)。

普通 Run 在准备会话历史时按文本估算决定是否压缩。Provider 使用实际请求中的历史、指令、工具定义及结果估算输入。模型窗口取自当次 Provider 配置。固定模型流程继续按自身的端点约束运行。 [历史压缩](m6-advanced.md#37-上下文压缩t8)

每次模型请求分别记录实际窗口、输入估算、供应商上报用量及压缩状态。备用模型重新读取自身的容量元数据，已固定的模型和端点继续遵守原 Run 的授权。会话用量和窗口快照独立持久化，重开应用后可按来源查询。 [对话观测设计](conversation-observability-design.md)

---

## 5. 前端设计

### 5.1 技术选型

| 项 | 选择 |
|---|---|
| 框架 | Vue 3 + TypeScript + Pinia + Vue Router |
| UI 库 | Naive UI |
| Markdown | markdown-it + highlight.js + DOMPurify；Mermaid 代码块由统一 `MarkdownContent` 异步渲染为消毒后的 SVG，失败保留源码 |
| 代码编辑与源码预览 | CodeMirror 6，用于产物代码编辑/预览和工作区只读源码；核心与语言包按需加载，[接入边界](codemirror-integration.md) |
| 既有语法高亮 | highlight.js，继续用于 Markdown、Git diff、工具 JSON，以及工作区中 CM6 不支持或超限文件的回退 |
| 样式 | UnoCSS + 设计令牌；CM6 基础样式由 EditorView 注入，品牌化外观引用同一令牌 |
| 后端交互 | Wails v3 TS 绑定 + `Events.On("chat:event")` |

### 5.2 页面与交互

Phase 2 的对话页由三个区域组成。项目管理、目录绑定和右侧标签详见[工作区设计](workspace-design.md)。

| 区域 | 职责 |
|---|---|
| 左侧导航 | 直接新建普通对话，添加和重开项目，从项目创建或继续会话，以及进入搜索、任务中心和设置 |
| 对话 | 页头显示标题、目录和工作区开关。会话内显示消息、计划确认、任务进度、审批和输入区 |
| 右侧工作区 | 与对话并排，可调宽与折叠。目录视图展示当前文件与 Git 变更，结果与证据视图展示验证、文件和产物版本；Run 技术详情仅作为可选高级诊断。 |

关键交互：

- **空态与会话态**。新对话显示问候语与输入区。有消息后输入区移至底部，上滚查阅历史时可通过「回到最新」返回末尾。
- **多模型对比**：经输入区「+」菜单开启，一条消息分发到 1–4 个不同的模型并排渲染，显示各自耗时与 token；支持选某回答“接力”为下一轮输入（M5 D6）
- **并排审阅**。从消息、工具卡片或搜索结果打开文件与差异，右侧预览与对话独立滚动。产物在工作区复用已有预览、编辑和版本功能。
- **计划卡**。用户在原会话核对计划版本、相关基线、实施模型、预设及目录，再确认实施。中断时保留原 Run 和已有结果，用户可重新规划并确认下一版。
- **结果与证据**。从助手回复打开按 Run 保存的工作区文本差异。实时 Git 视图明确标注来源，支持按该轮文件筛选。非 Git 目录仍可查看已保存快照、文件、产物版本和验证记录。详情见[工作区设计](workspace-design.md#34-文件变更与预览)。
- **Goal 摘要与决策卡片**：概览只读展示目标、当前活动和预算；完成标准、逐项证据、Judge 理由及许可操作在对话决策卡片中提供
- **任务中心**。管理后台任务和触发规则，任务项与完成通知链接到来源会话和对应结果消息。
- **插件管理**。设置页按作用域展示插件，支持启停、查看清单与重新扫描。MCP 配置支持导入、模板选择与连接状态展示。
- **Markdown 链接**。聊天与产物中的绝对外链统一交由系统浏览器打开，禁止替换 Walle 主 WebView；危险协议直接阻止。文件预览继续按当前工作区解析相对路径与章节锚点，链接右键菜单只提供打开和复制入口。
- **设置**。管理供应商、能力预设、记忆、知识库、扩展、用量和远程渠道。
- **命令面板**。Ctrl/Cmd+K 全局唤起，支持会话导航、设置和文件搜索。Phase 2 中文件结果按当前会话目录查询，并在右侧工作区打开。

### 5.2.1 输入区（Composer）

输入框和底栏位于同一张卡片，完整交互见 [UI 设计规范](ui-design-spec.md)。

```
┌──────────────────────────────────────────────┐
│ 输入框（/ 触发技能浮层，锚定输入框顶部展开）    │
├──────────────────────────────────────────────┤
│ [+]  能力预设        权限模式芯片    模型选择      [↑/■]  │
└──────────────────────────────────────────────┘
```

- **输入区「+」菜单放发起动作**。用户可为下一条消息选择计划。进入待确认后，原会话输入区接收该版本的计划反馈，实施由对应的确认操作启动。计划结束或显式取消后，原会话恢复普通发送。目标和对比各自沿用已有流程。
- **审批按钮显示当前会话生效的审批策略**。能力预设可在输入区直接切换，也可在设置中修改。计划生成固定使用只读工具，计划确认卡展示实施预设和审批策略。
- **斜杠技能浮层**：输入 `/` 触发，锚定输入框顶部展开，列表项 = 图标 + `/name` + 描述；`/skill-name 剩余文本` 发送时展开为技能全文
- **发送/停止**：Enter 发送、Shift+Enter 换行；生成中发送钮变为停止方块（danger）
- **跟随会话绑定**：模型与预设跟随会话（切换会话同步），用户可在发送前临时改选（按消息覆盖）

### 5.3 状态与性能

[Pinia stores](../frontend/src/stores/) 按会话、项目、工作区、计划、任务、Goal、消息进度、用量、权限和扩展等职责分开。跨会话异步响应按归属、请求代次或持久修订校验。

性能要点：token delta 用 buffer + `requestAnimationFrame` 批量 flush，避免逐 token 触发响应式；对比槽位事件按影子会话 ID 归位（长列表虚拟化为预留优化，尚未实现）。

### 5.4 系统能力

桌面端通过 Wails 创建窗口并调用原生文件对话框。实例互斥按数据目录生效。Windows 使用 `go-toast` 发送任务通知，其他平台的通知实现为空。应用内快捷键由前端处理。

---

## 6. 前后端契约

### 6.1 流式事件协议

后端在 `chat:event` 频道发布 [StreamEvent](../internal/events/stream_event.go)，前端经 [API 出口](../frontend/src/api/index.ts) 订阅。线上字段为 `conversationId`、`messageId`、`runId`、`type`、`seq`、`payload` 和 `timestamp`。契约冻结后仅兼容新增，前端忽略未知事件和字段。

| 事件 | 界面用途 |
|---|---|
| `delta`、`thinking`、`tool_call`、`tool_result`、`interrupt` | 正文、思考、工具状态和审批；`delta/thinking` 仅实时展示，不进入诊断轨迹 |
| `model_retry`、`model_failover` | 助手消息显示请求重试提示。备用模型切换有独立事件，尚无专用前端提示 |
| `subagent_start`、`subagent_end`、`goal_progress`、`task_notify` | 子任务、目标和后台任务通知 |
| `plan_changed`、`work_items_changed`、`conversation_task_changed`、`full_access_changed`、`full_access_session_changed` | 刷新计划、工作项、会话任务、完全访问运行隐私标记与会话授权 |
| `conversation_progress_changed`、`conversation_observability_changed` | 按持久修订刷新消息进度与会话指标 |
| `context_compression_status` | 历史摘要开始时的临时「正在整理上下文…」提示，不作为压缩结果 |
| `plugin_changed`、`rag_document_status`、`artifact_created`、`artifact_updated` | 插件、文档与产物变化 |
| `usage`、`run_metrics`、`done`、`error` | 实时用量、执行指标和消息终态 |

对话执行过程的实时更新采用兼容新增事件或字段，沿用 `chat:event`。历史及漏收事件后的显示使用服务端已提交的正文、思考、工具批次和子任务位置；运行中首个执行块标题直接展示当前活动，终态只展示执行摘要。 [对话执行过程展示](conversation-progress-design.md) · [消息执行块设计](message-execution-block-design.md)

### 6.2 Service API 概览

| Service | 主要方法 |
|---|---|
| ChatService | 会话与消息、审批、会话级完全访问、任务推进与核验、消息进度、会话用量与上下文 |
| ProjectService | `OpenProject`、`ListProjects`、`RenameProject`、`CloseProject`、`CreateProjectConversation`、`BindConversationWorkspace` |
| PlanService | 生成、细化、查询、确认计划，取消计划或实施 Run |
| RunResultService | 按会话与 Run 读取工作项、输出、详情、事件、工具批次及写入差异，复核文件状态并按确认清单撤销 |
| CompareService | 多模型对比 fan-out、AdoptComparison（接力为主会话） |
| ConfigService | Provider CRUD、连通性测试、内嵌能力预设列表、设置 |
| GoalService | Goal 创建/查询、标准与证据验收、暂停/继续/终止、预算与目标修订 |
| TaskService | 后台立即执行，创建周期、一次性与闲时任务，列表、取消与删除 |
| PluginService | 插件列表、详情、启停与重新扫描。创建、测试、固化走受控工具 |
| SkillService | 技能列表/启停/内容读取 |
| MemoryService | 列表、删除和启停。记忆写入与召回走工具 |
| FileService | 按会话列目录、搜索、读取文件、`GitChanges`、`ReadDiff`、打开工作区；在主工作区内打开交付文档、在系统文件管理器中定位，以及经原生保存对话框确认的另存导出 |
| MCPService | Server 配置/状态/发现目录 |
| RAGService | 导入、列表、详情、删除、嵌入模型设置与重新嵌入。问答检索由 `knowledge_search` 工具执行 |
| ArtifactService | 产物列表/版本/内容读写 |
| TrajectoryService | Run 事件查询（轨迹回放） |
| UsageService | 用量记录/成本报表、模型价格表 |
| IMService | 渠道配置、启停、配对码和绑定管理。消息收发由 `internal/remote` 处理 |
| PingService | 连通性探测 |

---

## 7. 安全模型

### 7.1 权限与审批

工具按风险分级，注册时声明 `riskLevel`：

| 级别 | 工具 | 默认策略 |
|---|---|---|
| 低 | file_read、dir_list、grep、knowledge_search | 常用预设直接放行 |
| 中 | task、task_batch、run_program、web_fetch、save_artifact、document_render | 标准预设请求审批；`document_render` 生成工作区相对路径 Office/PDF/PPTX 文档并纳入交付指纹核验 |
| 高 | file_write、shell_exec、插件试运行和固化 | 标准预设请求审批 |

权限模式按当前工具风险确定审批需求。`strict` 和 `balanced` 对中高风险工具走审批链。`auto` 放行中低风险工具，写文件、执行 Shell 等高风险工具仍走审批链。各档位都经过 Hook、工具白名单和工作目录校验。命令行单次运行无法请求人工批准，需要新授权的操作会被拒绝。

`shell_exec` 的静态风险为高，`balanced` / `auto` 下按调用级分类决定是否审批：只有服务端可证明的单一、无重定向、无管道、无变量展开的只读白名单命令（如 `ls`、`cat`、`type`、`dir`）按低风险放行；写操作、构建测试、复合命令、未知命令和解析不确定的命令仍按高风险审批。`strict` 档位不降档。调用级分类只影响本次审批判断，不改变工具 Effect、操作键、验证证据与 Hook 顺序。

全局审批以发起请求的会话、Run、项目及有效目录为准。Phase 2 审批界面须展示这些信息，便于定位后台任务和独立 Worktree。「本会话总是允许」绑定请求会话。来源无法确认时提供定位和拒绝操作，暂停允许。 [审批界面规范](ui-design-spec.md#33-工具审批)

文件工具和右侧文件服务应在打开时约束工作区边界。Shell 设置会话的有效目录为初始目录，进程仍具宿主权限，工作区校验、审批与 Hook 仍适用。需要系统级隔离的命令场景应单独验收，Plan 阶段仅开放可落实只读约束的执行链。 [工作区工具边界](workspace-design.md#32-工具根目录传递)

Office/PDF/PPTX 文档生成由 `document_render` 承担，统一产出二进制文件并纳入任务交付指纹核验；文本变更仍使用 `file_write`，二进制文档不进入文本 diff 与快照撤销链。

会话级完全访问的宿主范围、审批、撤回和验收见 [完全访问权限设计](full-access-design.md)。

### 7.2 生成代码安全

- Agent 生成插件按高风险处理，固化需要独立审批。
- 脚本插件在子进程运行，入口路径应在落盘前经根目录校验，注册时拒绝无法识别的风险等级。子进程权限与工具工作区分别验收。
- goja 通过 `callTool` 执行的工具沿用当前 Run 的白名单、审批和 Hook，运行时限制执行时长与调用次数。
- 项目目录的扩展加载和信任范围见 [Phase 2 工作区设计](workspace-design.md#33-项目级扩展的过渡策略)。

### 7.3 密钥与隐私

- API Key 一律存 OS Keychain（`zalando/go-keyring`），数据库只存引用
- 日志与轨迹遵守脱敏约束。诊断轨迹默认在本地记录工具详情，仅替换明确凭据并保留 90 天，不提供用户开关；已保存的业务结果独立可查。
- [应用日志与执行故障诊断](logging-design.md)已接入桌面与 CLI 的共享装配和 Run 主链路。Zap 按 Run ID 记录故障分类、观察点和受限调用栈。文件滚动与关闭在数据目录解锁前完成。后台任务、计划、目标、轨迹、知识库、MCP 和远程模块共用实例级日志配置。应用日志级别可在设置里即时调整，不写入持久设置。失败回复提供诊断编号，设置页通过 `TrajectoryService.OpenLogDirectory()` 在系统文件管理器中打开本实例的日志目录。前端无需读取日志文件。
- 模型被指示拒绝将密码密钥写入记忆

---

## 8. 开发路线图

下表按代码现状与验收记录归纳。各阶段的历史任务清单保留当时的目标，尚无实测记录的场景单独列出。

| 模块 | 已接入 | 待实现或待验证 |
|---|---|---|
| [M1 对话基座](m1-chat-foundation.md) | 供应商、流式消息、历史与错误恢复 | 分支按钮仍禁用，真实端点验收以记录为准 |
| [M2 Agent 内核](m2-agent-core.md) | 工具循环、审批、Skills、Hooks、记忆 | 真实模型自主选用技能仍需人工核对 |
| [M3 自主执行](m3-autonomy.md) | Goal v2、子智能体、后台任务、调度与轨迹 | Goal 原生窗口完整创建、验收与恢复流程待复验 |
| [M4 扩展](m4-extensions.md) | 脚本插件、创造模式、PTC、MCP Host | 社区 MCP 服务和真实模型编排待验证 |
| [M5 知识与体验](m5-knowledge.md) | 文档检索与编号来源、对比接力、产物版本、用量报表 | 回答内引用跳转待实现，导入与模型切换存在已知问题 |
| [M6 高级与发布](m6-advanced.md) | 并行 Worktree、飞书指令、Webhook、故障转移、历史压缩、CLI、三平台交叉编译 | 自动更新、安装包、签名、公证与发布 CI 待完成 |
| [M7 会话任务](m7-work-items.md) | 单 Run 分段、跨 Run 进度、完成证据、操作核验与失败归属 | W1–W7 有历史原生记录；当前单 Run 与会话授权语义待 Windows 复验 |

### 8.1 演进方向

1. **项目、计划实施和右侧审阅已接入**。覆盖项目创建与重开、目录绑定、只读规划、版本确认、基线复核、当前 Git 差异、文件与产物版本。自动化及 Windows 实测范围见 [Phase 2 联合验收](phase2-implementation-plan.md#6-联合验收与发布)。其他平台的锁竞争与退出仍需分别验收。
2. **任务与结果入口**。概览展示活动、进度和证据，停止位于输入区，审批、计划确认和目标验收在对话内处理。当前交互与尚待复验的目标见[执行概览](execution-overview-design.md)。
3. **后续工作区能力**。外部应用入口可调用本机应用。内嵌终端和通用网页预览尚未作为工作区标签交付。

---

## 9. 风险与对策

| 风险 | 对策 |
|---|---|
| 流式事件兼容 | 兼容新增字段和类型，按持久修订恢复进度，旧消息保留原有显示路径 |
| Goal 自主循环持续消耗 | 保留单轮防空转和跨轮无进展检查。用户可按需设置轮次、Token 或活动时长上限，执行和验收共用目标用量记录。 |
| Agent 生成插件 | 暂存按会话隔离，试运行和固化进入高风险审批，固化另有专项确认 |
| 脚本插件质量参差（崩溃/死循环/大输出） | 超时强杀、输出限长、失败反馈 Agent 自修复 |
| 子智能体并行 | 限制并行数，禁止递归派生，要求隔离时必须成功创建 Worktree |
| 项目级扩展 | 仅按应用全局工作区加载可执行扩展，工具 Hook 受超时与输出限制 |
| PTC 程序编排 | 运行时限制时长和调用次数，工具经当前 Run 的守卫执行 |
| MCP 连接 | 初始化握手受超时限制，停机时关闭连接。真实服务异常断开和重连仍应验证 |
| 轨迹数据膨胀 | 按保留期清理诊断记录，用独立业务记录恢复任务进度与结果 |
| 记忆隐私 | 支持逐条停用或删除，记忆内容按日志与轨迹脱敏约束处理 |
| 定时任务错过触发 | 重启恢复仍启用的周期计划，仅为满足时间条件的一次性任务补触发 |
| Wails v3 绑定与服务不一致 | 按锁定版本重新生成绑定，校验服务签名与既有事件契约 |
| 密钥泄露 | OS Keychain + 日志轨迹脱敏 |

### 9.1 复审整改

历史复审中的审批来源、子任务权限、插件校验、Run 事务与数据目录互斥已有相应实现和回归。既有验收范围见 [Phase 2](phase2-implementation-plan.md#6-联合验收与发布) 和 [12 月 11 日整改记录](code-smells-analysis-2026-12-10.md)。以下问题仍需跟踪。

| 领域 | 待核对或修正 |
|---|---|
| 知识库 | 停用供应商后仍可能派发请求，导入中断、模型切换与重复导入见 [M5 已知问题](m5-knowledge.md#5-已知问题与验收边界) |
| Goal | 普通模型与推理模型的输出上限、共享预算与原生窗口恢复见 [M3](m3-autonomy.md#4-e2e-验收清单t8) |
| 对比 | 准备后、启动前取消的组没有保留可重复读取的取消终态。组生命周期仍由服务编排，领域边界需复核 |
| Worktree | 最后一次快照检查与 Git 更新之间仍存在外部并发变更窗口，见 [M6](m6-advanced.md#34-git-worktree-隔离t5) |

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

## 附录 C：操作键迁移修复

[0042](../internal/storage/migrations/0042_task_operation_attempt_identity.sql) 将旧库残留的 `(task_id, operation_key)` 唯一索引替换为普通索引。操作键用于关联同一逻辑操作的多次尝试；只有仍在 `pending` 的等价操作需要阻止并发重复启动，已结算结果允许模型驱动新尝试。高风险重试仍通过唯一的 `retry_of` 关联消费一次性授权。

## 附录 D：失败归属与会话授权迁移

[0043](../internal/storage/migrations/0043_task_operation_supersessions.sql) 建立写前拒绝自动替代关系，三条复合外键分别引用失败、成功和结算决议，并用检查条件保证结果修订严格递增。[0044](../internal/storage/migrations/0044_task_supersession_multiple_rejections.sql) 移除错误的替代唯一约束，使一次成功可以替代多个历史拒绝。启动恢复按同一领域政策幂等补结算，不修改已应用迁移。

[0045](../internal/storage/migrations/0045_full_access_sessions.sql) 建立会话授权与 Run 回执。旧回执保留 `session_id IS NULL` 和实际到期时间；新回执必须引用会话授权且 `expires_at IS NULL`。启动时将遗留有效会话授权转为 `interrupted`，不从历史回执恢复权限。
