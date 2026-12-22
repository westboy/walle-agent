# walle 能力预设与任务入口优化方案

2026-12-22 · 已确认，阶段 1–5 已完成 · 配套[界面文案设计](ui-copywriting.md)、[架构设计](architecture-design.md)、[UI 设计规范](ui-design-spec.md)

2026-12-22 收尾修复：`creator` 与 `minimal` 补齐受限任务工具，避免产生交付后无法提交完成证据；空清单且 Run 成功、存在成功文件写入时，恢复投影改为 `finish_result`，界面显示「待完成」而不是「已暂停」。

本提案只调整能力预设的**命名、分组、入口位置、内置清单与切换边界**，并补上任务入口的前后端准入；不改变执行内核、工具守卫、审批链，以及 Goal / 计划快照的语义。第 8 节是可选后续：把能力声明改写成技能形式，权限边界仍归 Go。规则以 `.rule/` 为准，设计与 `.rule/` 冲突时以 `.rule/` 为准并先修规则。

## 1. 现状

### 1.1 内置预设（`internal/agent/presets/*.json`，`go:embed`）

| order | id | 名称 | 工具 | 默认审批 | 可选 |
| ---: | --- | --- | --- | --- | --- |
| 10 | `standard` | 标准 | `*` | balanced | 是 |
| 20 | `creator` | 创造 | file_read、dir_list、grep、web_fetch、create_tool、test_tool、register_tool、TaskCreate、TaskList、TaskGet、TaskUpdate、TaskComplete | balanced | 是 |
| 30 | `ptc` | 编排 | `*` | balanced | 是 |
| 40 | `minimal` | 极简 | file_read、file_write、shell_exec、TaskCreate、TaskList、TaskGet、TaskUpdate、TaskComplete | strict | 是 |
| 90 | `plan` | 只读分析 | file_read、dir_list、grep | strict | 否（计划生成 + 旧会话兼容） |
| 100 | `auto` | 自动 | `*` | auto | 否（旧版兼容） |

界面在「设置 → 工作模式」（`SettingsPresets.vue` + `PresetPanel.vue`）以卡片展示可选预设，卡片带「当前对话」徽标；非当前预设按钮显示「使用此模式」，当前预设显示「使用中」。输入区（`Composer.vue`）只在 `presetId !== 'standard'` 时显示一个模式芯片，点击后打开设置页。

### 1.2 任务入口（不是预设）

输入区「+」菜单里有三个入口：**制定计划**、**目标模式**、**多模型对比**。它们与预设是两个维度：

- 目标沿用当前预设（`resolveExecution`），并把 `PresetID`、`PermissionMode`、`ToolsJSON` 等写入 `GoalExecutionSnapshot`，恢复时由 `ValidateResume` 复核（`internal/agent/goal_admission.go`）。
- **计划生成固定使用旧版 `plan` 预设**，再由 `plan.ReadOnlyWhitelist` 收窄为只读工具（`PlanService.startGeneration` 硬编码传入 `"plan"`）；计划实施使用生成时保存的当前预设配置快照。因此“当前预设无工具”并不会自动阻止计划生成，是否允许计划必须由任务入口准入显式判断。
- 多模型对比先快照当前预设，再把 `Tools` 置空并追加纯文字比较指令（`CompareService.StartComparison`），不调用工具。

此外，`auto` 只用于旧会话兼容；`plan` 仍承担计划生成，并兼容历史会话。`ResolvePreset` 能解析到它们，`ChatService.SetConversationPreset` 目前不校验 `selectable`。`CreateConversation` 与 `ProjectService.CreateProjectConversation` 也不校验预设是否存在或可选，API 仍可创建使用旧版或非法预设 ID 的会话。

### 1.3 同一套东西有多个名字

| 位置 | 当前用词 |
| --- | --- |
| 设置导航、设置分区、`PresetPanel` 提示、`docs/ui-copywriting.md` | 工作模式 |
| 输入区芯片提示、`docs/architecture-design.md` D6、引擎错误信息 | 运行模式 |
| 工程契约、代码标识、`Preset` 结构 | 预设 |
| 「+」菜单、目标动作芯片、计划退出标签、对比错误 | 目标模式、计划模式、对比模式 |
| 预设卡片徽标 | 当前对话 |

## 2. 问题

