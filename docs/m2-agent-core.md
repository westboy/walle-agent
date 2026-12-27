# walle M2 · Agent 内核 —— 详细设计与任务拆解

> 所属里程碑：M2（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标：**"读取目录并总结代码结构"类任务端到端完成；危险命令被 Hook 拦截；跨会话记忆生效**
> 原始设计 v1.0（2026-11-26）。2026-12-14 对照 `daee62d` 更新计划与审批入口。M2 初期接口示例保留原阶段范围，实际接口见[服务概览](architecture-design.md#62-service-api-概览)。

---

## 1. 范围

### 1.1 本阶段交付

- Eino ADK 接入：M1 的裸 `ChatModel.Stream` 替换为 `adk.ChatModelAgent` + `Runner`，获得 ReAct 循环、多轮工具调用、中断恢复
- 工具框架：统一注册表 + 风险分级 + 白名单解析（供预设使用）
- 内置工具：只读（`file_read`/`dir_list`/`grep`/`web_fetch`）+ 写入（`file_write`/`shell_exec`）
- 预设内部保留 `strict`、`balanced`、`auto`。输入区可选择「需批准」「自动执行」和「完全访问」，符合条件的 Windows 会话级授权见[完全访问权限](full-access-design.md)。
- Hooks 执行器：PreToolUse 可拦截
- Skills：`SKILL.md` 加载、`load_skill` 工具、斜杠命令
- `AGENTS.md` 项目记忆注入 + 计划模式预设
- 跨会话记忆：`save_memory`/`recall_memory` 工具 + 系统提示注入索引 + 设置页管理
- 前端：工具卡片、审批弹层、思考区块、Skills 管理、记忆管理

### 1.2 明确不做

- MCP（M4）、脚本插件与创造模式（M4）、PTC（M4）、Goal/子智能体/调度（M3）、RAG（M5）
- 消息分支 UI（数据结构已预留）

### 1.3 关键设计决策

**D1 工具以 Eino 原生 tool 形态接入。** 用 `eino/components/tool` 的 `utils.InferTool` 从 Go 结构体自动生成 JSON Schema，工具直接进 ADK 的 `ToolsConfig`，不造第二套抽象。

**D2 审批用"阻塞等决策"而非 ADK Interrupt。** 高风险工具被调用时，包装器向总线发 `interrupt` 事件，然后阻塞等待前端决策（允许一次/总是允许/拒绝）。理由：ADK 的 Interrupt 需要改 agent 图结构且 checkpoint 恢复路径深，M2 用阻塞通道获得同等交互且实现简单、可测试。取消 Run 时所有等待中的审批自动判"拒绝"。

**D3 Hooks 在工具执行前后运行，可拦截。** `PreToolUse` 非零退出码 → 工具不执行，结果以"被 Hook 拦截"回填给模型。

**D4 模式即预设的落地。** 内置运行模式由 `internal/agent/presets/*.json` 声明并嵌入程序；会话只保存稳定预设 ID。M2 迁移 0002 的 `presets` 表仅保留为旧版自定义预设兼容层，不再种子化内置模式。

**D5 Skills 索引注入、全文按需加载。** 系统提示只含技能名+描述；模型调 `load_skill` 取全文。`AGENTS.md` 与记忆索引同理。

**D6 workspace 限定。** 会话绑定 workspace 路径（M1 的 `conversations.workspace_path` 列 M2 迁移加）；文件/Shell 工具默认限定其内。

---

## 2. 子任务拆解

| # | 子任务 | 产出物 | 依赖 | 验收标准 |
|---|---|---|---|---|
| **T1** | M2 设计文档 | 本文档 | — | 评审通过 |
| **T2** | 工具框架 | `tools/registry.go`（注册/白名单/风险分级）、`tools/approval.go`（审批管理器） | M1 | 单测：白名单解析、riskLevel 路由、审批超时/取消路径 |
| **T3** | 只读工具 | `tools/builtin/file_read.go`、`dir_list.go`、`grep.go`、`web_fetch.go` | T2 | 单测：读取/列目录/搜索/截断；workspace 外路径拒绝 |
| **T4** | 写工具 | `tools/builtin/file_write.go`、`shell_exec.go` | T2/T3 | shell 默认 cwd=workspace；超时强杀；输出限长 |
| **T5** | ADK 接入 | `agent/runtime.go`（Runner + 事件翻译扩展） | T2–T4 | 单测（fake 工具模型）：多轮 tool_call→result→delta→done 事件序列正确 |
| **T6** | 审批流 | AgentService.ResolveApproval、前端审批弹层 | T5 | E2E：高风险工具触发 interrupt→前端允许→继续执行；拒绝→模型收到拦截结果 |
| **T7** | Hooks | `hooks/` 包 + HookService + 配置加载 | T5 | E2E：PreToolUse 非零退出拦截 shell 命令 |
| **T8** | Skills | `skills/` 包 + `load_skill` 工具 + SkillService + 前端管理页 + 斜杠命令 | T5 | 自写 SKILL.md 被模型自动调用；`/skill` 手动触发 |
| **T9** | 预设与 AGENTS.md | 迁移 0002（presets 兼容表/workspace_path）、内嵌运行模式清单、系统提示组装 | T5 | 计划模式预设只有只读工具；AGENTS.md 内容出现在系统提示 |
| **T10** | 记忆模块 | `memory/` 包 + `save_memory`/`recall_memory` 工具 + MemoryService + 设置页 | T9 | "记住我喜欢简洁回答"在后续会话生效；可删除 |
| **T11** | 前端过程可视化 | 工具卡片、审批弹层、思考区块、Skills/记忆管理页 | T6/T8/T10 | 过程可视、审批可操作 |
| **T12** | E2E 验收 | 验收清单 | 全部 | 第 4 章清单通过 |

工作量粗估（1 人）：T2(1d) T3(1d) T4(1d) T5(2d) T6(1.5d) T7(1d) T8(1.5d) T9(1d) T10(1.5d) T11(2d) T12(1d) ≈ **15 人日**。

---

## 3. 详细设计

### 3.1 工具框架（T2）

```go
package tools

type RiskLevel string
const (
    RiskLow    RiskLevel = "low"
    RiskMedium RiskLevel = "medium"
    RiskHigh   RiskLevel = "high"
)

type ToolEntry struct {
    Name        string
    Description string
    Risk        RiskLevel
    Tool        tool.InvokableTool  // eino 原生
}

type Registry struct {
    entries map[string]ToolEntry
}

// Resolve 按预设白名单生成 ADK 工具集；白名单支持 "mcp__*" 通配（M4）
func (r *Registry) Resolve(whitelist []string) ([]tool.BaseTool, error)
```

审批管理器：

```go
type ApprovalManager struct {
    bus     *eventbus.Bus
    pending map[string]chan ApprovalDecision // toolCallId → 决策通道
}
type ApprovalDecision struct {
    Allow      bool
    Remember   bool // 本会话总是允许
}

// Request 发 interrupt 事件并阻塞等待；ctx 取消自动判拒绝
func (m *ApprovalManager) Request(ctx context.Context, req ApprovalRequest) (ApprovalDecision, error)
func (m *ApprovalManager) Resolve(toolCallID string, d ApprovalDecision) error // 前端审批经 ChatService.ResolveApproval 提交
```

工具包装链（每次调用）按 `PreToolUse Hook → 权限判定与审批 → 执行 → PostToolUse Hook` 执行。高风险工具始终经过审批管理器。`auto` 仅放行中低风险工具。用户显式选择「本会话总是允许」时，审批管理器才记录该工具在当前来源范围内的授权。

### 3.2 内置工具（T3/T4）

| 工具 | 风险 | 要点 |
|---|---|---|
| `file_read` | low | 支持 offset/limit；单文件最多读取 2 MiB，输出按 UTF-8 安全截断；workspace 外拒绝 |
| `dir_list` | low | 树形/平铺可选，默认深度 2，忽略 .git/node_modules；读取失败显式返回，不静默展示不完整目录 |
| `grep` | low | 基于正则的文件内容搜索，返回 `文件:行号:内容`，限 100 条；目录遍历和直接单文件均跳过超过 1 MiB 的文件 |
| `web_fetch` | medium | GET 抓取网页正文（提取 `<article>`/`<main>` 或全文去标签），限 100KB |
| `file_write` | high | 新建、覆盖、追加或局部替换，自动创建父目录。普通工作区及完全访问主根使用非空 `oldText` 定位原文，CRLF/LF 等价匹配后必须唯一，`content` 指定替换片段，与追加互斥；宿主外部文本文件也支持 `oldText`，但写前额外复核版本。`oldText:null` 明确拒绝。未修改区域保留原始字节，替换片段采用命中区域多数换行风格，平票取首个。新文件使用 `O_EXCL`；大文件、二进制或受保护类型使用流式指纹复核版本。写冲突只阻塞受影响目标并由模型读回后局部重放，未知副作用仍停止。多次写入沿用[首次快照](workspace-design.md#341-写入差异的来源与边界)。 |
| `shell_exec` | high | 用于构建、测试和检查。默认超时 60 秒，合并输出上限 64 KiB。非零退出和启动失败作为已知工具结果交回模型，不单独中断 Run；同键后续成功自动结算。超时作为 `unknown` 审计事实返回模型，不单独阻塞完成但不自动结算。若改写本轮已登记的文件，收尾时核对写入哈希，发现冲突时按操作级写冲突恢复，保留历史差异并阻止未经确认的撤销。 |

参数 schema 全部用 `utils.InferTool` 从结构体推断。

### 3.3 ADK 运行时（T5）

```go
// internal/agent/engine.go，省略模型配置和守卫装配
runner := adk.NewRunner(bgCtx, adk.RunnerConfig{Agent: agent, EnableStreaming: true})
streamResult := stream.consume(runner.Run(runCtx, msgs, diagnostics.callbacks()...))
```

[工具装配](../internal/agent/run_tools.go)只向 Eino 提供当前执行允许的工具。[引擎](../internal/agent/engine.go)通过 `ToolsNodeConfig.UnknownToolsHandler` 将未知调用关联到原请求，返回固定的“未执行”反馈供模型修正。处理器只对注册元数据做安全分类，不猜测替代工具，不重新派发整个批次。未注册工具保持 `invalid_request`；已注册但被工作区、预设或权限过滤的工具记录 `unavailable`，并以 `workspace_unbound` 或 `capability_unavailable` 阻止自动续作。其余工具仍按原顺序通过守卫、审批和操作登记。ADK 在工具批次仍有未收尾调用时返回内部错误，记录为 `tool_batch_failed` 并保留底层错误链，不自动续作；操作证据登记或保存失败优先记录为 `operation_evidence`，保留底层错误链且不自动续作；计量持久化失败单独记录为 `usage_persistence`。已取消的执行不继续请求模型，反复请求未知工具仍受现有迭代和预算约束。

事件翻译映射（M1 的翻译层扩展）：

| ADK 事件 | StreamEvent |
|---|---|
| `Message.Content` 增量 | `delta` |
| `Message.ReasoningContent` | `thinking` |
| 已知工具请求 | `tool_call`，兼容事件标记为 running，是否真正执行以守卫记录为准 |
| 未提供的工具 | 兼容事件使用 `unknown_tool` 占位，附固定的未执行提示结束调用，不输出未知名称及参数 |
| 工具返回 | `tool_result`{status, durationMs} |
| 审批请求 | `interrupt` |
| `ResponseMeta.Usage` | `usage` |

当前助手消息保存 `text`、`thinking` 和 `error` 片段。工具事件供实时卡片使用，已记录的诊断轨迹可按 Run 查阅。

[对话执行过程展示](conversation-progress-design.md) 在一次 Run 的助手消息中按顺序保存可见正文与脱敏工具批次。运行中使用兼容新增事件更新同批调用，重新打开会话时按已提交顺序读取，关闭诊断轨迹时也能恢复。缺少可靠结果的调用显示「结果未知」，不可逆且需要人工确认的调用显示「需确认」。缺少批次位置的旧消息保留原正文，已有的工具记录可单独查看。

### 3.4 Hooks（T7）

- [加载器](../internal/hooks/hooks.go)依次读取数据目录和全局工作区 `.agent` 下的 `hooks.json`，顶层对象的 `hooks` 数组包含 `event`、`matcher`、`command` 与 `timeoutMs`。
- 当前工具调用链接入 `PreToolUse` 与 `PostToolUse`。事件上下文由 stdin 传入，前置 Hook 非零退出会阻断工具执行。默认超时 5 秒，上限 30 秒。
- 项目级扩展没有首次信任确认入口，选中其他会话目录不会自动加载该目录的 Hook。见[扩展加载边界](workspace-design.md#33-项目级扩展的过渡策略)。

### 3.5 Skills（T8）

- 目录包括全局工作区 `.agent/skills/`、数据目录 `skills/` 和[内置技能](../internal/skills/builtin/)。现有内置技能为 `code-structure`、`document-authoring`、`plugin-dev` 和 `walle-dev-skill`。
- 格式：YAML frontmatter（`name`/`description`/`triggers`）+ Markdown
- 启动时扫描，`SkillService` 提供重新加载接口。设置页可查看和启停技能，系统提示包含技能名和描述索引。
- `load_skill` 按名返回技能全文。
- 输入 `/` 时，`Composer` 通过 `SkillService.ListSkills` 获取启用的技能。选中后输入框填入 `/技能名`，用户可继续补充正文。

### 3.6 预设与 AGENTS.md（T9）

[迁移 0002](../internal/storage/migrations/0002_presets.sql) 创建兼容预设表和会话预设、目录字段。[迁移 0016](../internal/storage/migrations/0016_workspace_projects.sql) 补充项目与目录模式。

内置运行模式清单：standard（全工具+balanced）、plan（只读工具+strict，旧版兼容）、creator（M4）、ptc（程序化编排）、minimal（shell+file+strict）、auto（旧版兼容）。清单经 `go:embed` 随程序发布，启动时校验 schemaVersion、稳定 ID、权限档与工具；普通预设不再承载迭代上限，数据库不再保存内置定义。

系统提示组装顺序：预设 system_prompt → AGENTS.md（workspace）→ Skills 索引 → 记忆索引 → 工作目录信息。

输入区的「计划」是一次性发起动作。只读 `plan` 预设限定 `file_read`、`dir_list` 和 `grep`，计划版本、基线与实施确认由 `PlanService` 与 `plan` 领域包管理。

#### 3.6.1 计划确认与实施

> Phase 2 已接入只读计划生成、细化、确认和实施认领。目录与审阅入口见[工作区设计](workspace-design.md)，验证范围见[联合验收](phase2-implementation-plan.md#6-联合验收与发布)。

1. **生成计划。** 原会话已有有效工作目录后，用户为下一条消息显式选择「计划」，复用 `plan` 预设启动独立的只读计划 Run。首版每个会话最多有一条未结束的计划链，中断后仍待用户处理的计划也计入。计划正文列出拟改范围、实施步骤和验证方式。持久化计划 ID、会话与所属项目，以及每个不可变版本的正文、工作区基线和实施配置快照。
2. **等待确认。** 计划版本将必须由用户回答的内容存入 `questions`，可选建议存入 `suggestions`。缺省数组按空处理，空白项忽略，旧版本的非空问题一律按必答处理。存在必答项时持久状态仍为 `awaiting`，页头与卡片显示「待补充」，用户只能补充、继续细化或取消。输入区把答案和当前版本一并交给只读细化。新版本可以保留未解决的问题。只有没有必答问题的当前版本才提供「确认并实施」。可选建议不阻止确认。版本过期则要求刷新，旧版本只供审阅。
3. **确认与认领。** 服务端在预留与实施前均调用 `StructuredPlan.CheckImplementation`。未回答的版本不创建实施 Run，不派发模型调用，保留继续细化入口。用户提交计划 ID 和当前版本。已确认版本的重复提交只返回原实施 Run。新的确认先校验会话和项目归属、有效目录、实施配置与工作区基线，再由存储层在同一事务中核对当前版本和待确认状态，记录批准快照，并为该版本创建带唯一 Run ID 的「已确认待启动」记录。确认事务提交后立即发布携带新修订的 `plan_changed`，不必等待工作者认领。认领事务把 Run 更新为「实施中」、建立初始消息，并在同一事务递增计划修订；提交后再发布 `plan_changed`。界面在认领完成前持续显示「待启动」，不把确认响应当作实施资格。
4. **执行与取消。** 数据目录的执行者按该 Run ID 读取待启动记录，启动前再次复核工作区基线、实施配置和当前授权。复核失败时，将原 Run 持久标记为失败并记录「实施未启动」及原因，用户可更新计划后再确认。只有把对应 Run 从「已确认待启动」成功更新为「实施中」的工作者，才可通过现有 Engine/ADK 发出模型请求或调用工具。取消先于确认生效时，计划进入取消状态。取消先于工作者认领生效时，已预留的 Run 进入取消状态。条件更新未命中时回读现有状态。存储操作报错时停止启动并返回可判定的原因。已进入实施的 Run 沿用现有 Run 取消入口。 [数据目录执行归属](architecture-design.md#421-数据目录执行归属)
5. **恢复与结果。** 关闭运行轨迹或漏收事件时，界面仍从持久业务记录恢复待确认版本和原 Run 的状态。已确认且 Run 仍待启动时，可见页面每秒回查一次，页面隐藏时暂停；事件只触发刷新，迟到或乱序回包按会话、计划和修订丢弃。重启前正在生成、细化、已确认待启动或实施中的记录，分别转为对应的中断状态并保留原 Run、快照和已有结果。用户点击「重新规划并继续」后，基于最新工作区和已有结果以只读 Run 生成新版本。只有确认该新版本才认领新的实施 Run。原会话可打开来源 Run 的验证结果、产物版本或相关当前文件。Git 实时差异按右侧工作区规则标注。

**实施配置快照。** 记录计划卡展示的实施模型引用、解析后的模型和目标端点标识、预设、工具身份与权限、审批档位及有效工作目录。快照保存非秘密配置。实施固定使用已确认的模型和端点。模型或端点不可用时记录失败原因，更换模型或配置后由用户确认新版本。每次工具调用继续检查当前授权，禁用与撤权约束后续调用。

**版本对比。** 选择 vN 时可展开与 vN−1 的差异，包括目标、依赖、拟改路径、重命名、步骤顺序、验证动作与预期、必答问题和可选建议。对比内容来自两个不可变版本。配置和 Git 实时变更分别审阅，不能据此推断旧版仍可实施。

**实施与验证分开。** `done` 表示实施 Run 正常结束。卡片按会话和实施 Run 读取 `GetRunDetail`，核对计划 ID 和版本，切换版本时丢弃旧回包。按验证项 ID 取该项最后一条记录，缺失按未执行处理。汇总优先展示验证失败、待核验、已取消、待验证，仅在所有验证项均有通过记录时显示「已完成并验证」。读取失败可重新查询，不能把失败当成通过。

**工作区基线。** 保存计划所依赖及拟改动的路径基线。Git 工作区记录当前分支和 `HEAD`，并记录相关路径的暂存内容指纹、工作树文件内容指纹和未跟踪状态。非 Git 工作区记录相关路径是否存在及其内容指纹。确认时及实际启动前复核基线，相关内容变化时展示差异并要求新版本重新确认。用户和外部程序可以继续编辑工作区，这些编辑可能使基线过期。Git 索引、未跟踪文件和 blob 指纹按相关路径批量采集，整次基线复核共享统一截止时间；超时返回可判定的临时检查失败，不改变暂存区、工作树、未跟踪、重命名和符号链接的既有语义。

**实施边界。** 计划中的拟改范围供用户审阅。执行依据已确认工作目录、有效工具权限及现有审批和 Hook 规则。发现任务范围需要变化时，停止推进相关改动，修订计划并重新确认。确认只接受用户在计划卡发出的显式操作。

**只读边界。** 生成、细化及中断后的重新规划仅授予本 Run 调用链中可核实的只读能力。工作区校验、白名单、审批和 Hook 守卫覆盖间接调用，包括可执行 Hook、脚本插件和 PTC。配置要求执行的 Hook 若无法在只读边界内运行，应阻断并说明原因。

[PlanService](../internal/services/plan_service.go) 用会话 ID 生成和查询计划列表。细化、确认、取消使用计划 ID 与预期版本。`GetPlan` 按计划 ID 查询，`GetActivePlan` 按会话查询，`CancelRun` 按执行 ID 取消。界面收到 `plan_changed` 后按持久状态重新查询。确认与启动前复核分别记录工作区、基线、配置和总耗时；确认事务、认领事务与 Engine 启动记录安全阶段耗时，不包含宿主路径、文件内容或工具参数。

计划确认记录用户在实施前批准的方案版本。[Goal](m3-autonomy.md) 的验收用于核对执行结果。[M7](m7-work-items.md) 的工作项按会话任务维护，保留各次 Run 的来源与修订。

[M7 会话任务与单 Run 推进](m7-work-items.md) 按会话持久化清单与完成证据。普通聊天的一次用户指令对应一个 Run，`MaxIterations` 退出预设并由引擎内部统一设置安全上限。触及上限、连续三批工具调用及结果完全相同时保留检查点并暂停。模型提前给出阶段回答但清单仍有待办时，只有本段产生可核实进展且无阻塞，才在同一 Run 内进入下一段；手动继续或补充指令创建新 Run。计划仍需确认新版本，重启不会自动重放操作。

### 3.7 记忆（T10）

- `memory/` 包：CRUD + 索引摘要生成（存库时用规则截取，不调模型——M2 从简）
- 工具：`save_memory{category, content}`（走审批：balanced 模式下 medium 风险，首次审批）、`recall_memory{query}`（low）
- 注入：系统提示加"个人记忆索引"段（category+summary 列表）
- 前端在设置页列出记忆，支持按条目停用、启用和删除。

---

## 4. E2E 验收清单（T12）

> 2026-11-26 的完成记录针对 M2 基础能力。带测试引用的行为由自动化覆盖，真实端点及后续 Phase 2 验收范围另列。

**Agent 链路**

- [x] 对话中问"这个项目是什么技术栈"→ Agent 自动 `dir_list` + `file_read` 后给出总结（`TestADKToolCallSequence` + 内置 code-structure 技能；真实端点表现见下方待确认项）
- [x] 工具卡片实时显示 pending→running→done 与耗时，可展开参数/结果（T11 前端）
- [x] 生成中可取消，已产出内容保留（`TestE2EChatFlow` cancel 路径）

**审批与权限**

- [x] balanced 模式：`shell_exec` 触发审批弹层，允许后执行、拒绝后模型收到"被用户拒绝"（`TestApprovalAllowFlow` / `TestApprovalDenyFlow`）
- [x] "本会话总是允许"后同类工具不再询问（`TestApprovalRememberFlow`）
- [x] strict 和 balanced 对中高风险工具走审批链，auto 对中低风险放行，高风险继续走审批链（`TestNeedsApproval`）
- [x] 计划模式预设：写工具不在工具集（`TestPresetWhitelist`）

**Hooks**

- [x] 项目级 `PreToolUse` 配置 `rm -rf` 匹配规则并返回非零 → 命令被拦截，事件流显示拦截原因（`TestHooksBlockE2E`）

**Skills**

- [x] workspace `.agent/skills/db-migration/SKILL.md` 写"数据库迁移规范"→ 问相关问题时模型自动 load_skill 并遵循（`skills` 包作用域覆盖测试 + `TestInstructionIncludesSkillIndex`；真实模型自主调用行为待人工确认）
- [x] Composer 输入 `/db-migration` 手动触发（T8 前端斜杠命令）

**记忆**

- [x] "记住我在用 StepFun 的 API"→ 新会话问"我的 API 供应商是谁"能答出（`TestMemorySaveE2E`：保存→审批→落库→新会话提示含记忆）
- [x] 设置页删除该记忆后答不出（MemoryService.DeleteMemory + 前端管理面板）

**待用户在真实端点人工确认**：多轮工具调用的自主性表现、strict/auto 档位切换、Skill 自动触发准确率、记忆召回的对话级效果。

**Phase 2 计划确认与实施复验清单**

2026-12-14 新增的必答问题、版本对比和验证状态回查见[验收记录](goal-plan-acceptance.md)。

已完成的自动化与 Windows 场景见[第 6 节记录](phase2-implementation-plan.md#6-联合验收与发布)。以下复合场景保留逐项复验要求。

- [ ] 在原会话显式选择「计划」后，以独立 Run 生成列明拟改范围的待确认版本。验证初次生成、细化及中断后重新规划的执行链均未写入项目文件，覆盖可执行 Hook、插件及 PTC 的间接调用。
- [ ] 待确认时输入反馈，核对请求携带 `PlanID` 和版本并触发只读细化。细化期间或方案被取消后确认旧版会失败。保持一条未结束的计划链，原会话在计划结束或显式取消后恢复普通发送。
- [ ] 对同一版本重复或并发确认只得到一个实施 Run。模拟确认事务失败、取消先于工作者认领、认领失败，核对相应记录、状态和错误。每个失败请求均未触发额外的模型或工具调用。
- [ ] 同目录下变更 Git 分支、暂存内容或计划相关的工作树文件，分别验证确认前和实际启动前均会阻止旧版实施。已预留 Run 在启动复核失败时留下失败终态与原因，重复确认返回原 Run。覆盖非 Git 工作区中的相关文件增删和内容变化。自行编辑期间，计划 Run 仍只读。
- [ ] 目录失效、旧会话默认根变化或实施配置漂移时展示区别。核对固定模型和端点。同名工具换版或撤权后，旧快照不能恢复原权限，变更配置后需新版本确认。
- [ ] 同一数据目录中，只有取得执行权的进程启动已认领的实施 Run。诊断轨迹缺失或漏收更新时，重新打开仍显示持久状态。分别在已确认待启动及实施中重启，核对原 Run、快照和已有结果均保留，恢复和重复确认均不会新增 Run。
- [ ] 对中断版本点击「重新规划并继续」，只读生成基于最新工作区和已有结果的新待确认版本。确认新版本后才新增一个实施 Run。
- [ ] Git 项目可从原回复打开当前逐文件 diff，并标明实时来源。非 Git 目录可打开当前文件和产物版本。两种目录均可按 Run 查询当次验证结果。

---

## 5. 风险与注意点

| 风险 | 对策 |
|---|---|
| ADK API 与文档差异 | T5 先用最小 demo 跑通 Query 迭代再写翻译层；ADK 版本锁定 go.mod |
| 审批阻塞导致 goroutine 泄漏 | 每个 pending 审批绑定 Run ctx；Run 取消时广播 deny；单测覆盖 |
| 工具输出撑爆上下文 | 所有工具输出统一限长 + 截断提示（offset 续读） |
| Windows shell 语义 | `shell_exec` 走 `cmd /c`（Windows）/`sh -c`（其他），路径统一 workspace 相对 |
| Skills 索引膨胀 | 索引只含 name+description（<200 字），全文按需 |
| Hooks 被恶意仓库利用 | 项目级 Hook 首次运行需用户确认；超时强杀 |
