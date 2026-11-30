# walle M2 · Agent 内核 —— 详细设计与任务拆解

> 所属里程碑：M2（对应《walle 架构设计文档》v4.0 第 8 章）
> 目标：**"读取目录并总结代码结构"类任务端到端完成；危险命令被 Hook 拦截；跨会话记忆生效**
> 文档版本：v1.0（2026-11-26）

---

## 1. 范围

### 1.1 本阶段交付

- Eino ADK 接入：M1 的裸 `ChatModel.Stream` 替换为 `adk.ChatModelAgent` + `Runner`，获得 ReAct 循环、多轮工具调用、中断恢复
- 工具框架：统一注册表 + 风险分级 + 白名单解析（供预设使用）
- 内置工具：只读（`file_read`/`dir_list`/`grep`/`web_fetch`）+ 写入（`file_write`/`shell_exec`）
- 审批与权限模式：`strict`/`balanced`/`auto` 三档，高风险工具触发审批弹层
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

**D4 模式即预设的落地。** 内置预设落到 `presets` 表（M2 迁移 0002）：标准/计划/创造/极简。M1 的会话直接引用内置标准预设。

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
| **T9** | 预设与 AGENTS.md | 迁移 0002（presets 表/workspace_path）、内置预设种子、系统提示组装 | T5 | 计划模式预设只有只读工具；AGENTS.md 内容出现在系统提示 |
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
func (m *ApprovalManager) Resolve(toolCallID string, d ApprovalDecision) error // AgentService 调用
```

工具包装链（每次调用）：`PreToolUse Hook → 权限判定（auto 放行 / 需审批则 Request）→ 执行 → PostToolUse Hook`。审批通过后该会话记住（session 级 allowlist）。

### 3.2 内置工具（T3/T4）

| 工具 | 风险 | 要点 |
|---|---|---|
| `file_read` | low | 支持 offset/limit；输出限长（默认 2000 行）；workspace 外拒绝 |
| `dir_list` | low | 树形/平铺可选，默认深度 2，忽略 .git/node_modules |
| `grep` | low | 基于正则的文件内容搜索，返回 `文件:行号:内容`，限 100 条 |
| `web_fetch` | medium | GET 抓取网页正文（提取 `<article>`/`<main>` 或全文去标签），限 100KB |
| `file_write` | high | 整文件覆盖/新建；自动创建父目录；写前在事件里展示 diff 摘要 |
| `shell_exec` | high | cwd 限定 workspace；超时默认 60s；输出合并 stdout/stderr 限 64KB |

参数 schema 全部用 `utils.InferTool` 从结构体推断。

### 3.3 ADK 运行时（T5）

```go
// agent/runtime.go
runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent, EnableCheckpoint: true})
iter := runner.Query(ctx, input)  // input 已包含 system + 历史
for {
    event, ok := iter.Next()
    // event.Message → delta/thinking/tool_call；event.Err → error；event.Done → done
}
```

事件翻译映射（M1 的翻译层扩展）：

| ADK 事件 | StreamEvent |
|---|---|
| `Message.Content` 增量 | `delta` |
| `Message.ReasoningContent` | `thinking` |
| 工具调用开始 | `tool_call`{status: pending} |
| 工具返回 | `tool_result`{status, durationMs} |
| 审批请求 | `interrupt` |
| `ResponseMeta.Usage` | `usage` |

### 3.4 Hooks（T7）

- 配置：`~/.walle/hooks.json` 与 `<workspace>/.agent/hooks.json`，格式 `[{event, matcher, command, timeoutMs}]`
- 事件集：`PreToolUse`/`PostToolUse`/`UserPromptSubmit`/`SessionStart`
- 执行：本地 shell，stdin 传事件 JSON（含 tool/params），stdout 作为注入内容回给模型；退出码非零 → PreToolUse 拦截
- 安全：超时 5s 强杀、输出限 16KB、默认只允许项目级 Hook 首次启用确认

### 3.5 Skills（T8）

- 目录：`<workspace>/.agent/skills/<name>/SKILL.md`、`~/.walle/skills/...`、内置嵌入 `internal/skills/builtin/`（代码审查、插件开发留 M4，M2 先内置"代码结构分析"示例）
- 格式：YAML frontmatter（`name`/`description`/`triggers`）+ Markdown
- 加载：启动/切换会话时扫描，索引（name+description）进系统提示
- `load_skill` 工具：按名读全文，注入为用户消息
- 斜杠命令：Composer 输入 `/` 时前端拉列表（SkillService.ListSkills），选择后把技能全文作为前缀插入输入

### 3.6 预设与 AGENTS.md（T9）

迁移 0002：

```sql
CREATE TABLE presets (
  id TEXT PRIMARY KEY, name TEXT, icon TEXT,
  system_prompt TEXT, model_id TEXT,
  tools_json TEXT, permission_mode TEXT,
  skills_json TEXT, max_iterations INTEGER,
  builtin INTEGER, created_at DATETIME
);
ALTER TABLE conversations ADD COLUMN workspace_path TEXT;
ALTER TABLE conversations ADD COLUMN preset_id TEXT;
```

内置预设种子：standard（全工具+balanced）、plan（只读工具+strict）、creator（M4）、minimal（shell+file+strict）。

系统提示组装顺序：预设 system_prompt → AGENTS.md（workspace）→ Skills 索引 → 记忆索引 → 工作目录信息。

计划模式：`plan` 预设只含只读工具；M2 增加一个轻量交互：检测到 plan 预设时，首轮要求模型输出"实施计划"结构（用 ReAct 的自由文本即可，不做特判）。

### 3.7 记忆（T10）

- `memory/` 包：CRUD + 索引摘要生成（存库时用规则截取，不调模型——M2 从简）
- 工具：`save_memory{category, content}`（走审批：balanced 模式下 medium 风险，首次审批）、`recall_memory{query}`（low）
- 注入：系统提示加"个人记忆索引"段（category+summary 列表）
- 前端：设置页记忆管理（列表/删除/停用），会话开关 `memoryEnabled`（settings 键 `conversation.<id>.memoryEnabled`，默认开）

---

## 4. E2E 验收清单（T12）

> 状态：✅ 已完成（2026-11-26）。带测试引用的项目已由自动化 E2E 覆盖，其余需真实端点上人工确认。

**Agent 链路**

- [x] 对话中问"这个项目是什么技术栈"→ Agent 自动 `dir_list` + `file_read` 后给出总结（`TestADKToolCallSequence` + 内置 code-structure 技能；真实端点表现见下方待确认项）
- [x] 工具卡片实时显示 pending→running→done 与耗时，可展开参数/结果（T11 前端）
- [x] 生成中可取消，已产出内容保留（`TestE2EChatFlow` cancel 路径）

**审批与权限**

- [x] balanced 模式：`shell_exec` 触发审批弹层，允许后执行、拒绝后模型收到"被用户拒绝"（`TestApprovalAllowFlow` / `TestApprovalDenyFlow`）
- [x] "本会话总是允许"后同类工具不再询问（`TestApprovalRememberFlow`）
- [ ] strict 模式：所有写工具逐次审批；auto 模式：只读/写都直接执行（逻辑有单测 `TestNeedsApproval`；真实 UI 档位切换在设置页，待人工确认）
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