- **P1 两个维度共用一个“模式”。** “目标模式”是任务入口，不是一种能力预设；把它和“创造/编排/极简”摆在一起，用户会以为“目标”也是预设之一。
- **P2 命名多套并存。** 工作模式 / 运行模式 / 预设指同一个对象；设置页、输入区提示、后端错误提示各说各话。
- **P3 预设切换藏在设置里。** 标准预设下输入区连模式芯片都不显示；非标准预设下点芯片打开的是设置页，不是选择菜单。
- **P4 预设集缺纯对话。** 闲聊也会按标准预设加载全部工具和任务流程提示；“极简”反而带写文件与 Shell，名为极简，实为受审批的写操作模式。
- **P5 说明和能力摘要与工具集对不上。** 极简写「文件、命令」，实际没有 `dir_list`、`grep`；标准与编排使用 `*`，却只展示「对话、文件、命令」，没有表达“全部工具”。
- **P6 切换预设没有边界校验。** `SetConversationPreset` 不检查是否运行中、是否有活跃目标或未结束计划，也不检查 `selectable`。切换后目标恢复会命中 `ErrGoalModelChanged`，但界面没有任何事先提示。
- **P7 旧版名称与入口文案混入日常路径。** 「只读分析（旧版）」「自动（旧版）」会出现在输入区回退文案中；「退出计划模式」「对比模式需要选择…」等用户可见文案仍存在。
- **P8 仅有前置检查会产生并发窗口。** “检查无 Run/Goal/Plan → 写会话预设”不是原子操作；并发发送、创建目标或创建计划可能在检查后插入，造成快照与 conversation.preset_id 不一致。
- **P9 无工具预设会注入不可用能力索引。** `buildWorkspaceInstruction` 当前无条件注入技能索引和插件索引，并提示使用 `load_skill`；零工具预设会看到无法调用的工具说明。

## 3. 目标模型

把“模式”拆成三个互不重叠的概念：

| 概念 | 回答的问题 | 界面用词 | 例子 |
| --- | --- | --- | --- |
| 能力预设 | walle 现在**能做什么**（工具集合、默认审批、系统提示、可用任务入口） | **能力预设**（短称预设） | 标准、纯对话、创造、编排、极简 |
| 任务入口 | 这一轮**发起哪种交付流程** | **任务入口**（直接写动作） | 制定计划、设定目标、多模型对比 |
| 作用域 | **对谁生效** | 状态文案 | 本对话使用中 |

规则：

1. 「模式」不再作为能力预设或任务入口的界面名词出现：不用「工作模式」「运行模式」「目标模式」「对比模式」「计划模式」。暗色模式、权限模式、工作区模式、路由模式等不属于本次清理范围。
2. 任务入口全部写成动词或动作名词；预设全部写成名词。
3. 预设只绑定对话（“切换预设只影响当前对话”）；任务入口发起一次计划链、一个目标或一次对比，不改变会话默认能力预设。
4. 不改既有 `id`。`standard / creator / ptc / minimal / plan / auto` 已被会话、任务、计划、目标快照持久化，只改展示名、说明与顺序；新增 `chat`。
5. 任务入口是否可用由预设的 `entries` 声明，前端与后端共用同一份数据，不再各写一套条件。

### 3.1 与 DeepSeek Harness agent preset 的对应

| walle | DeepSeek Harness | 说明 |
| --- | --- | --- |
| `standard` 标准 | `standard` | 同：通用 Agent，全工具 |
| `chat` 纯对话（新增） | `chat` | 同：只对话，不调用工具 |
| `creator` 创造 | `cordis`（Creator） | 同：扩展自身能力的专项预设 |
| `ptc` 编排 | `ptc` | 同：程序化编排多个工具调用 |
| `minimal` 极简 | `minimal` | 同：收窄工具集 |
| 目标（入口） | 各预设内的 goal 能力 | walle 保留为入口，是更重的多轮执行，不塞进预设 |
| 制定计划、多模型对比（入口） | — | walle 自有入口 |

结论：**能力预设集合向 DSH 看齐（补 `chat`）；目标和计划留在入口层，不动执行语义。**

## 4. 具体改动

### 4.1 预设清单与入口声明

新增 `internal/agent/presets/chat.json`：

```json
{
  "schemaVersion": 1,
  "id": "chat",
  "name": "纯对话",
  "description": "只回复文字，不调用文件、命令、网络或其他工具",
  "icon": "message",
  "capabilities": ["文字回答"],
  "systemPrompt": "你是 walle 的纯对话预设：直接回答用户问题，不调用文件、命令、网络或其他工具，不创建任务。",
  "modelRef": "",
  "tools": [],
  "permissionMode": "strict",
  "skills": [],
  "entries": ["compare"],
  "builtin": true,
  "selectable": true,
  "order": 15
}
```

配套约束：

