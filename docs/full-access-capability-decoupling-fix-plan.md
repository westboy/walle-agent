# 完全访问能力解耦修复方案

> 状态：已实施，自动化验证通过；Windows 原生任务链仍需按既有验收清单复验。
> 确认框的展示方式已按[完全访问权限设计 §3.1](full-access-design.md#31-开启)简化：只用一句话提示范围与风险，不再逐项展示下文所述的工具类别、数量或 Hook。授权快照和执行范围不变。
> 编写/实施日期：2026-12-30
> 审计基线：`main@29274c44dbdc`，工作区存在既有未提交改动；实施未覆盖或重置这些既有改动。
> 核心原则：**工具集决定“能做什么”，授权模式决定“做这些事要不要逐次批准、能访问多大的宿主范围”。完全访问不得删除当前预设已经开放的工具。**

## 1. 结论

当前“完全访问”不是完整工具授权，而是宿主执行授权叠加工具白名单过滤。标准、编排等预设原本可以使用文档生成、项目地图、技能、记忆、知识库、产物、PTC、插件、MCP、子智能体和 Worktree 工具；切到完全访问后，这些工具全部从模型工具列表中消失。

修复目标是把完全访问从“工具集过滤器”改为“审批与宿主范围覆盖层”：

- 当前预设的有效工具集保持不变；
- 六类宿主工具取得宿主 grant；
- 其余工具继续走普通守卫；
- 完全访问下不再出现逐次工具审批；
- 参数校验、Hook、操作回执、完成封口、未知结果核验、审计和撤回边界全部保留。

### 1.1 必须成立的契约不变量

1. 同一预设、同一工作区、同一任务来源下，完全访问的工具集不得小于普通审批模式；标准预设应为全部已登记且启用的工具。
2. 完全访问不得改变预设语义。`creator` 仍然不能直接写文件或运行命令，`minimal` 仍然只开放极简工具，`chat`/`plan` 仍然不能签发完全访问。
3. 宿主 grant 只覆盖 `file_read`、`dir_list`、`grep`、`file_write`、`shell_exec`、`web_fetch`；其他工具不得借完全访问取得宿主路径能力。
4. 完全访问下不得弹出工具逐次审批；显式高风险未知结果仍按原契约进入人工核验。
5. 完全访问不得静默关闭 Hook、循环保护、附加根、项目地图、技能索引、插件索引或同端点上下文压缩。
6. 动态插件/MCP 工具必须进入授权快照；未确认的新工具不得自动加入当前会话。
7. 子智能体可以在父 Run 的完全访问范围内派生执行，但必须可撤回、不可递归、不得扩大工具或模型端点范围。

## 2. 审计基线（修复前）

以下为修复前的代码与规则证据，保留用于追溯；当前实现已在 §2.1 汇总。

| 证据 | 当前位置 | 结论 |
|---|---|---|
| 工程契约 §5.10 | `.rule/engineering-contract.md:213` | `project_map` 被明确排除在完全访问之外。 |
| 工程契约 §10.2 | `.rule/engineering-contract.md:376-385` | 授权只含六类宿主工具，子 Run 不得继承，执行型 Hook 被阻断。 |
| 宿主工具白名单 | `internal/tools/full_access.go:64-81` | 只识别六个宿主工具和五个受限任务工具。 |
| 工具快照过滤 | `internal/tools/registry.go:495-508` | `SnapshotFullAccessTools` 只返回 `fullAccessBuiltin`。 |
| Engine 覆盖预设 | `internal/agent/engine.go:726-733` | 直接使用 `access.scope.ToolNames` 替换 `preset.Tools`。 |
| 守卫分支 | `internal/tools/guard.go:276-308` | 存在 `FullAccess` 时，所有非任务工具都必须取得宿主 grant。 |
| Hook 禁用 | `internal/agent/run_tools.go:87-89`、`internal/tools/guard.go:414-415` | 完全访问不装配 Hook，守卫也拒绝 PostHook。 |
| 项目地图排除 | `internal/agent/project_context.go:88-91` | `fullAccess` 非空时 `project_map` 强制不可用。 |
| 压缩禁用 | `internal/agent/context_compress.go:136-140` | 完全访问不启用上下文压缩。 |
| 循环保护排除 | `internal/agent/engine.go:1902-1909` | 完全访问不装配 `toolLoopGuard`。 |

### 2.1 实施结果

- `FullAccessScope` 同时保存全部有效工具快照、六类宿主工具子集和 Hook 摘要；`ToolNames` 不再被 Engine 用来覆盖预设。
- 守卫统一为“完全访问准入 → 参数校验 → Hook → 工作区/领域复核 → 免逐次审批 → 执行与回执”；非宿主工具不能取得宿主 call key。
- `OpenFileToolPath` 拆分为工作区与宿主两条路径，`project_map`、`document_render` 等始终走工作区边界。
- 插件/MCP 按稳定身份、版本和风险与授权快照取交集；MCP 使用服务端 ID、工具名和 schema 的稳定指纹，注册修订变化不导致误撤权。
- 子智能体派生 child grant，不新增授权记录，随父 grant 递归撤销；Hook、附加根、循环保护和同端点压缩恢复。
- 规则、索引、完全访问设计、项目地图、文档生成、UI 文案和工作区设计已同步。

自动化验证均通过：

```text
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
"F:\soft\Git\bin\bash.exe" scripts/build.sh
gofmt -l <本轮修改的 Go 文件>
git diff --check
```

`scripts/build.sh` 已生成 Windows、Darwin amd64/arm64、Linux amd64 四平台产物。Windows 原生 EXE 的完全访问确认、插件/MCP、子任务与撤权任务链尚未在本轮执行，标记为未验证。

## 3. 修复前被完全访问删除或削弱的能力

| 类别 | 工具/能力 | 修复前表现 | 修复后 |
|---|---|---|---|
| 宿主工具 | `file_read`、`dir_list`、`grep`、`file_write`、`shell_exec`、`web_fetch` | 可用，免逐次审批 | 保持可用，仍受宿主 grant 和撤回控制 |
| 技能与项目上下文 | `load_skill`、`project_map` | 不可用 | 按预设开放；`project_map` 仍只读主工作区和显式附加根 |
| 记忆与知识 | `save_memory`、`recall_memory`、`knowledge_search` | 不可用 | 按预设开放，保留领域归属和校验 |
| 产物与文档 | `save_artifact`、`document_render` | 不可用 | 按预设开放，保留工作区路径和操作回执 |
| 编排 | `run_program` | 不可用 | 按预设开放，内层工具仍走当前 Run 守卫 |
| 插件与 MCP | 已安装插件工具、`mcp__*` | 全部不可用 | 按预设和授权快照开放，不自动加入新工具 |
| 子智能体 | `task`、`task_batch` | 不可用 | 开放并继承父 Run 的完全访问范围 |
| Worktree | `worktree_review`、`worktree_merge`、`worktree_discard` | 不可用 | 按预设开放；高风险操作免审批但保留回执/核验 |
| 任务工具 | `TaskCreate`/`TaskList`/`TaskGet`/`TaskUpdate`/`TaskComplete` | 单独受限准入 | 按预设开放，移除特殊宿主隔离路径 |
| Hook | `PreToolUse`、`PostToolUse` | 执行型 Hook 被禁用 | 纳入授权快照并受管执行 |
| 长任务保护 | `toolLoopGuard` | 未装配 | 与普通 Run 一样装配 |
| 上下文压缩 | 同端点摘要 | 禁用 | 同确认端点时允许；不同端点不得静默调用 |
| 附加工作区 | 显式只读附加根 | 完全访问 Run 不挂载 Resolver | 普通聊天完全访问继续挂载只读 Resolver |
| 提示词 | 文件/文档指引、技能/插件索引 | 与工具列表不一致 | 只注入本轮真实可用工具对应指引 |

### 3.1 预设被破坏的具体例子

- `ptc` 预设的核心是 `run_program`，但完全访问把 `run_program` 过滤掉，编排预设退化为普通六工具模式。
- `creator` 预设的核心是 `create_tool`/`test_tool`/`register_tool`，但完全访问把三个工具全部过滤，创造预设无法完成插件开发。
- `standard` 预设声明“全部已登记工具”，完全访问却只剩六类宿主工具和任务工具，预设描述与行为不一致。
- `document_render`、`project_map`、`load_skill` 等工具在普通模式可用，切换到完全访问后反而不可用，形成“授权越高，能力越少”的反直觉行为。

## 4. 目标模型

### 4.1 四个正交维度

| 维度 | 回答的问题 | 完全访问的变化 |
|---|---|---|
| 能力集 | 本轮有哪些工具 | 不因完全访问删减；取当前预设、工作区、来源、工具上限和项目上下文过滤后的有效工具集。 |
| 审批策略 | 工具执行前是否逐次询问 | 完全访问下，确认范围内的全部工具不再触发逐次审批。 |
| 宿主范围 | 文件/命令能否访问主工作区之外 | 只有六类宿主工具取得 grant；其他工具保持各自路径范围。 |
| 执行守卫 | 执行前、执行中、执行后有哪些保护 | 参数校验、Hook、风险元数据、Effect、操作回执、完成封口、未知结果核验、审计、取消和撤回全部保留。 |

### 4.2 完全访问的授权范围

完全访问适用于当前桌面普通聊天会话及其手动继续。计划生成、计划实施、Goal、后台任务、自动化、对比、远程入口和 CLI 仍是独立执行来源，不自动继承完全访问；这是授权范围限制，不是工具能力限制。子智能体作为当前前台任务的一部分，可以在父 Run 范围内继承。

完全访问不提升操作系统权限，不绕过 Windows ACL/UAC，不改变右侧工作区服务范围，不把宿主外部路径变成本地任务交付证据，不自动恢复历史授权。

## 5. 工具分类与执行策略

| 类别 | 工具 | 宿主 grant | 完全访问审批 | 路径/执行边界 |
|---|---|---|---|---|
| 宿主执行 | `file_read`、`dir_list`、`grep`、`file_write`、`shell_exec`、`web_fetch` | 是 | 免除 | 主工作区相对路径 + 已确认宿主范围；Shell 受管进程树 |
| 工作区只读/写入 | `project_map`、`document_render` | 否 | 免除 | `project_map` 仅主工作区/显式附加根；`document_render` 仅工作区相对路径 |
| 领域工具 | `load_skill`、`save_memory`、`recall_memory`、`knowledge_search`、`save_artifact` | 否 | 免除 | 技能根、记忆/知识库/产物归属校验不变 |
| 任务与编排 | `Task*`、`run_program`、`task`、`task_batch` | 否 | 免除 | 任务归属、完成封口、PTC 内层守卫、子 Run 上限不变 |
| 扩展工具 | 插件工具、`mcp__*` | 否 | 免除 | 注册身份、超时、输出上限、Effect 和 MCP/插件生命周期不变 |
| Worktree | `worktree_review`、`worktree_merge`、`worktree_discard` | 否 | 免除 | Worktree 归属、差异审阅和未知结果核验不变 |
| Hook | `PreToolUse`、`PostToolUse` | 不适用 | 不适用 | 纳入授权快照，使用现有受管进程、超时、输出限制和撤销 |

## 6. 详细改造设计

### 6.1 拆分授权快照与宿主快照

`FullAccessScope` 当前只有 `toolCeilings` 和 `taskToolCeilings`，且 `ToolNames` 实际只包含六类宿主工具与任务工具。改为同时保存完整有效工具快照和宿主工具子集：

```go
type FullAccessScope struct {
    // 当前预设在工作区、来源、工具上限和项目上下文过滤后的全部工具。
    ToolNames    []string
    toolCeilings map[string]tools.ToolCeiling

    // 只有六类宿主工具进入 grant。
    hostToolNames    []string
    hostToolCeilings map[string]tools.ToolCeiling

    // 授权时活跃的执行型 Hook 摘要与工具快照一起冻结。
    hookDigest string
}
```

- `ToolIdentities()` 返回全部有效工具，用于确认、审计和子 Run 上限。
- `hostToolIdentities()` 只返回六类宿主工具，用于 `NewFullAccessGrant`。
- 删除 `fullAccessTaskTools` 的特殊准入模型；`Task*` 作为普通有效工具进入完整快照。
- `SnapshotFullAccessTools` 更名为 `SnapshotHostAccessTools`，或保留旧名作为废弃兼容包装；新增 `SnapshotEffectiveTools` 返回预设展开后的全部启用工具。
- `IsFullAccessBuiltinName` 更名为 `IsHostAccessToolName`；旧 API 在迁移期保留包装，避免测试和外部调用同时断裂。

### 6.2 拆分文件路径助手，防止非宿主工具借权

当前 `OpenFileToolPath` 只要看到 `RunContext.FullAccess` 非空就调用 `FullAccessInvocation`。`project_map` 等非宿主工具即使被放回工具列表，也会因为缺少宿主 call key 而失败。必须把路径解析拆成三条明确路径：

1. `OpenWorkspaceFileToolPath`：普通工作区和显式只读附加根解析，不要求宿主 grant。
2. `OpenHostFileToolPath`：只有六类宿主工具可调用，必须校验 `FullAccessInvocation`、目录身份、普通用户权限和句柄撤回。
3. `OpenFileToolPath` 作为兼容分发：按工具名判断是否为宿主工具；非宿主工具永远走工作区路径，即使当前 Run 处于完全访问。

同时调整 `project_map`、`document_render` 和其他工作区工具调用工作区专用入口。完全访问不得扩大 `project_map` 的路径范围，也不得让 `load_skill`、`document_render` 等工具读取宿主外部路径。

### 6.3 Engine 不再覆盖预设工具

删除 `engine.go` 中 `preset.Tools = access.scope.ToolNames` 的覆盖逻辑。完全访问 Run 应先按普通 Run 规则计算 `effectivePreset`，再验证其有效工具集与授权快照相容；模型最终收到的工具来自 `effectivePreset`，而不是六工具白名单。

- `InspectFullAccess` 先展开当前预设，应用工作区、来源、`ToolCeilings`、`PermissionCeiling`、项目上下文和 `document_render` 来源过滤，再冻结完整快照。
- `ValidateFullAccess` 对预设、模型端点、工作区和指令摘要仍执行严格复核；对动态工具使用下文的交集策略。
- `projectMapToolAllowed` 移除 `fullAccess != nil` 的排除条件。
- `buildRunTools` 在完全访问普通聊天下继续设置 `AdditionalRoots`。
- 恢复完全访问的 `documentFileInstruction`/`legacyFileInstruction` 指引，与实际可用工具一致。
- `toolLoopGuard` 对完全访问普通聊天同样装配。
- 上下文压缩仅允许使用已确认的模型端点；若配置的摘要模型不同，则跳过摘要并明确标记，不得静默向未确认端点发送历史。

### 6.4 守卫改为“宿主准入 + 普通守卫 + 全工具免审批”

守卫不能继续把 `FullAccess` 非空等同于“所有工具都必须取得宿主 grant”。目标伪代码如下：

```go
fullAccess := rc != nil && rc.FullAccess != nil
if fullAccess {
    if err := rc.ValidateFullAccessSession(ctx); err != nil {
        return reject(err)
    }
}

if IsHostAccessToolName(e.Name) {
    if !fullAccess {
        // 普通工作区/审批路径
    }
    callCtx, finish, err := rc.Approval.admitFullAccess(ctx, rc, registry, e)
    if err != nil {
        return reject(err)
    }
    defer finish()
    // Hook、参数复核、工具执行、PostHook 均在 callCtx 内完成。
    return invokeJournaledTool(callCtx, rc, e, argsJSON, validate)
}

// 非宿主工具：完全访问只免除逐次审批，不改变其他守卫。
if e.ValidateInput != nil {
    // 纯参数校验
}
if preHook != nil {
    // 正常执行
}
if validate != nil {
    // 工作区/领域复核
}
if !fullAccess && NeedsApproval(rc.PermissionMode, approvalRisk) {
    // 普通审批
}
return invokeJournaledTool(ctx, rc, e, argsJSON, validate)
```

- 完全访问下所有确认范围内的工具都不调用 `ApprovalManager.RequestWithSource`，不发布工具审批 `EventInterrupt`。
- host 工具的 PreHook/PostHook 必须使用准入后的 `callCtx`，确保撤回可以取消 Hook 进程树。
- 非宿主工具保留 `ValidateInput`、Hook、Effect、`OperationJournal`、`PostExecutionReview` 和 completion seal。
- `Task*` 不再走 `IsRestrictedTaskToolName` 特殊分支，统一使用普通任务领域守卫。
- `FullAccessInvocation` 只供宿主工具和宿主路径助手调用；非宿主工具不得调用。

### 6.5 Hook 纳入完全访问，而不是静默禁用

完全访问已经允许用户以普通权限运行任意 Shell，继续禁用用户主动配置的 Hook 没有形成额外安全边界，只会造成行为不一致。修复方式：

- 授权确认时冻结匹配有效工具的 `PreToolUse`/`PostToolUse` Hook 配置摘要；确认框说明当前会话将执行这些已配置 Hook。
- Hook 命令原文、输出和可能包含的凭据不进入授权证据或日志；只保存无秘密配置摘要和受控诊断。
- Hook 继续使用 `tools.NewManagedCommand`、现有超时和 16 KiB 输出上限，并纳入完全访问撤销。
- PreHook 非零退出仍阻断工具；PostHook 失败仍按现有非致命/致命分类处理。
- 如果产品未来需要“完全访问但禁用 Hook”，应新增独立开关，不得用权限模式隐式表达。

### 6.6 动态插件与 MCP 工具

完全访问不能简单地把所有当前注册工具永久塞进 Session，否则新安装插件或重连 MCP 会静默扩大授权。采用“确认时冻结、运行时取交集、扩权需重新确认”的策略。

| 变化 | 会话授权处理 | 当前 Run 处理 |
|---|---|---|
| 确认后新增工具 | 不自动加入；提示用户重新确认后可 | 不暴露给模型 |
| 确认工具被停用/删除 | 从可用交集移除，其他工具继续 | 守卫拒绝已失效工具 |
| 确认工具同名换版/风险变化 | 旧身份移出可用集；不自动信任新版本 | 旧守卫失效，新工具需重新确认 |
| MCP 重连且工具指纹不变 | 允许保留授权 | 新 Run 使用当前 revision 重新包装 |
| 预设/模型/工作区变化 | 撤销会话授权 | 停止新派发 |
| 插件脚本内容变化但版本未变 | 沿用现有插件契约；实现侧应要求作者升级版本 | 按注册 revision 复核 |

为避免 MCP 每次重连都导致完全访问失效，MCP 工具应生成稳定的非秘密版本指纹：服务端稳定标识、限定工具名和输入 schema 的哈希。会话授权比较稳定身份/版本/风险；每个 Run 的守卫仍绑定精确 revision。插件继续使用 manifest version。

`tools.Registry` 增加变更通知能力，app 在插件替换、MCP 注册/删除、工具启停后调用 `RecheckFullAccessSessions`。通知必须在注册锁释放后执行，避免死锁；同一批次只发一次。

### 6.7 子智能体继承完全访问

`task`/`task_batch` 属于当前前台任务的一部分。父 Run 已完全授权时，子 Run 不应退化为普通审批模式。实现运行时派生的子 grant，而不是为子 Run 新建会话授权：

1. `RunContext` 增加父完全访问能力句柄；`SubagentSpawner` 在启动子 Run 时派生 child grant。
2. 子 grant 绑定父 `SessionID`、`ParentRunID`、子 RunID、子会话、实际工作区和父授权快照。
3. 子工具集取子预设与父 `ToolCeilings` 的交集，继续排除 `task`/`task_batch` 和 `Task*`，禁止递归。
4. 子模型沿用父 Run 实际模型；不得通过子任务切换到未确认端点。
5. 工作区可以是同一主根，也可以是本父 Run 创建并登记的身份已验证 Worktree；其他路径不得派生。
6. 父 grant 维护子 grant 列表；父 Run 结束或会话撤回时递归撤销并取消子 Run、Shell、插件、Hook 和可控句柄。
7. 子 Run 不新增 `full_access_sessions`/`run_full_access` 记录，审计通过 `runs.parent_run_id` 与父授权回执关联，避免数据库迁移。

### 6.8 提示词、索引与长任务行为

- 技能索引只在 `load_skill` 实际可用时注入；`required_tools` 继续按本轮真实工具集过滤。
- 插件索引改为 `IndexTextForTools(availableToolNames)`，只列出本轮实际可调用的插件。
- `document-authoring` 技能在 `document_render` 可用时出现，包括 `standard`/`ptc` 的完全访问 Run。
- `creator` 的 `plugin-dev` 指引在 `load_skill` 可用时出现，`create`/`test`/`register` 工具保持可用。
- 记忆索引作为上下文可保留，但不得提示调用未开放的 `recall_memory`。
- 完全访问与普通 Run 使用同一文件/文档指引、循环保护和同端点压缩规则。

### 6.9 Service、确认框与前端

- `FullAccessPreviewDTO.Tools` 和 `fullAccessEvidence.Tools` 改为全部有效工具；可新增 `HostTools` 或工具分类摘要，避免把六工具宿主子集误认为完整范围。
- 授权证据增加 `scopeVersion` 和 Hook 摘要；`SnapshotJSON` 本来就是不透明 JSON，无需数据库迁移。
- 确认框说明“当前预设的全部工具”、项目外文件、命令、联网、插件/MCP、子任务和已配置 Hook 的风险；工具过多时按类别和数量展示，完整身份清单保留在授权快照和权限详情中。
- `FullAccessRunsDialog` 可展示预设、工具数量、类别和撤回入口；不向用户暴露准备引用、轮询或对账概念。
- `Composer` 继续对 `chat`/`plan`/任务入口禁用完全访问；`creator`/`ptc`/`minimal` 的选择逻辑不变。
- 如果 DTO 增加字段，按 Wails 绑定生成流程更新 `frontend/bindings`，禁止手改。

## 7. 规则修订草案（已采纳并实施）

修复前 `.rule` 明确禁止本方案要实现的行为。按项目宪章 §7，本轮先修订规则与当前设计文档，再修改代码；以下条款已写入工程契约 §5.10、§10.2 和索引。

### 7.1 工程契约 §5.10

建议替换为：

> `project_map` 必须是 `RiskLow`、`EffectNone` 的只读工具，复用 `workspace.Resolver`、工作区路径助手、`os.Root` 与 `ObserveWorkspaceFS`。只开放主工作区和显式只读附加根，宿主外部路径必须拒绝。完全访问不得扩大 `project_map` 的路径范围，但不得仅因当前 Run 为完全访问而隐藏该工具；是否开放由当前预设、项目上下文设置和实验组决定。

### 7.2 工程契约 §10.2

建议替换或补充为：

1. 完全访问是审批与宿主范围覆盖层，不是工具集过滤器。当前预设在工作区、来源、工具上限和项目上下文过滤后的有效工具集必须保留；完全访问不得删除预设已开放的工具。
2. 会话授权包含当前预设允许的全部有效工具，并冻结其身份、版本、风险和授权范围。六类宿主工具另进入宿主 grant；其他工具不取得宿主 grant，继续使用各自的工作区、领域和扩展守卫。
3. 完全访问确认构成执行许可，确认范围内的全部工具不再逐次审批；写冲突、版本保护、Hook、操作回执、完成封口、显式高风险未知核验和审计不得因权限切换而丢失。
4. 插件、MCP、PTC、文档、产物、记忆、知识库、项目地图和 Worktree 工具按预设开放。确认后新增的扩展工具不得自动进入当前授权；移除、停用或换版的工具从可用交集移除，扩权需重新确认。
5. 执行型 Hook 纳入完全访问快照并受管执行，保留超时、输出限制、阻断语义和撤回能力；Hook 配置摘要进入授权证据，原始命令和输出不得进入授权证据或应用日志。
6. 当前桌面普通聊天启动的子智能体可以继承父 Run 的完全访问范围，但必须绑定父会话授权、父 Run、实际工作区和工具上限，禁止递归与端点扩大；父授权撤回或 Run 结束时同步撤销子 grant。命令行、后台、自动化、目标、计划、对比和远程入口仍不得取得或继承授权。
7. 每次发送、模型派发和工具准入前重新校验会话、项目、目录身份、授权修订、模型端点、预设、工具快照、Hook 摘要、取消、停机和范围状态。无法复核时禁止新派发。

### 7.3 需要同步的当前设计文档

- `docs/full-access-design.md`：重写授权范围、Hook、子 Run 和动态工具语义。
- `docs/document-generation-design.md`：删除 `document_render` 在完全访问下不可用的设计，改为按有效预设开放。
- `docs/runtime-project-context-design.md`：删除完全访问隐藏 `project_map` 的约束，保留宿主外部路径拒绝。
- `docs/ui-copywriting.md`、`docs/ui-design-spec.md`：更新完全访问确认范围与能力说明。
- `docs/workspace-design.md`：补充完全访问不改变右侧工作区服务范围，但普通聊天仍保留显式只读附加根。
- `docs/superpowers/plans/*` 属于历史实施记录，不批量改写；如需追溯，在本方案中声明其完全访问条款已被本方案取代。

## 8. 分阶段实施

| 阶段 | 目标 | 主要交付 | 退出条件 |
|---|---|---|---|
| P0 规则与设计 | 先解决契约冲突 | 修订 §5.10、§10.2、索引和当前设计文档；独立 rule/docs 提交 | 规则明确“完全访问是覆盖层”，本方案获批 |
| P1 工具快照与路径拆分 | 建立正确数据边界 | `FullAccessScope` 全量/宿主快照拆分；Registry API；`OpenFileToolPath` 三路拆分 | 单元测试证明非宿主工具不能借宿主 grant |
| P2 Engine 与守卫 | 恢复完整工具集并免审批 | 停止覆盖 `preset.Tools`；非宿主工具普通守卫；恢复 Hook、`AdditionalRoots`、`project_map`、循环保护、提示指引 | `standard`/`creator`/`ptc`/`minimal` 工具集与普通模式一致；完全访问无审批事件 |
| P3 动态扩展与子 Run | 插件/MCP/子智能体可用 | 稳定 MCP 指纹；注册变更复核；子 grant 派生与递归撤销 | 插件/MCP 工具可用；新工具不自动扩权；子 Run 可执行且随父撤回 |
| P4 上下文与前端 | 消除隐性削能力和提示矛盾 | 同端点压缩规则；确认框/权限详情；索引过滤 | 长任务、确认框、技能/插件索引与真实工具一致 |
| P5 验收与发布 | 证明没有半授权 | 单元、集成、E2E、Windows 原生和跨平台构建 | §9 全绿，真机任务链通过 |

实施顺序应先完成 P1 的路径拆分，再开放 `project_map`/`document_render`，避免非宿主工具因共用 `OpenFileToolPath` 误入宿主分支。P3 的子 grant 应在 P2 守卫稳定后接入，避免同时修改授权、存储和子 Run 生命周期。

## 9. 测试与验收

### 9.1 工具集与预设矩阵

| 预设 | 普通模式工具集 | 完全访问工具集 | 必须断言 |
|---|---|---|---|
| `standard` | 全部已登记启用工具 | 同左 | 包含 `project_map`、`load_skill`、`document_render`、`run_program`、`task`、插件/MCP fixture |
| `ptc` | 全部已登记启用工具 | 同左 | `run_program` 存在，内层 `file_write`/`shell_exec` 可执行 |
| `creator` | 显式 creator 工具集 | 同左 | `create`/`test`/`register` 可用；`file_write`/`shell_exec` 不被完全访问自动加入 |
| `minimal` | 显式 minimal 工具集 | 同左 | 不新增 `project_map`、插件、MCP、`document_render` |
| `chat` | 空 | 拒绝授权 | 不能签发完全访问 |
| `plan` | 只读工具集 | 拒绝授权 | 不能签发完全访问 |

### 9.2 守卫与安全矩阵

| 场景 | 期望结果 |
|---|---|
| 完全访问调用中风险 `save_memory`/`document_render`/插件工具 | 直接执行，不发布 `EventInterrupt` |
| 完全访问调用高风险 `worktree_merge`/`register_tool` | 直接执行，仍保留 Effect、回执和未知结果核验 |
| 非宿主工具在完全访问下请求宿主外部路径 | 按工具自身范围拒绝，不得借 grant |
| `project_map` 在完全访问下请求宿主外部路径 | 拒绝，不泄露宿主路径 |
| `file_read`/`file_write`/`shell_exec` 请求宿主外部路径 | 仅在有效 grant 下允许，撤回后拒绝 |
| PreHook 非零退出 | 工具不执行，行为与普通模式一致 |
| PostHook 执行 | 使用准入上下文，撤回可取消 |
| 完全访问期间出现相同工具循环 | `toolLoopGuard` 第四次终止，不因授权模式关闭 |
| `TaskComplete` 后继续写文件 | 完成封口拒绝 |
| 显式高风险未知结果 | 仍进入人工核验，不因免审批而自动成功 |
| 授权撤回 | 父 Run、子 Run、Shell、插件、Hook 和可控句柄按现有边界停止 |

### 9.3 动态工具与子 Run 矩阵

| 场景 | 期望结果 |
|---|---|
| 授权后新安装插件 | 当前会话不自动出现新工具；重新确认后可用 |
| MCP 重连且工具指纹不变 | 会话授权保留，新 Run 使用新 revision |
| MCP 工具 schema 变化 | 旧工具移出可用集，扩权需重新确认 |
| 父完全访问 Run 调用 `task` | 子 Run 继承免审批和宿主 grant，结果回传 |
| `task_batch` 使用 Worktree | 子 grant 绑定已验证 Worktree，不得访问其他路径作为相对根 |
| 子 Run 尝试递归 `task`/`task_batch` | 继续被过滤 |
| 父授权撤回 | 所有派生子 grant 和子 Run 被取消 |
| 子 Run 尝试切换模型端点 | 拒绝或强制沿用父确认端点 |

### 9.4 提示词与上下文矩阵

- 模型 `WithTools` 列表、`runTools.allowedTools`、授权快照和提示词索引四者一致。
- `load_skill` 不可用时不出现“用 `load_skill`”指引；可用时技能索引按 `required_tools` 过滤。
- 插件索引只包含本轮可用插件，不出现 `json_format` 等已注册但被预设过滤的工具。
- `document_render` 可用时出现 `document-authoring` 技能和文档文件指引。
- 完全访问标准 Run 仍保留显式只读附加根说明。
- 同确认端点的上下文压缩可用；不同端点摘要模型不得被静默调用。

### 9.5 验证命令

```text
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
scripts/build.sh
```

涉及平台代码和桌面原生确认框的变更必须执行 `scripts/build.sh`，并按现有完全访问验收约定做 Windows 原生 EXE 验证。验证汇报必须记录实际命令、执行目录、退出码和结果摘要。

## 10. 兼容与回滚

- 不新增数据库迁移：完整工具清单仍保存在 `run_full_access.snapshot_json`；该字段当前只要求合法 JSON。子 Run 通过 `parent_run_id` 关联父授权，不新增授权表。
- 历史完全访问回执保持原语义，只作为审计事实，不恢复权限。进程重启后会话授权本来就不会恢复。
- Registry 和 FullAccess API 在迁移期保留旧名包装，避免大范围测试同时重写；新代码使用 `HostAccess`/`EffectiveTools` 命名。
- 如果 P3 动态工具或子 grant 需要延期，可先发布 P1/P2，但必须明确 `standard`/`ptc`/`creator` 的核心工具已恢复，不能把延期部分宣传为完全完成。
- 回滚通过撤销规则与代码提交实现；无 schema 变更，历史数据无需回退。回滚前必须先撤回空闲和在途授权并保留结果。
- 工作区已有 unrelated 未提交改动，实施时按文件逐项合并，禁止覆盖或重置既有工作。

## 11. 风险与待确认决策

| 决策点 | 推荐方案 | 理由 |
|---|---|---|
| 完全访问是否覆盖子智能体 | 覆盖，派生 grant | 否则 `task`/`task_batch` 仍是半授权 |
| 执行型 Hook | 允许并纳入快照 | 完全访问已允许 Shell；禁用 Hook 不增加实质边界 |
| 动态插件/MCP 新增工具 | 不自动扩权，重新确认 | 避免安装/重连静默扩大授权 |
| MCP 重连 | 稳定指纹相同则保留 | 避免频繁撤权 |
| 上下文压缩 | 仅同确认端点 | 避免向未确认模型发送历史 |
| 计划/Goal/后台/远程/CLI | 仍不继承 | 独立执行来源需要独立授权 |
| CUA/持久终端 | 本轮不改 | 当前未注册为完全访问工具，按专项设计处理 |

用户已通过“开始修复”批准关键规则变更：完全访问从“六工具宿主授权”改为“当前预设全部工具免审批 + 六工具宿主范围”，并允许子智能体继承和受管 Hook 执行。

## 12. 完成定义

1. 工程契约和当前设计文档已同步，规则修订先于代码修改。
2. `standard`/`ptc`/`creator`/`minimal` 在完全访问下的工具集与普通模式一致，`chat`/`plan` 仍拒绝授权。
3. 完全访问下不再出现工具逐次审批，但所有原有执行守卫和审计保持有效。
4. `project_map`、`load_skill`、`document_render`、`save_artifact`、记忆、知识库、PTC、插件、MCP、`task`/`task_batch` 和 Worktree 工具按预设可用。
5. 动态工具不会静默扩权；子 Run 可继承且可递归撤销。
6. Hook、附加根、循环保护和同端点压缩不再被完全访问隐式关闭。
7. 提示词、模型工具列表、授权快照和前端确认范围一致。
8. `go build`/`vet`/`test`、前端 `build`/`test` 和 `scripts/build.sh` 已通过；Windows 原生任务链未在本轮执行，保留为发布前验收项。