- `Preset` 新增 `Entries []string`，`PresetDTO` 同步暴露该字段，并执行 `wails3 generate bindings -ts -d frontend/bindings ./...` 重新生成 Wails TypeScript 绑定；禁止手改 `frontend/bindings/`。
- `entries` 取值固定为 `plan / goal / compare`。内置预设必须显式声明；非法值或空声明使 manifest 校验失败。旧版存储预设的 `nil` 解释为“全部允许”，以保持既有会话兼容。
- `validatePresetManifest` 现在拒绝 `tools` 为空，改为允许空数组，并在 `Preset.Tools` 注释中写明：**`["*"]` 全部工具；空数组 = 无工具；nil 仅用于旧版兼容或运行期收窄。**
- 引擎空工具路径已有先例（目标标准推导与对比都会把 `Tools` 置空），仍需补测试确认 `buildRunTools`、ADK 工具绑定和未知工具回执都按零工具工作。
- 纯对话仍可保留项目指令、记忆索引等非工具上下文；但**不注入技能索引和插件索引**，避免出现“请使用 `load_skill`”等不可用指令。若未来需要完全隔离本地上下文，应新增独立的上下文策略，而不是复用“纯对话”名称。
- 纯对话下隐藏审批选择与会话级完全访问入口；后端拒绝为无工具预设签发完全访问授权，避免出现无意义授权和误导性授权回执。
- 名称用「纯对话」而不是「对话」：界面里「对话」已经指会话。id 用 `chat` 与 DSH 对齐。
- `Icon.vue` 没有 `message` 图标，新增一个，或复用 `chat-plus`；建议新增，避免和标准共用 `chat`。

内置预设的 `entries` 目标值：

| id | plan | goal | compare | 说明 |
| --- | --- | --- | --- | --- |
| `standard` | 是 | 是 | 是 | 保持现状 |
| `chat` | 否 | 否 | 是 | 纯对话只保留无工具对比 |
| `creator` | 是 | 是 | 是 | 保持现状；计划实施仍受创造预设工具集限制 |
| `ptc` | 是 | 是 | 是 | 保持现状 |
| `minimal` | 是 | 是 | 是 | 保持现状 |
| `plan` | 否 | 否 | 是 | 旧版只读预设不能实施计划或启动目标 |
| `auto` | 是 | 是 | 是 | 旧版兼容 |

同步修正能力摘要：

| id | 能力摘要 |
| --- | --- |
| `standard` | 全部工具 |
| `chat` | 文字回答 |
| `creator` | 读取文件、联网、插件开发、任务进度 |
| `ptc` | 全部工具 |
| `minimal` | 文件读写、命令、任务进度 |
| `plan` | 文件读取、目录、搜索 |
| `auto` | 全部工具 |

`creator`、`ptc` 的名称保持，只在 description 中补足是否联网、是否写文件的准确信息。`creator` 与 `minimal` 额外开放受限任务工具，确保产生交付或插件副作用后能够建立工作项并提交完成证据；`chat` 与 `plan` 不开放任务工具。新增预设顺序：标准（10）→ 纯对话（15）→ 创造（20）→ 编排（30）→ 极简（40）。

### 4.2 界面词表与当前文档

| 位置 | 现在 | 改后 |
| --- | --- | --- |
| 设置导航 `useSettingsDialog.ts` | 工作模式；keywords 含运行模式 | 能力预设；keywords 同步改为能力预设 |
| 设置分区标题 `SettingsPresets.vue` | 工作模式 | 能力预设 |
| 分区说明 | 选择 walle 可以使用哪些工具。切换模式只影响当前对话。 | 选择 walle 可以使用哪些工具。切换预设只影响当前对话。 |
| 卡片徽标 `PresetPanel.vue` | 当前对话 | 本对话使用中 |
| 卡片按钮 | 使用此模式 | 使用此预设 |
| 卡片成功/失败/加载/空态/旧版提示 | 工作模式 | 能力预设 |
| 输入区芯片提示 `Composer.vue` | 当前运行模式 · X / 打开运行模式 | 能力预设 · X / 打开能力预设 |
| 输入区预设名回退 | 运行模式 | 能力预设 |
| 「+」菜单项 | 目标模式 | 设定目标 |
| 目标动作芯片 | 目标模式 / 退出目标模式 | 目标 / 退出目标 |
| 计划退出标签 | 退出计划模式 | 退出计划 |
| 计划禁用提示 | 请先切换到可写入的运行模式 | 当前为旧版只读预设，无法实施计划 |
| 目标禁用提示 | 当前运行模式为只读分析，无法启动目标 | 当前能力预设为只读分析（旧版），无法设定目标 |
| 对比模型不足错误 `conversation.ts` | 对比模式需要选择 1-4 个模型 | 多模型对比需要选择 1-4 个模型 |
| 附件特殊入口提示 `attachments.ts` | 请退出当前模式或移除附件 | 请退出当前任务入口或移除附件 |
| 任务恢复提示 `taskPresentation.ts` | 请检查工作模式或工具权限 | 请检查能力预设或工具权限 |
| 插件页提示 `PluginsView.vue` | 「创造」工作模式 | 「创造」能力预设 |
| 任务表单 `TasksView.vue` | 工作模式 / 选择工作模式 | 能力预设 / 选择能力预设 |
| 引擎错误 `engine.go` | 请重新选择运行模式 | 请重新选择能力预设 |
| 工具未启用错误 `run_tools.go` | 当前运行模式未启用工具 | 当前能力预设未启用工具 |
| PTC 工具说明 `ptc/runtime.go` | 当前运行模式允许的工具 | 当前能力预设允许的工具 |
| Goal 错误 `goal.go` | 计划模式…标准或自动模式 | 只读分析预设…请选择允许目标的能力预设 |
| 计划 Hook 提示 `engine.go` | 计划模式不允许运行可执行 Hook | 计划生成不允许运行可执行 Hook |

同步更新当前文档：`docs/ui-copywriting.md`、`docs/architecture-design.md`（D6 与界面章节）、`docs/ui-design-spec.md`、`docs/plan-mode-guide.md`、`docs/model-catalog.md`。历史里程碑文档（m1–m7）与历史验收记录不追改。

文本核对只针对上述精确文案，不误删“暗色模式 / 权限模式 / 工作区模式 / 路由模式 / headless 模式”等合法术语。

### 4.3 输入区增加常显预设选择器

在输入区底栏新增一个 `ComposerMenu`（图标 `layers`，标签为当前预设名）：

- 标准预设也显示；多模型对比下隐藏，因为对比不调用工具，预设不影响结果。
- items 来自 `ConfigService.ListPresets` 中 `selectable` 的预设，按 order 排序；每项 = 图标 + 名称 + 说明，当前项 `active` 打勾。
- 选择后调用 `conversationStore.setConversationPreset(id)`；当前预设名已在入口标签更新，成功时不再追加「已应用」提示，失败展示错误。
- 抽 `usePresetCatalog` 处理加载、错误与重试，供 `Composer` 与 `PresetPanel` 共用；抽 `usePresetAvailability` 处理禁用原因，避免两处规则漂移。
- 执行中、有未结束计划或活跃目标时，菜单仍可打开查看当前预设，但不可用项显示原因；不静默失败，也不因整个触发器禁用而看不到原因。
- 切换预设时，如当前已选择“制定计划”或“设定目标”动作芯片但尚未提交，且新预设不允许该入口，则清除该动作芯片；当前预设标签与芯片消失已表达结果，不再追加「已切换为」提示。对比模式直接隐藏选择器。
- 窄窗下保留图标与可访问名称，长说明允许换行；不得因新增控件挤压发送按钮或模型选择器。

「+」菜单补分组标题（`ComposerMenu` 已支持 `section`，当前未使用）：

| 分组标题 | 项 |
| --- | --- |
| 本轮材料 | 添加附件 |
| 任务入口 | 制定计划、设定目标、多模型对比 |
| 工作区 | 工作区 |

### 4.4 新预设与入口的交互

- 纯对话预设下：**设定目标**与**制定计划**禁用，原因统一为「纯对话预设不允许发起该任务入口」；多模型对比保留。
- 后端同样按 `entries` 校验：
  - `GoalEngine.resolveExecution` 在创建 Goal 前拒绝不允许的目标入口。
  - `PlanService.generatePlan / refinePlan` 在创建计划链或新版本前，按**用户所选实施预设**的 `entries` 拒绝计划入口。不能只在 `applyPlanMode` 检查，因为计划生成实际使用 `plan` 预设。
  - `CompareService.StartComparison` 在创建影子会话前校验 `compare` 入口。
- 极简、创造、编排、标准与三个入口的组合保持现状；`creator` 的计划实施仍只能使用创造预设已开放的工具。
- 旧版 `plan / auto` 的 `entries` 保持上表行为，既有目标与计划快照不迁移。

### 4.5 切换守卫与并发一致性

`ChatService.SetConversationPreset` 增加校验：

1. 预设必须存在且 `Selectable`；旧版 `plan / auto /` 自定义预设拒绝，提示「该预设不可直接选择，请从能力预设列表选择」。
2. 会话有活跃 Run（`engine.IsBusy`）时拒绝：「本轮执行结束后再切换预设」。
3. 会话有未结束计划（`planRepo.GetActiveByConversation`）时拒绝：「请先完成或取消当前计划」。
4. 会话有未结束目标时拒绝：「请先完成或终止当前目标」。未结束状态固定为 `active / paused / blocked / awaiting_review`，与 `GoalEngine.ensureNoUnfinishedGoal` 保持一致。
5. `CreateConversation` 与 `ProjectService.CreateProjectConversation` 对新建会话只接受可选预设；旧版与非法 ID 不得通过 API 绕过选择器。

仅做上述前置检查不够，必须增加**会话配置门控**：

- 普通 Run 在读取 conversation/preset 并登记 active Run 时，与预设切换共用同一把按会话隔离的锁。
- Goal 在解析执行预设到创建 Goal 记录之间、Plan 在采集实施配置到创建计划链/版本之间，与预设切换共用同一把锁。
- `SetConversationPreset` 在同一把锁内完成“无活跃执行/目标/计划”检查与 `conversations.preset_id` 更新。
- 锁只覆盖配置读取、记录创建与 active Run 登记，不覆盖模型或工具执行；执行开始后由 active Run / Goal / Plan 持久状态继续阻止切换。
- 该门控由应用装配注入 `ChatService / GoalService / PlanService / Engine`，不需要数据库迁移；必须补并发测试证明检查与写入之间不能插入发送、建目标或建计划。

失败时不改写会话记录、也不更新会话活动时间（沿用现有测试约束）。前端设置页按钮与输入区选择器共用 `usePresetAvailability`，禁用原因与服务层一致。

### 4.6 兼容与回滚

- `chat` 会写入 `conversations.preset_id`，**不能通过删除 `chat.json` 回滚**，否则既有纯对话会话将无法解析预设。
- 安全回滚方式：保留 `chat` 定义并设为 `selectable=false`，新会话不再可选，既有会话继续按零工具运行。
- 若要回退到不认识 `chat` 的旧二进制，必须先发布“能解析但不可选 `chat`”的兼容版本，或提供显式数据迁移；禁止把 `chat` 静默映射到 `standard`，因为那会扩大工具权限。
- 阶段 1–5 无数据库迁移；回滚不删除既有预设 ID。

## 5. 实施步骤

| 阶段 | 内容 | 主要文件 | 验收 |
| --- | --- | --- | --- |
| 0 决策 | 确认第 7 节待确认项 | — | 决策记录 |
| 1 预设与契约 | 新增 `chat.json`；`Preset/PresetDTO` 增加 `entries`；允许空 tools；修正摘要；更新目录计数；生成绑定 | `internal/agent/presets/*.json`、`engine.go`、`preset_catalog.go`、`config_service.go`、`frontend/bindings/` | 目录 7 个、可选 5 个；`chat` order 15、零工具、仅 compare；空 tools 通过校验；DTO 含 entries |
| 2 词表与文案 | 4.2 表格逐项改；同步当前文档 | `PresetPanel.vue`、`SettingsPresets.vue`、`Composer.vue`、`useComposerActionMode.ts`、`useSettingsDialog.ts`、`TasksView.vue`、`PluginsView.vue`、`taskPresentation.ts`、`attachments.ts`、`conversation.ts`、Go 错误、文档 | 精确用户文案无旧词；合法“模式”术语保留 |
| 3 输入区选择器 | 预设菜单常显；`+` 菜单分组；共用 catalog/availability；处理动作芯片与窄窗 | `Composer.vue`、`ComposerMenu.vue`、新 composables、`PresetPanel.vue` | 标准预设可见；执行中可查看但不可切换；不兼容动作芯片自动退出；对比下隐藏 |
| 4 入口与守卫 | `entries` 前后端准入；纯对话隐藏审批/完全访问；服务层守卫；会话配置门控；新建会话校验 | `Composer.vue`、`chat_service.go`、`project_service.go`、`goal.go`、`plan_service.go`、`compare_service.go`、装配层 | 服务层与并发测试通过；无工具预设不能签发完全访问；失败不写会话 |
| 5 复核 | 全量检查与真机走查 | — | 第 6 节 |

预计改动：Go 约 10 个文件，前端约 10 个文件，当前文档 5 份；无数据库迁移。

## 6. 验收

**静态检查**（工程契约 §9.1）

```
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
```

**文本与契约核对**

- 用户可见文案中的「工作模式」「运行模式」「目标模式」「对比模式」「计划模式」为 0 处；注释与历史文档不纳入用户文案检查。
- 可选预设按 order 为：标准、纯对话、创造、编排、极简；旧版预设不出现在新选择列表。
- `PresetDTO.entries` 与生成绑定一致；内置预设 entries 完整，旧版存储预设保持兼容。
- 能力摘要与工具集一致：`*` 显示「全部工具」，空工具显示「文字回答」，极简不声称支持目录检索。

**必补测试**

- `preset_catalog_test.go`：目录计数 6 → 7、可选计数 4 → 5、`chat` 顺序与 entries、空 tools 合法、其余内置预设仍显式声明 entries。
- `services/preset_io_test.go`：DTO 包含 entries；旧版自定义预设仍返回且不可选。
- 零工具 E2E：模型请求不带工具；技能/插件索引不注入；模型幻觉工具调用返回未知工具回执且不执行。
- 入口 E2E：纯对话创建 Goal、生成/细化 Plan 均在写记录前失败；compare 仍可执行；其余预设保持原组合。
- 完全访问：纯对话不显示入口，后端拒绝签发授权。
- 切换守卫：忙碌、活跃目标各状态、未结束计划、旧版/非法预设均拒绝且 `UpdatedAt` 不变。
- 并发门控：发送、建目标、建计划与切换预设交叉执行时，不出现检查后插入导致的快照漂移。
- 新建会话：`ChatService` 与 `ProjectService` 拒绝旧版和非法预设。
- 回滚：保留 `chat` 定义并设为不可选后，既有纯对话会话仍可解析和运行。
- 前端：`useComposerActionMode.test.ts`、`SettingsDialog.test.ts`、`Composer.test.ts`、`PresetPanel` 与窄窗交互测试。

**真机走查**（按工程契约 §8.7，以目标环境行为为准）

1. 新会话：输入区显示「能力预设 · 标准」，打开菜单可看到全部 5 个可选预设及说明。
2. 切到「纯对话」：设置页与输入区名称一致；闲聊正常回答；请求不带工具，技能/插件索引不出现。
3. 纯对话下「设定目标」「制定计划」禁用且原因可读；切回标准后恢复。
4. 纯对话下审批与完全访问入口隐藏；直接调用完全访问 API 被拒绝。
5. 有活跃目标或未结束计划时，选择器可打开查看，但项目不可选并显示原因；设置页按钮同步禁用；服务层直接调用也拒绝。
6. 旧会话（`plan / auto`）：输入区显示「只读分析（旧版）」「自动（旧版）」，不会出现在新选择列表。
7. 已选择计划/目标动作芯片但未提交时，切到纯对话会自动退出该入口并提示；对比模式隐藏预设选择器。
8. 「+」菜单显示「本轮材料 / 任务入口 / 工作区」分组；目标芯片显示「目标」，退出按钮为「退出目标」。
9. 窄窗、暗色主题、右侧工作区展开三种状态下，预设选择器不挤压发送按钮，原因文案可读。
10. 回滚演练：既有纯对话会话在保留隐藏 `chat` 定义的版本中继续运行。

## 7. 风险与待确认

**决策记录（2026-12-22，已确认）**

1. 界面统一使用「能力预设」，代码标识继续使用 Preset。
2. 新增「纯对话」，稳定 ID 为 `chat`。
3. 输入区常显能力预设选择器；多模型对比下隐藏。
4. 阶段 1 加入 `entries`，由前后端共用。
5. 增加按会话隔离的配置门控。
6. 回滚保留 `chat` 定义并设为不可选。
7. 本轮实施阶段 1–5；能力技能化阶段 7–8 单独立项。

**实施结果（2026-12-22）**

- 阶段 1–5 已完成：新增纯对话预设与 `entries` 契约、统一能力预设文案、输入区常显选择器、任务入口准入、切换守卫和会话配置门控均已落地。
- 零工具路径使用内部占位工具节点保留 ADK 的未知工具回执，并在模型绑定与请求两层移除占位工具；真实模型请求仍为空工具集。实现见 `internal/agent/tool_free_graph.go`。
- 已补充目录与 DTO、零工具回执、目标/计划入口、切换守卫、新建会话、完全访问和并发门控测试。
- 验证通过：`go build ./...`、`go vet ./...`、`go test ./...`、`pnpm --dir frontend build`、`pnpm --dir frontend test`。

**风险**

- 空 tools 是首个可选无工具预设：必须同时覆盖工具绑定、提示词索引、未知工具回执和完全访问拒绝。
- `entries` 是新的前后端契约：必须生成绑定并保持旧版存储预设的 nil 兼容语义。
- 纯对话仍保留项目指令与记忆上下文；若产品期望“完全隔离本地上下文”，需另设上下文策略，不能只靠空 tools。
- 标准与编排使用 `*`，能力摘要只能稳定显示「全部工具」，不能声称已枚举动态插件或 MCP 工具。
- `chat` ID 会持久化：回滚不能删除定义，也不能自动扩大到标准预设。
- 会话配置门控涉及 Engine、Goal、Plan、Chat 的装配与并发测试，是阶段 4 的主要风险点。


## 8. 补充：能力技能化（capability-as-skill）

依据“其他平台的能力 / 计划是写成 skill 的”这一反馈补充。结论：**方向可以借，但只能借“认知层与声明结构”，权限边界仍归 Go。**

### 8.1 walle 现状：skill 只能影响「怎么说」，不能定义「能做什么」

- `internal/skills`：SKILL.md（YAML frontmatter + Markdown），三级作用域 builtin / user / project，同名高作用域覆盖。frontmatter 只有 name、description、triggers，正文由 `load_skill` 按需读取；系统提示里只注入一行索引（`engine.go:1114`）。
- `Preset.Skills []string` 已出现在结构体和 6 个 JSON 里，但全为 `[]`，`buildInstruction` 从不读取；是预留字段，不是已有能力。
- 能力边界在 preset JSON（工具白名单、`permissionMode`），计划另在 `plan.ReadOnlyWhitelist` 收窄，目标另由 `goal_admission.go` 做快照校验。
- 计划、目标、比较的提示词目前是 Go 常量或写死字符串（`plan.StructuredOutputInstruction` 在 `engine.go:969` 追加；`criterionOutputInstruction` 在 `goal_criteria.go` 追加）。

### 8.2 目标模型：边界层与认知层拆开

| 层 | 归谁 | 内容 | 能否由 skill 定义 |
| --- | --- | --- | --- |
| 边界层 | Go | 工具白名单、审批模式、计划只读集、目标快照、预算、entries | 否；只允许内置 capability 声明，用户 skill 不能放权 |
| 认知层 | skill | 何时建工作项、怎么写计划、PTC 怎么编排、插件开发流程 | 是，全部走 SKILL.md 正文 |

规则：**skill 描述能力，Go 执行边界。** skill 正文写错，最坏是模型做法跑偏；不能因为写了 skill 就多出工具或绕过审批。

### 8.3 改法

**（1）SKILL.md frontmatter 增加可选 `capability` 块**

```yaml
---
name: ptc
description: 用程序编排多个工具调用，处理复杂流程
capability:
  schemaVersion: 1
  id: ptc
  displayName: 编排
  icon: layers
  order: 30
  selectable: true
  tools: ["*"]
  permissionMode: balanced
  entries: [plan, goal, compare]
  skills: []
---
# 正文 = 现 systemPrompt
```

约束：

- `capability` **只有 builtin 作用域可声明**。用户级 / 项目级 SKILL.md 带此块时按普通 skill 处理；解析器必须先按 scope 丢弃该块，再做 typed 校验，避免用户文件中的畸形 capability 阻塞应用启动。
- 能力目录必须从**内嵌 builtin 层独立读取**，不能从当前 `Registry.byName` 收集：同名项目技能会覆盖 builtin，导致 capability 预设消失或边界被替换。
- 阶段 7 不允许项目/用户技能覆盖 capability 正文。预设声明保持确定性与安全；普通绑定技能（如 `plugin-dev`）仍按现有三级作用域加载。
- capability skill 属于内部资产：`loadEmbedded` 跳过带 `capability` 的内置文件，改由 capability loader 单独读取；它不进入 `Registry.Index`、技能管理页、斜杠菜单或 `load_skill` 列表，避免与普通技能混在一起。
- id 继续沿用 `standard / creator / ptc / minimal / chat / plan / auto`；会话、任务、计划、目标快照中的 PresetID 不需要迁移。
- `displayName` 是界面显示名，`name` 是技能名，`id` 是稳定预设 ID，三者不得混用。
- `entries` 语义沿用 §4.1；阶段 1 已加入 DTO，因此阶段 8 不再产生新的前端契约变更。
- `skills` 是随预设预载的普通技能名列表；缺省为空。旧版存储预设继续忽略该字段，避免历史数据行为突变。

**（2）Preset 变成 capability skill 的投影**

新增 builtin capability loader，读取内嵌 SKILL.md 并映射为 `[]Preset`：

- `SchemaVersion` 来自 `capability.schemaVersion`，`Builtin=true`，`SystemPrompt` 取正文，`Name` 取 `displayName`，其余字段按 manifest 映射。
- `validatePresetManifest` 保留为映射后的最后一道校验，并新增 capability 专有校验：ID 唯一、order 合法、entries 枚举合法、内置预设必须显式声明 entries、tools 模式语法合法、permissionMode 必填。
- `ConfigService.ListPresets` 继续返回稳定 DTO；阶段 1 已增加 entries，阶段 7 不需要再改绑定。
- 删除 `internal/agent/presets/*.json` 前必须先完成 capability loader 与黄金快照测试；回滚时同时恢复 JSON 与 loader。

**（3）`preset.Skills` 变成「随预设预载的技能」**

- `creator` 绑定 `plugin-dev`，`ptc` 如新增 `ptc-usage` 则一并绑定；正文在首轮直接内联，不必等模型调用 `load_skill`。
- 绑定技能按当前 Registry 的作用域规则解析；若被停用或缺失，Run 启动时返回明确错误，不静默退化为空提示。
- 已预载技能从可用技能索引中移除，避免同一正文重复注入；未绑定技能仍走索引按需加载。
- 只对内置预设启用 `Skills` 预载；旧版自定义预设的 `SkillsJSON` 暂不改变行为。

**（4）能力摘要由工具声明推导**

- 空 tools →「文字回答」。
- `*` →「全部工具」，不枚举动态插件或 MCP。
- 显式工具与后缀通配按固定类别映射：`file_read`→读取文件，`file_write`→写入文件，`dir_list/grep`→目录/搜索，`shell_exec`→命令，`web_fetch`→联网，`run_program`→工具编排，插件元工具→插件开发。
- 无法归类的显式工具统一显示「扩展能力」，不得声称具备未声明能力。
- JSON 中的手写 `capabilities` 可删；旧版存储预设仍保留「旧版」摘要。

**（5）计划与目标提示词**

- `plan.StructuredOutputInstruction`、`criterionOutputInstruction` 迁为内置隐藏 skill（如 `plan-authoring`、`goal-criteria`），由引擎按稳定名字读取。
- 这类协议提示词属于内部资产：使用 `internal: true` 标记，`loadEmbedded` 从普通技能索引与管理列表中排除；builtin-only、不可被项目/用户覆盖，Go 继续保留 JSON 解码与结构校验。
- 计划工具集仍由 `plan.ReadOnlyWhitelist` 收窄，目标快照仍由 `goal_admission.go` 校验，都不因 skill 而放宽。
- “制定计划”“设定目标”仍是任务入口：skill 管策略与写法，入口管本轮发起的交付流程。

### 8.4 分阶段

| 阶段 | 内容 | 主要文件 | 验收 |
| --- | --- | --- | --- |
| 6 | 让 `preset.Skills` 生效：creator 绑 plugin-dev；`buildInstruction` 内联绑定正文并去重索引 | `engine.go`、`presets/creator.json`、技能索引测试 | 所绑正文出现在 system prompt；停用/缺失报明确错误；普通预设行为不变 |
| 7 | 预设迁成 capability skill：新增 builtin capability loader 与隐藏技能；JSON → SKILL.md；删除 `presets/*.json` | `internal/skills/builtin/*/SKILL.md`、`skills.go`、`preset_catalog.go`、`skills_test.go` | `go test ./internal/agent ./internal/services ./internal/skills` 全绿；ID/order/displayName/tools/permission/entries/skills 与迁移前一致；摘要按 §8.3 修正 |
| 8 | 计划/目标协议提示词迁隐藏 skill；能力摘要统一推导；确认 entries 全部由 capability 声明驱动 | `internal/plan/config.go`、`goal_criteria.go`、`engine.go`、`Composer.vue` | 计划/目标测试全绿；纯对话禁用原因来自 entries；技能索引不含内部 capability/协议 skill |

阶段 6 可与阶段 1 并行；阶段 7、8 建议在 1–5 验收通过后单独立项，避免一次改动同时动文案、入口、绑定与目录结构。

### 8.5 风险与边界

- capability loader 必须读内嵌层，不能读被项目技能覆盖后的 `byName`；这是阶段 7 最容易遗漏的安全点。
- 用户/项目 skill 的 capability 块必须在 typed 校验前忽略；内置 capability 缺字段、重复 ID、非法 entries 必须使启动失败。
- 内部 capability 与协议 skill 不进入普通技能列表，否则用户会看到“标准/编排/计划输出协议”等内部资产，并可能通过停用破坏预设。
- 绑定技能停用策略必须明确：推荐 fail closed 并给出可操作错误，不静默丢失插件开发或 PTC 规范。
- 阶段 7 无运行时数据迁移，但 diff 较大；回滚必须同时恢复 JSON 与 loader，并保留 `chat` 定义。
- 迁移后 `Preset.Builtin` 表示“来自内置 capability skill”；检查 `preset_catalog_test.go` 与 `services/preset_io_test.go` 的相关断言。
