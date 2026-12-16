# 会话任务工作区范围失效修复：现状审计与剩余方案

> **实施状态** 已实现路径拒绝分类、冲突专项重试、跨路径结算、证据复核及用户处置入口。下文保留原审计基线和复现条件，尚未完成全部 Windows 原生发布验收。
>
> **审计基线** 2026-12-16，`main@e58b1f8`。`8c445e0` 修复首轮空摘要，`58683ce` 更新工程契约，`6d04d0f` 摘取工作区协调能力，`7b4b04d` 补充修复规格与并发验收。`e58b1f8` 未改动相关后端。`feat/task-workspace-reconciliation` 仅供追溯。
>
> **适用范围** 普通会话任务及用户显式采用的旧执行。§2–§4 描述修复前的代码。§5–§8 列出设计和验收目标。计划、Goal、自动化和单轮完全访问保留各自的准入与授权边界。

### 本轮实现与限制

- [声明与终态复核](../internal/agent/task_completion.go)检查主工作区中已登记的最新文件写入。缺失或版本不符时阻止完成。已标记过期的结果要求本轮重新读取并与当前版本一致。现有证据能核对文件版本，不能自动判断任意自然语言验收条件。跨路径替代要求用户请求或工作项中能识别出完整目标路径。无法确认时走用户处置入口。
- [尝试、完成和冲突记录](../internal/storage/migrations/0037_task_evidence_and_conflicts.sql)与[并发回归](../internal/storage/task_completion_concurrency_test.go)覆盖原始尝试归属、迟到回执、重发请求和一次性授权。未知结果保持单独核验。已绑定旧 Run 首次采用时先保存来源检查点，通过准入后在模型调用前建立当前基线。
- [Windows 点验范围](m7-work-items.md#63-当前覆盖与复验范围)单独记录。范围失效子原因和异常历史数据处理继续按 §5.5、§5.6 跟踪。

## 1. 发布决策

发布前要同时验证两件事。用户或模型纠正输入并满足交付条件后，原任务应能进入 `completed`。如果必需文件已失效且没有新的有效证据，即使 Run 成功、模型调用了 `TaskComplete`，任务也不能完成。

| 实施优先级 | 待解决的问题 | 发布条件 |
| --- | --- | --- |
| P0 | 普通路径拒绝被升级为工作区失效 | 可提前识别的输入错误由模型当轮纠正，不登记待结算写入。见 §5.1 |
| P0 | 路径 A 被拒后改写 B，旧拒绝仍阻塞完成 | 当前 Run 可复验历史回执并结算拒绝。无法证明工作项归属时有明确的用户处置入口。见 §5.2 |
| P0 | 写冲突换到新 Run 后仍受旧操作键阻塞 | 按风险区分重读纠正和授权重试。真实冲突只消费一次授权，外部修改受保护。见 §5.3 |
| P0 | 文件被删除后仍能凭旧证据完成 | 声明完成和 Run 收尾均核验当前适用的交付证据。见 §5.4 |
| P0 | 同一路径的最新回执过期后，较早的回执仍能结算失败 | 最新结果失效后不得回退到旧成功记录。见 §5.4 |
| P1 | 已绑定目录的旧 Run 首次采用时没有检查点 | 建议与 P0 同批修复，按 W7 验证正常采用流程。见 §5.5 |
| P1 | 缺少可区分的范围失效原因 | 保留 `workspace_changed` 主码，由领域层按子原因给出恢复动作。见 §5.6 |
| P2 | 已有任务的历史检查点缺失或损坏 | 提供可审计的兼容处理，证据不足时保持阻塞。见 §5.5 |

五项 P0 须同时通过。§7.1 另将跨 Run 执行权、来源追溯与幂等性列为必查条件。所有涉及会话任务续作的发布仍须通过[工程契约 §5.7](../.rule/engineering-contract.md#57-会话任务与续作must)、[§8.4](../.rule/engineering-contract.md#84-会话任务续作验收must)及本文 §7 的验收。

### 1.1 公开实践与 walle 的取舍

| 场景 | 可核实的公开行为 | walle 拟采用的策略 |
| --- | --- | --- |
| 工具输入被拒绝 | [Codex 的补丁处理器](https://github.com/openai/codex/blob/main/codex-rs/core/src/tools/handlers/apply_patch.rs)将部分验证失败返回给模型。[Gemini CLI 的文件读取工具](https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/tools/read-file.ts)可向模型返回工作区外路径错误。 | 拒绝本次越界调用并给出安全的纠正提示。真实范围失效仍须安全停止。 |
| 外部修改文件 | [Claude Code](https://code.claude.com/docs/en/how-claude-code-works)会提示先前编辑过的文件已在磁盘上改变。[Gemini CLI 的编辑纠错流程](https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/tools/edit.ts#L539-L553)会比较哈希并使用最新内容修正方案。 | 允许重读和重新规划。已经触发写冲突保护时，重读不能解除保护或授权覆盖。 |
| 任务完成 | [Claude Code 的 TaskCompleted Hook](https://code.claude.com/docs/en/hooks#taskcompleted)可阻止未通过验证的任务关闭，并将原因反馈给模型。 | 返回具体未满足的完成条件，允许补证。在声明与终态两个时点核验实际交付物。 |
| 迟到请求与中断恢复 | [Codex App Server 的 turn/steer](https://developers.openai.com/codex/app-server/#steer-an-active-turn)要求目标与活动轮次匹配。[LangGraph 的中断说明](https://docs.langchain.com/oss/python/langgraph/interrupts)指出恢复会重跑节点，提醒开发者保证副作用幂等。 | 写事务内复核当前执行权。仍有执行权时，原样重发只回读已提交结果，未知副作用先核验。 |

以上资料用于比较行为。操作尝试的持久化方式、跨 Run 结算协议、一次性授权和终态事务均为 walle 的设计选择。

## 2. 故障链路与复现实证

### 2.1 普通拒绝如何终止整轮任务

普通聊天中，模型用 `file_read` 请求主工作区外的绝对路径，附加根解析返回 `ErrWorkspaceRootNotFound` 时，仍可能沿以下路径失败。

```text
OpenFileToolPath → ErrOperationScope → 工具守卫返回致命错误
→ Run 停止，stopReason=scope_changed，failureCode=workspace_changed
→ 任务进入 needs_review，界面提供“重新核对工作区”
```

| 代码入口 | 当前行为及影响 |
| --- | --- |
| [OpenFileToolPath](../internal/tools/file_tool_path.go) | 主根解析失败后，部分附加根解析错误和来源拒绝会被包装为 `ErrOperationScope`。并非所有文件读取失败都会触发这条链路。 |
| [工具守卫](../internal/tools/guard.go) | 附加根写入预检发生在 `BeginOperation` 之前。此时拒绝调用没有写操作 ID，不能要求模型在完成时提交该 ID。 |
| [file_write](../internal/tools/builtin/file_write.go) | 部分路径解析失败、只读根写入、原文读取失败和 `gitdiff.ErrWriteConflict` 仍返回范围错误。 |
| [操作回执](../internal/tools/task_effect.go) | `ReportToolEffect` 会清除未启动标志。只有可信的 `ReportToolRejected` 回执配合 `ErrToolRejected` 才能按已登记写前拒绝处理。 |
| [错误分类](../internal/agent/conversation_task.go)与[恢复投影](../internal/workitem/recovery.go) | 范围错误统一映射为 `scope_changed / workspace_changed`。普通任务因此可能收到与实际拒绝原因不匹配的复核动作。 |

`8c445e0` 已允许检查点存在但 `BaselineDigest` 为空的任务在显式复核时建立首份基线。当前 [inspectTaskWorkspace](../internal/agent/task_workspace_reconcile.go) 在工作区路径非空且 `facts.Checkpoint == nil` 时直接返回 `errTaskScopeChanged`。排查时应核对持久化停因、检查点引用和操作回执，不依赖旧版本的提示文案。

### 2.2 文件与恢复路径的四个复现用例

以下结果来自 `6d04d0f` 上的临时 Go 测试，使用隔离 SQLite 数据库。涉及模型的场景使用模拟模型。`e58b1f8` 未改变相关后端路径。临时用例验证了缺陷存在，尚未作为修复后的回归用例入库。

| 验证层次 | 复现步骤 | 实际结果 | 修复后的期望 |
| --- | --- | --- | --- |
| Engine 与 SQLite | 首轮成功写入 `receipt.txt`，外部删除文件。续作不重新读取，模型声称内容一致并提交完成。 | `EvidenceStale=true`，任务仍为 `completed` | 要求文件存在的任务保持未完成，直到取得满足条件的新证据。 |
| SQLite 仓储 | 同一路径依次产生拒绝 A、成功 B、成功 C。模拟文件删除后的协调，只把 C 标为过期，再请求替代 A。 | B 仍能使 A 被结算 | B 和 C 均不能证明当前内容有效。 |
| SQLite 仓储 | 按当前写冲突路径保存 `failed` 且 `not_started=false` 的回执，任务恢复为可继续后，在新 Run 以同键发起操作。 | `BeginOperation` 返回 `ErrTaskOperationDuplicate` | 未授权重放仍被阻止，用户明确授权并重新准入后允许一次合法重试。 |
| Service、Engine 与 SQLite | 对已绑定目录的历史 Run 调用 `ContinueLegacyTask`，项目、路径及目录身份未变。 | 新 Run 的入口检查点为空，Run 以 `scope_changed / workspace_changed` 失败，任务进入 `needs_review`。收尾才写出检查点。 | 首次采用在启动前建立经核验的初始基线，目录未变时不产生范围失败。 |

### 2.3 跨 Run 复核结果

在 `e58b1f8` 上用临时 SQLite 仓储测试补充验证了以下行为。修订数值仅来自该测试样本。

| 场景 | 实测结果 | 对方案的影响 |
| --- | --- | --- |
| R1 的写前拒绝在 R2 同键重试 | 复用操作 ID，操作行的 `run_id` 变成 R2。[现有结果历史](../internal/storage/migrations/0019_conversation_tasks.sql)未单列每次尝试的来源 Run。 | 要保留每次尝试的来源，不能仅凭操作行恢复历史。 |
| R1 拒绝，R2 同路径写入成功后中断，R3 提交完成 | R1 迟到提交被拒且修订不变。R3 可引用 R2 的结果结算 R1 的拒绝。 | 执行权归当前 Run。历史结果经过复验仍可用。此例验证的是现有同路径替代，跨路径接口尚未实现。 |
| 认领、完成声明、收尾 | 一次认领使修订从 5 变为 6。另一轮完成声明前为 10，提交后为 11，收尾后为 12。 | 每个事务核对自己的预期修订。跨阶段按操作和证据版本判断有效性。 |
| 重发完成请求时只改变 `supersededOperationIds` | [RecordCompletion](../internal/storage/task_completion_repo.go) 返回原候选，未报告冲突。 | 请求标识和请求内容都要校验，正文相同不足以认定为重发。 |

## 3. 已落地能力及边界

- **准入与内容协调。** [Engine](../internal/agent/engine.go) 在普通续作认领后、模型调用前核对任务归属、项目、绑定与目录身份。已绑定任务的目录被替换或不可用时，保留任务原范围并记录失败 Run。相关文件、Git 分支、HEAD、暂存区及未跟踪状态的变化由 [ReconcileWorkspace](../internal/storage/task_workspace_reconciliation_repo.go) 原子记录。事务更新过期标志、检查点、任务修订和活动 Run，提交后发布通知并回读任务事实。协调本身不改写文件。[taskResumeText](../internal/agent/conversation_task.go) 提醒模型先读取当前文件，提示本身不构成完成证据。
- **临时检查失败。** 启动检查超时、Git 索引未合并或临时 I/O 错误按 `temporary_failure / workspace_inspection_failed` 处理。启动检查已失败时跳过收尾重采。收尾采集失败时通过 `preservedTaskCheckpointInput` 沿用已验证的基线和回执引用。已有测试覆盖收尾采集超时、基线超限及未合并索引，一次性和持续超时的完整重试过程仍须补测。
- **手动复核与未知结果。** 手动复核要求没有活动 Run，检查任务修订和来源归属，追加检查点和协调记录，更新任务修订及受影响的回执，保留历史 Run 的检查点引用和修订。目录复核通过后若仍有未知副作用，[领域策略](../internal/workitem/reconciliation.go) 将任务保持在 `needs_review` 并转为 `unknown_effect`。现有测试已验证这一步，后续核验、重启与完成还需串联验证。
- **基线与路径安全。** [taskCheckpointBaseline](../internal/agent/conversation_task.go) 对新基线的 `WorkspacePath` 和 `Git.Root` 取哈希。[inspectTaskFile](../internal/agent/task_workspace_reconcile.go) 检查父路径和目标类型，拒绝符号链接、特殊文件和权限失效。普通任务可以记录文件变成目录等内容变化，计划实施仍按已确认版本单独校验。

## 4. 原有八项问题的复核结果

| 审计项 | 当前判断 | 可核对的依据与后续动作 |
| --- | --- | --- |
| 路径纠正后无法完成 | 部分修复 | [同键重试、同工作项同路径显式替代](../internal/storage/file_write_operation_test.go)已覆盖。跨路径纠正仍缺明确关联和无工作项时的处置入口。 |
| 重读无法解除写冲突 | 保护生效，恢复未完成 | [WriteHistory](../internal/gitdiff/history.go) 保留上次写入哈希。仍需区分输入纠正与真实冲突，并处理新 Run 的授权和操作去重。 |
| 目录失效在认领前直接返回 | 已覆盖普通续作 | [目录身份和无效根回归](../internal/agent/task_workspace_reconcile_test.go)验证失败 Run 及模型零调用。旧 Run 首次采用另见 §5.5。 |
| 临时检查失败变成范围失效 | 已覆盖收尾分类 | [收尾回归](../internal/agent/task_checkpoint_finalization_test.go)验证失败分类及基线保留，重试链路见 §6.2。 |
| 范围复核与未知操作互相阻塞 | 已覆盖复核后的状态转换 | [复核回归](../internal/agent/conversation_task_recheck_test.go)覆盖有、无内容变化两种情况。仍要验证最终恢复。 |
| 过期回执用于完成与替代 | 部分修复 | [替代查询](../internal/storage/task_completion_repo.go)已过滤 `evidence_stale=1` 的行。多次写入和最终完成仍可漏检。 |
| 手动复核改写历史 Run | 已有回归断言 | [TestRecheckTaskWorkspaceEstablishesBaselineAfterFirstRunScopeChange](../internal/services/conversation_task_service_test.go) 校验原 Run 的检查点、任务修订、旧请求冲突和新 Run 关联。 |
| 绝对路径与特殊文件 | 已有保护 | [基线持久化测试](../internal/agent/conversation_task_test.go)与[链接检查测试](../internal/agent/task_workspace_reconcile_test.go)已覆盖主要路径，仍保留 Windows Junction 实测。 |

## 5. 剩余修复规格

[TaskComplete](../internal/tools/builtin/workitem_tools.go) 保留原有字段，新增可选的 `correctedOperations`。模型可引用回执 ID 和结果修订，文件指纹、执行身份和预期任务修订由引擎提供。

`workitem` 决定状态与允许动作，`agent` 负责执行和现场核验，`storage` 核对归属并提交事务，`services` 负责参数校验、编排及 DTO 转换。前端按服务端投影展示动作。

### 5.1 P0 区分普通拒绝、范围失效和未知结果

先核对执行身份、实际工作区与当前权限，再判断输入是否可纠正。能在副作用登记前确定的错误，优先由工具守卫直接拒绝。向模型返回稳定的原因码和可行的下一步，例如“目标超出已授权目录，请改用工作区内的相对路径”。不泄露宿主路径，不自动扩大权限。

| 场景 | 工具及持久化行为 | Run 与恢复动作 |
| --- | --- | --- |
| 授权范围外的普通路径、来源不允许使用附加根、只读附加根写入、可提前识别的参数错误 | 登记前拒绝，返回 `ErrToolRejected` 对应的安全工具结果，展示为未执行。不创建写入操作 ID 或待结算失败 | Run 继续。模型修改输入后重新经过守卫，原拒绝本身不阻塞完成 |
| 已登记的 `file_write` 因原文不匹配、路径或参数错误被拒，且可证明写入尚未启动 | 通过 `rejectFileWrite` 和 `ReportToolRejected` 持久化 `failed + not_started=true`、安全原因和操作 ID。不执行后置 Hook | 模型可在本轮重读、纠正。按 §5.2 处理重试、替代或用户处置 |
| 检测到可能覆盖外部修改的写冲突或同目标写入仍在进行 | 保留独立冲突原因、版本和未启动证据，排除普通拒绝的自动重试路径 | 按 §5.3 处理在途结果和用户授权 |
| 主目录身份、项目、绑定、可用性或权限失效，或发现符号链接、Junction、特殊文件 | 保留 `ErrOperationScope`。即使尚未登记操作也必须阻止越界访问 | `scope_changed / workspace_changed`，按 §5.6 恢复 |
| 基线检查超时、临时 I/O 故障、Git 未合并索引 | 保留已验证基线，区分检查错误与工具参数错误 | `temporary_failure / workspace_inspection_failed`，允许稍后重试 |
| 可能已产生副作用但缺少确定结果，或已写入却无法保存证据 | 保留未知边界及 `ErrOperationOutcome` 或 `ErrOperationEvidence` 错误链，禁止补记 `not_started` | 停止执行。结果未知时先核验，不自动重放 |

主目录失效、权限撤回和路径安全检查失败优先于普通参数拒绝。`OpenFileToolPath` 不能仅凭 `ErrWorkspaceRootNotFound` 推断主目录失效。附加根撤销或身份无效时拒绝访问该根，不回退到其他目录。显式授权的单轮完全访问仍按[工程契约 §10.2](../.rule/engineering-contract.md#102-单轮完全访问must)校验，授权到期和撤回沿用 `authorization_expired`、`authorization_revoked`。

以目标写操作为单位判断“未启动”。已开始的前置 Hook 等操作保留自己的结果。进入创建目录、打开可写文件、截断或写入阶段后，不能依赖错误文本推断没有副作用。回执提交失败时禁止向模型返回可安全重试的提示。

纠正输入沿用既有审批、Hook、迭代上限和无进展保护。同一无效请求反复出现时，给出明确原因并按既有策略暂停，不能通过轮换路径试探未授权目录。

### 5.2 P0 操作来源、跨路径纠正与完成请求

**只有当前认领任务的 Run 可以通过 `TaskComplete` 结算，经过复验的历史结果可以作为证据。** 提交完成和 Run 收尾都要检查整个任务的未结算操作。换轮不能清除先前的拒绝、失败或未知结果，历史记录也不授予新 Run 执行权限。

#### 5.2.1 保留每次尝试的来源

[BeginOperation](../internal/storage/task_operation_repo.go) 目前对可信写前拒绝的同键重试会复用操作行。继续按任务与操作键去重，保留逻辑操作 ID。即使复用同一行，仍需独立追溯每次尝试。

| 持久事实 | 必须能回查的内容 |
| --- | --- |
| 逻辑操作 | 所属任务、操作 ID、操作键及版本、目标范围 |
| 每次尝试 | 不可复用的尝试标识、来源 Run、登记修订、工作项归属、工具身份与版本、所用重试授权（若有） |
| 尝试结果 | 对应尝试、结果修订、实际状态、可信未启动标志、受限证据和目标版本 |
| 后续处置 | 谁在何次修订作出决定、涉及哪次拒绝和哪次成功、验证依据及处置结果 |

操作行可以保存最新状态。每次重试、标记过期、接受失败或替代都追加记录，保留先前尝试的来源和证据。可扩展[操作结果历史](../internal/storage/migrations/0019_conversation_tasks.sql)或新增尝试记录。用 `operationId` 与结果修订唯一定位一次已提交的结果。旧数据无法证明来源时标为未知，不用最新 `run_id` 反推。重启后须能查出同一操作在 R1、R2 的两次拒绝，以及后来具体结算的是哪一次。

#### 5.2.2 何时允许模型纠正

| 条件 | 处理 |
| --- | --- |
| 登记前已被守卫拦截 | 直接纠正输入，无操作 ID，不要求模型结算 |
| 同键可信未启动拒绝 | 保留已有重试规则，新尝试成功后按尝试链核对。真实写冲突另见 §5.3 |
| 同路径异键的写前拒绝或已有 Shell 替代 | 保留 `supersededOperationIds` 的适用范围，按当前有效证据判定，不能借此跨路径替代 |
| 跨路径且具有同一非空工作项 | 通过 `correctedOperations` 显式配对，经当前 Run 核验和提交 |
| 跨路径但工作项为空、多个工作项无法唯一归属或无法证明目标关系 | 禁止模型自动配对，按 §5.2.3 交由用户明确处置 |
| 真实执行失败、未知结果或待确认的冲突 | 不进入普通写前拒绝配对。已知失败按既有策略处理，未知结果先核验，冲突按 §5.3 处理 |

建议在 `TaskComplete` 中增加可选的 `correctedOperations`。工具结果或同任务查询提供可引用的操作 ID 和结果修订。下例中 A 是可信的写前拒绝，B 是写入正确目标的成功操作。

```json
{
  "summary": "已将报告写入约定的输出目录",
  "evidence": "已按交付条件重新核验报告的目标和内容",
  "correctedOperations": [
    {
      "rejectedOperationId": "op-A",
      "rejectedResultRevision": 12,
      "replacementOperationId": "op-B",
      "replacementResultRevision": 18
    }
  ]
}
```

服务端逐对校验以下条件。

1. A、B 均为 `file_write`，属于同一会话、任务、工作区身份和同一非空工作项。两个空 ID 不能证明同一归属。不得仅删除[现有查询](../internal/storage/task_completion_repo.go)的路径约束。
2. A 必须是当前待结算的 `failed + not_started=true` 拒绝，有可信未启动回执，尚未被接受、替代或重试成功。B 的成功修订晚于 A 的最近拒绝修订。若 A 已有新尝试，旧关联不能静默指向新结果。
3. B 的规范目标符合已确认的交付条件，仍是该目标最新适用的成功结果，且通过 §5.4 的现场核验。路径相似、模型解释或同任务任意一次成功都不足以证明替代关系。
4. 在写事务内再次确认调用方 Run 仍在运行且持有该任务的执行权，核对预期修订和两端结果。任一关联重复、歧义、失效或与旧字段重叠时整组回滚。通过后将关联、结算决定、证据引用、完成候选、任务修订和检查点原子提交，不修改历史 Run。

#### 5.2.3 无工作项时的用户入口

普通聊天可以直接写文件，无需先创建工作项。[soleInProgressItem](../internal/storage/task_operation_repo.go) 无法确定唯一归属时，不补造工作项，不要求模型通过再次写入来取得配对资格。

[任务卡](../frontend/src/components/TaskDecisionCard.vue)按服务端返回的逐操作动作显示入口。对已登记、无法配对且仍阻塞完成的可信写前拒绝，由 [ProjectRecovery](../internal/workitem/recovery.go) 单独投影“处理写前拒绝”。当前 Run 返回未满足的条件并暂停，等待用户期间不自动续作。无活动 Run 时，卡片展示安全的目标信息、拒绝原因和已有交付证据，按服务端允许动作提供“接受本次失败”“明确重试”或“结束任务”。

“接受本次失败”和“明确重试”通过 [ResolveTaskOperation](../internal/services/conversation_task_service.go) 分别提交 `accepted_failure` 和 `retry_authorized`，结束任务沿用 `EndTask`。服务端复核归属、操作、预期修订和允许动作。接受失败只解除该操作的阻塞，保留原拒绝和用户决定。用户显式继续后，新 Run 可直接复验已有交付物，无需重写。未决副作用不得借此入口被接受或跳过。

#### 5.2.4 完成请求的幂等性

[当前完成表](../internal/storage/migrations/0023_task_recovery.sql)按任务和 Run 限制候选数量。[RecordCompletion](../internal/storage/task_completion_repo.go) 保留每个 Run 至多一个候选的约束，并持久化以下请求信息。

- **请求身份。** 由执行层为逻辑调用提供稳定的 `requestId`，重发复用。以 `(conversationId, taskId, runId, requestId)` 定位请求，前三者取自已认领的执行上下文。不能把新模型调用或另一次续作当成原请求。
- **内容摘要。** 输入包括原始预期修订、`summary`、`evidence`、`supersededOperationIds`、完整 `correctedOperations` 关联对及两端修订、提交时引用的证据标识和版本。先拒绝重复或歧义，再对无序集合稳定排序，按规范化后的内容计算 SHA-256 并持久化为 `requestDigest`。重发使用原请求的版本引用，不能换入最新版本后当成原请求。
- **判定顺序。** 事务内先检查归属和当前执行权，再查请求。相同标识与摘要返回原候选，不再次推进修订或重复结算。同标识不同摘要返回冲突。仅首次提交执行预期修订校验。同一 Run 已有候选时，不同请求返回冲突。幂等记录与首次提交同事务落库。
- **迟到与失效。** 失去执行权后提交一律拒绝，历史结果仅通过有归属校验的查询读取。重发返回的候选不授予完成资格，终态仍要核验最新证据。若收尾时证据失效，保留该轮候选和未完成原因，后续在新 Run 补证。

### 5.3 P0 写冲突分级与一次性重试

[WriteHistory](../internal/gitdiff/history.go) 保护本轮写入后发生的外部修改。[BeginOperation](../internal/storage/task_operation_repo.go) 按任务和操作键跨 Run 去重。先区分当前调用能否安全纠正，再决定是否停止 Run。

| 检测结果 | 当前 Run 可做的事 | 必须保留的保护 |
| --- | --- | --- |
| 局部替换的 `oldText` 为空、不匹配或匹配多处，未触发写冲突且能证明未启动 | 返回原因，允许模型重读、调整匹配上下文并重新提交 | 每次重新准入，不跳过版本检查和审批 |
| 编辑依据已变，但可以核验新版本，且未触发本轮写历史冲突 | 基于最新内容重新生成局部编辑，重新验证目标、版本与预期差异 | 只能应用经当前策略允许且能保护外部修改的新方案。无法保证时停止写入并请求确认 |
| `gitdiff.ErrWriteConflict`、同目标仍在写入，或继续写会覆盖未经确认的修改 | 停止当前 Run 的后续写入，核对在途结果。确定冲突时以独立的 `write_conflict` 停因和失败码收尾 | 不刷新 `WriteHistory.last`，不借改键或重读解锁，不走普通同键重试或[自动续作](../internal/workitem/task_auto_continue.go) |
| 已发起副作用，结果未知 | 先核验结果，无法确定时保留 `needs_review / unknown_effect` | 不视作未启动，不消费新的重写授权来替代核验 |

**真实冲突的恢复顺序**

1. 保存冲突操作及尝试、目标版本、冲突原因和原快照与撤销证据的引用。用户核对现场后可明确允许一次重试、接受已知失败或结束任务。普通“继续”不表示批准覆盖。
2. 确认事务校验用户看到的任务修订（`expectedRevision`），记录决定及批准时的修订（`authorizedRevision`）。授权绑定任务、冲突尝试、工作区身份、规范目标、用户复核的文件版本、获准的编辑内容摘要和工具身份。该决定不继承原 Run 的审批或完全访问。
3. 新 Run 认领后重新验证执行权、权限、工具、审批与 Hook。若修订仅因认领、记录进度或提交检查点而递增，且授权依据未变，复核后可以继续。旧请求不能借此忽略过期修订。目标、操作内容、工具身份或授权范围变化时，停止并重新确认。用户撤回、任务结束或授权已消费后不得沿用。重启后不得凭历史授权再次写入，未执行的重试也需用户重新确认。
4. 在登记重试的同一事务中，核对最新任务状态、活动 Run、授权有效性及未消费状态，一次性消费授权并登记 `retry_of`。同键使用已授权的重试路径。异键需对新方案重新确认并显式关联原冲突，不得借普通 `correctedOperations` 绕过。事务失败时全部回滚，不派发写入。
5. 写入前最后一次比对目标版本。版本再变时拒绝写入，记录未启动事实，已消费的授权不自动恢复。成功后按关联回执结算原冲突。若结果未知，先核验再决定下一步。接受失败或重试成功后仍须验证交付条件。

### 5.4 P0 最新有效回执与完成证据

[工作区检查](../internal/agent/task_workspace_reconcile.go)和[替代查询](../internal/storage/task_completion_repo.go)按结果修订判断回执的适用性。替代、`TaskComplete` 和终态复核遵循以下原则。

1. **先确定版本，再判断有效性。** 按任务、工作区身份和平台等价的规范相对路径确定目标，按持久化结果修订选取影响该目标的最新写入。不能按登记时间、行号或过滤过期记录后的成功列表选取。结果顺序不明时先核验。未启动拒绝不改变文件版本，但仍需按 §5.2 处置。
2. **失效不回退。** 同一路径先后写入 B、C 后，如 C 对应的文件被删除或修改，C 已失效，B 也不能重新取得资格。保留历史和操作去重约束。新核验可以产生独立的当前证据，不得把过期回执改回有效或据此授权重写。
3. **跨轮复用需重新核验。** 历史成功结果只要仍是最新适用版本、未过期、来源可追溯且满足 §5.2 的关联条件，当前持有执行权的 Run 就可以在现场复验后引用。启动新 Run 本身既不使回执失效，也不使其恢复有效。
4. **按交付条件核验。** 由任务和工作项已确认的目标确定所需路径与条件。引擎通过当前获准的只读能力核对存在性、类型、内容指纹及适用的验收项，记录来源和版本。不得因模型省略文件引用而跳过核验。仅重读、重建基线或模型声称“已核验”均不足以证明完成。

**三轮示例。** 同一工作项中，R1 在路径 A 写入前被拒，R2 在正确路径 B 写入成功后中断。R3 认领同一任务并确认 B 仍满足交付条件，可以显式关联 R1 的拒绝与 R2 的成功并完成，无需再次写 B。若 B 已被覆盖、回执已过期或副作用尚未核验，R3 不得使用该关联。R1、R2 都不能再提交结算。

| 交付条件 | 现场变化 | 完成判定 |
| --- | --- | --- |
| 指定文件必须存在并满足内容要求 | 文件已删除，或当前内容与要求不符 | 拒绝完成，说明缺失的交付物或验证项，不自动恢复文件 |
| 当前版本仍满足内容要求 | 文件被外部修改后，已取得针对新版本的可信验证结果 | 可引用新证据，旧写入回执仍保留过期状态 |
| 用户要求删除文件 | 经授权核验，确认目标已不存在且没有未决操作 | 按删除条件验收，不要求重新创建文件 |
| 文件与本次完成条件无关 | 仅存在历史过期回执 | 不据此阻塞其他交付，仍核对适用条件和未决操作 |

**修订与两次核验。** 每个事务在自己的最新一致快照上检查执行权和预期修订。任务修订用于发现并发修改，授权和完成资格分别取决于授权依据与证据版本。不能要求不同事务的任务修订号始终相等。

| 时点 | 必须验证的事实 | 变化后的处理 |
| --- | --- | --- |
| 首次提交 `TaskComplete` | 收集本次交付的可信证据。在事务内复核活动 Run、预期修订、未结算操作、关联和证据引用 | 请求修订已过期或证据不符时，拒绝候选，整组回滚，返回具体待纠正项 |
| 候选提交后 | 保存候选提交修订和依赖的操作结果、文件版本、验证项 | 候选自身推进修订是正常行为。其他修订发生后重新核对依赖，不沿用旧快照 |
| Run 收尾 | 收尾前重新核验现场，终态事务读取最新任务修订，核对工作项、操作、替代关系和适用证据 | 若采集后修订又变，重新取得一致证据或保持未完成。若文件已失效或结果未知，保留原候选和原因，禁止写入 `completed` |

SQLite 事务只保证数据库内的一致性。外部文件不受数据库锁保护，须在验收时重新核对目标身份与版本。无法确认时不得推定成功。临时检查故障按 §3 保留已验证基线。

### 5.5 旧执行首次采用（P1）与历史检查点兼容（P2）

[adoptLegacyTask](../internal/storage/task_continuation_repo.go) 对有可核验目录身份的已绑定历史执行建立来源检查点。[服务回归](../internal/services/conversation_task_service_test.go)分别覆盖已绑定和未绑定两种情况。

| 来源与持久状态 | 处理方案 |
| --- | --- |
| 正常首轮已有检查点，`BaselineDigest` 为空 | 保留 `8c445e0` 的修复。核验通过后建立首份基线，不要求先有旧摘要。 |
| 已绑定目录，用户首次显式采用可证明归属、没有未决副作用的旧 Run | P1。在模型、工具和执行型 Hook 调用前建立初始检查点。以本次核验时的现场为起点，记录来源及采集时点，不把当前基线当成旧 Run 的历史快照。 |
| 未绑定会话采用旧 Run | 保留现有行为。不要求目录摘要，不回退到应用默认目录。 |
| 已有任务没有检查点、引用丢失或数据损坏 | P2。区分无引用、引用不存在和内容无效。仅经显式复核、来源与证据可核验后追加恢复记录。无法证明时保持阻塞，说明原因并提供可行的处理动作。 |

首次采用前核对原始请求、会话、项目、目录模式、有效路径、身份及可用的历史证据。采用事务中复核归属，原子提交来源关联、任务和工作项修订、初始检查点及适用的续作记录。重复采用返回既有归属，不创建第二份任务或重复执行。事务回滚不得留下无主的检查点或已启动操作。

若旧清单存在无法确认结果的已开始操作，先保存待核验事实并阻止执行，核验后再完成启动复核。缺少历史身份或来源证据时不据当前路径推定旧授权，不从标题、时间或最近一次执行猜测归属。保留原 Run、原清单 ID 和历史修订。

### 5.6 P1 保留范围主码，增加可选子原因

按[工程契约 §5.7](../.rule/engineering-contract.md#57-会话任务与续作must)，真实范围失效继续使用 `stopReason=scope_changed`、`failureCode=workspace_changed`。建议在持久化失败记录及查询结果中兼容增加可选 `scopeReason`，不替换现有主码。

```json
{
  "stopReason": "scope_changed",
  "failureCode": "workspace_changed",
  "scopeReason": "workspace_identity_changed"
}
```

| 子原因 | [ProjectRecovery](../internal/workitem/recovery.go) 应给出的动作 |
| --- | --- |
| `workspace_identity_changed` | 提示恢复原目录后复核，不能自动接受同路径的新目录 |
| `workspace_binding_changed` | 提示原任务不能切换到新绑定，提供结束原任务和新建任务的入口，隐藏无效复核 |
| `workspace_unavailable` | 提示恢复目录可用性后复核 |
| `workspace_permission_changed` | 提示恢复访问权限后复核，不继承旧授权 |
| 旧数据无子原因 | 保留原主码，按当前任务和可核验事实给出兼容动作，不猜测具体原因 |

用类型化错误和 `errors.Is`、`errors.As` 传递原因。服务端核对当前任务修订与最近尝试的归属，避免将历史失败原因套到已恢复的任务。前端只消费 `recovery.primaryAction`、`allowedActions` 等投影，不解析错误文本，不自行放行。复核后若仍有未知操作，优先展示操作核验。

## 6. 测试矩阵

### 6.1 保留现有保护，更新旧分类断言

| 测试 | 调整要求 |
| --- | --- |
| [TestFileWriteTaskCompletion](../internal/agent/file_write_rejection_test.go)、[TestTaskRejectedFileWriteDoesNotBlockCompletionOrRunPostHook](../internal/agent/task_rejected_tool_test.go) | 保留同路径纠正、显式替代、拒绝后不执行后置 Hook 和最终 `completed` 断言。 |
| [TestFileWriteRejectionSupersedeRequiresSameItemAndPath](../internal/storage/file_write_operation_test.go) | 保留原字段对无关路径、不同工作项和过期成功的拒绝。跨路径成功必须另走 §5.2 的显式关联。 |
| [TestFileWritePathErrorsAreRejected、TestFileWriteManagedEdit、TestWriteConflictStopsInsteadOfRereadRetry](../internal/tools/builtin/write_tools_test.go) | 分开测试普通输入错误与真实范围失效。调整普通越界和写冲突的错误类型断言，保留重读后不能覆盖外部修改的断言。 |
| [TestAdditionalRootReadToolsAndWriteBoundaries](../internal/tools/builtin/additional_roots_test.go) | 更新只读附加根写入的拒绝分类，保留只读边界、来源限制、目标文件未变和安全路径检查。 |
| [TestTaskContinuationUsesDurableFactsAndDoesNotReplayFileWrite](../internal/agent/conversation_task_test.go) | 区分“已重读且新版本满足条件”和“模型声称内容一致”。保留续作幂等、原始回执可查及文件未被重放的断言。 |
| [TestTaskContinuationWorkspaceIdentityChangeFailsRunBeforeModel、TestTaskContinuationReconcilesExternalFileChangeBeforeModel](../internal/agent/task_workspace_reconcile_test.go) | 目录替换时在模型调用前停止，内容变化时先提交协调记录再调用模型。 |
| [TestTaskFinalizationCaptureTimeoutPreservesTemporaryClassification](../internal/agent/task_checkpoint_finalization_test.go)、[TestConversationTaskTerminalPreservesLastVerifiedBaselineWhenScopeChanged](../internal/storage/conversation_task_repo_test.go) | 保留临时错误分类、历史基线及原尝试停因的断言。 |
| [TestRecheckTaskWorkspaceEstablishesBaselineAfterFirstRunScopeChange](../internal/services/conversation_task_service_test.go) | 保留首轮空摘要复核成功、复核零模型调用、历史 Run 不变和下一轮引用新检查点的断言。 |

### 6.2 新增或扩展回归

分类、转换和投影用纯单元测试。需要验证事务、重启或真实执行序列时，使用隔离 `WALLE_DATA_DIR`、临时 Git 与非 Git 项目、本地模拟模型及 SQLite，通过公开入口执行。将 §2.2、§2.3 的隔离用例转为固定回归，分别断言应保留的行为和修复后的结果。

| 场景 | 必须验证的结果 |
| --- | --- |
| 普通 `file_read`、`dir_list`、`grep` 请求授权根外的路径，再改成合法路径 | 模型收到可纠正的拒绝结果，可以继续调用。无越权读取，无 `workspace_changed`。 |
| `file_write` 登记前与登记后分别被拒绝 | 前者不创建待结算写入，可直接改为合法路径。后者有可信 `not_started` 回执和操作 ID。两者均不改文件、不执行后置 Hook。缺少可信回执时禁止降级。 |
| 同工作项 A 被拒绝，改写 B 成功 | 显式指定操作 ID 及对应结果修订，复验 B 后可以结算并完成。只提供 A 或解释文本不能结算。 |
| 跨三个 Run 结算历史拒绝 | R1 的 A 被拒，R2 写入 B 成功后中断，R3 复验 B 并显式结算 A。同路径异键和跨路径各测一次，B 只写一次。B 已过期、已被取代或 A 仍未结算时均不得完成。 |
| 同键连续两次被拒 | R1、R2 复用同一操作 ID 时，重启后两次尝试的来源 Run、结果修订和原始证据均可查。引用第一次拒绝的迟到请求不能结算第二次。 |
| 普通聊天没有工作项 | 登记前输错路径可当轮纠正。已登记却无法配对时显示用户处置入口。接受失败后必须独立核验 B 才可完成，不重写 B。取消、过期修订和重复处置均无额外副作用。 |
| 伪造或过期关联 | 跨会话、跨任务、跨工作项、空工作项、成功早于拒绝、无关目标、重复关联、真实失败或未知结果均不能跨路径替代。混合有效和无效关联时整组回滚。 |
| 同一路径 A 拒绝、B 成功、C 成功，随后删除或修改文件 | 即使只有 C 被显式标为过期，也不能使用 B 结算 A。再次续作和重启后判定相同。 |
| 必需交付物丢失、恢复或再次改变 | 删除后不重读直接提交必须失败。重新核验合格的新版本后可完成。提交候选后、终态前再改变文件，任务不能完成。另测以删除为目标及无关文件变化。 |
| 原文不匹配与真实写冲突 | 前者重读后可当轮修正。后者同 Run 重读不解锁，未获授权不能重写。同键、异键分别测试一次授权、登记、结算及最终完成。 |
| 修订推进与授权失效 | 认领和进度修订不应单独使授权作废。目标版本、写入方案或工具身份变化时旧授权不可消费。授权撤回或已消费时，迟到请求不能执行。 |
| 候选与终态修订不同 | 候选自身推进修订后，依赖未变时正常完成。期间插入新的未决操作、改变工作项或使文件失效时，终态不得使用旧候选直接完成。 |
| 已绑定与未绑定旧 Run 首次采用 | 绑定目录身份一致时，首次启动前已有可验证基线，不多出失败 Run。未绑定不借用默认目录。重复采用保持同一任务。身份失效、证据不足和未知副作用不放行。 |
| 范围失效与内容变化 | 替换主目录或改变绑定时，模型、工具和执行型 Hook 调用次数均为零。内容与 Git 变化时先同步、再读取，不重放写入。符号链接、Junction、特殊文件仍阻断。 |
| 启动或收尾阶段一次性超时、持续超时 | 保留原基线及回执引用，持久化 `temporary_failure / workspace_inspection_failed`。持续失败不改成范围失效，故障消失后能显式重试成功。 |
| 范围复核与未知操作并存 | 目录未恢复时继续阻塞。复核成功后进入 `unknown_effect`，重启仍需核验。分别验证已生效、未生效和明确重试的后续处理，直至任务完成或用户结束。 |
| 旧任务已有检查点但摘要为空、完全无检查点、引用损坏 | 分别执行 §5.5，验证不会绕过身份校验、伪造历史或无限重复无效复核。 |
| 前端决策卡和恢复动作 | 覆盖旧主码、可选子原因、已知写前拒绝、冲突、过期证据和未知结果。前端只展示当前修订允许的动作，刷新、并发点击和迟到事件不恢复旧权限。 |

Engine 用例核对工具调用顺序、实际写入次数、磁盘内容、操作结果修订、任务终态及恢复动作。模型轮次取决于工具编排，不以固定调用次数代替这些断言。对禁止派发的场景显式断言零调用。

### 6.3 并发验收

在隔离的 Engine 与 SQLite 集成环境中，用同步屏障控制预检、认领和写事务的顺序，交换先后顺序各跑一次。将需要让出执行权的暂停点放在写事务开始之前，避免持锁等待另一个写事务。记录请求标识、任务修订、Run、操作尝试、结果修订和检查点。每组结束后重启回读，核对返回结果、实际写入次数和恢复动作。

#### 6.3.1 两个请求同时结算同一条拒绝记录（§5.2，W3、W10）

同一活动 Run 中，准备尚未结算的可信写前拒绝 A 和符合条件的成功写入 B。让两个 `TaskComplete` 请求基于相同任务修订同时提交。

- **相同请求重发。** 使用同一请求标识，内容相同或只调整无序集合的排列。两次返回同一候选，只新增一条 A 的替代决定、一个完成候选和一个对应检查点。任务修订只推进一次。
- **相同标识但内容改变。** 保持正文不变，分别更换 `supersededOperationIds`、替代操作 ID、结果修订和证据版本。每次都应返回冲突，原候选和关联不变。
- **不同关联竞争。** 使用不同请求标识，分别提交 A → B 和 A → C。B、C 须在同一初始快照中分别具备替代资格。只有先提交的事务能结算 A，另一请求返回冲突，附带的其他替代项也一并回滚。

#### 6.3.2 两个 Run 竞争消费同一次写冲突重试授权（§5.3，W2、W3、W10）

用户核对目标版本后，对冲突操作 A 只授权重试一次。让两个不同请求标识的续作请求携带同一任务修订，同时尝试认领任务。分别观察认领和重试登记两个事务。

- **并发认领。** 最多一个 Run 获得执行权。认领推进任务修订，但不消费授权。目标及授权依据未变且准入通过时，登记一条 `retry_of=A` 的重试记录，实际写入一次。另一请求不得派发模型、工具或执行型 Hook。
- **旧 Run 迟到。** 在旧 Run 登记前暂停请求，待其结束并由新 Run 认领后恢复。旧请求即使先到也应被拒绝。未消费的用户决定只有在新 Run 重新准入、复核确认仍有效时方可使用，不沿用旧 Run 的审批。
- **目标再次变化。** 在认领后、登记前改变版本，旧授权失效。另测在登记后、写入前改变版本，禁止覆盖，已消费授权不能复活。
- **中断恢复。** 登记事务提交前中断，授权消费和重试登记一起回滚。重启后不得自动沿用未消费的授权。提交后若已发起写入但未保存确定结果，保留已消费状态并进入待核验。重发请求不得重复写入。

#### 6.3.3 `TaskComplete` 提交与必需文件证据过期并发（§5.4，W5、W8）

任务要求交付文件保持已核验版本。让 `TaskComplete` 读取该版本的证据，在下列两个时点分别从外部删除文件或改成不符合要求的内容。

- **证据先过期。** 先提交过期标记和新修订，再放行基于旧修订的完成请求。拒绝完成，回滚该请求中的全部替代决定，不写入完成候选，不覆盖最新检查点。
- **候选先提交。** 在候选提交后、Run 终态复核前使证据失效。保留候选和失效原因，终态事务不得将任务置为 `completed`。重启后仍不能引用旧回执完成。取得符合交付条件的新证据，并通过声明和终态两次核验后，任务才可完成。

#### 6.3.4 旧 Run 迟到完成与新 Run 结算竞争（§5.2，W1、W3、W10）

用以下两组时序验证执行权。对照组复用同一任务、合法的 A → B 关联和有效证据，只更换实际调用的 Run 身份。不能因 B 尚不存在、关联无效或请求修订过期就认定执行权校验已通过。

1. **旧请求先通过预检。** 在 R1 仍有执行权、A 和 B 都已存在时，让 R1 的 `TaskComplete` 通过预检，暂停在写事务开始前。结束 R1，让 R2 认领并复验 B。分别让 R1 的迟到请求先提交、R2 的有效请求先提交，验证两种顺序。
2. **旧 Run 在换轮后发起请求。** R1 拒绝 A 后结束，R2 成功写入 B。用 R2 当前修订及同一组有效关联，分别从已结束的 R1 和当前活动的 R2 调用。另测 A、B 均由 R2 产生，R1 也不得结算。

**通过条件。** R1 在写事务中因失去执行权被拒，不能生成候选、消费授权、更新任务修订或推进检查点。只有 R2 能写入一次。重启后可分别追溯 A、B 的来源 Run、尝试和结果修订，结算者为 R2。R1 的历史检查点与修订不变。

## 7. 发布验收门槛

### 7.1 P0 功能验收

- [ ] 普通输入错误可当轮纠正，登记前拒绝不留下待结算操作。真实范围失效、未知结果及证据保存失败不会落入普通重试路径。
- [ ] 跨路径纠正能明确关联两次尝试。没有工作项时用户可以处置已知失败，交付物仍须独立核验。
- [ ] 只有持有执行权的 Run 可复验并引用历史回执。跨三轮结算无需重写，旧 Run 不得越权提交。重启后能追溯同键重试的每次来源、结果和结算决定。
- [ ] `TaskComplete` 重发按请求身份与内容摘要判定。替代 ID、关联或证据版本发生变化时不能误返回成功。
- [ ] 真实冲突须明确授权。仅因认领与进度更新而推进修订时，合法授权仍可复核使用，执行条件改变时重新确认。消费授权与登记重试原子提交。
- [ ] 声明和终态各自复核最新事实。正常修订推进不阻塞完成，过期、被取代、缺失或无法核验的必需证据不能证明完成。

### 7.2 工程检查与 Windows 原生验收

- [ ] 通过状态机、SQLite、Engine 和服务层回归，按 §6.2 记录本次发布涉及的用例结果。分期实施的用例注明未实施，不计入已通过项。
- [ ] §6.3 四项并发验收全部通过。保存不同提交顺序及重启回读结果，覆盖同一请求标识下更改参数、预检后失去执行权、一次性授权消费及候选提交后证据失效。
- [ ] `gofmt -l` 对变更 Go 文件无输出。`go build ./...`、`go vet ./...`、`go test ./internal/...` 全部通过。
- [ ] `npm --prefix frontend run build` 和 `npm --prefix frontend test` 通过，覆盖[恢复投影展示](../frontend/src/composables/taskPresentation.test.ts)、[任务决策卡](../frontend/src/components/TaskDecisionCard.test.ts)和[工作区通知](../frontend/src/components/TaskWorkspaceNotice.test.ts)。
- [ ] 如涉及平台相关代码，`scripts/build.sh` 全部目标平台产物构建成功。
- [ ] 按 [M7 §6.1](m7-work-items.md#61-windows-真机验收) 使用待发布提交构建的原生 Windows EXE，**逐项执行 W1–W12**。下表列出本次复验重点，完整步骤与通过标准以 M7 为准。

| 编号 | 本次重点 |
| --- | --- |
| W1–W4 | 显式继续不重放、中断边界、未知结果、并发与幂等、任务归属及历史修订 |
| W5–W6 | 文件和 Git 同步、目录替换、临时检查失败、审批与授权变化，以及计划、Goal 和自动化隔离 |
| W7 | 旧库升级、已绑定与未绑定旧执行采用、关闭诊断、重启后证据回查 |
| W8–W10 | 收尾证据复验、供应商错误投影、当轮输入纠正、无工作项处置、冲突重试与跨三轮结算 |
| W11–W12 | 输入区按服务端资格展示动作，普通“继续”不隐式绑定任务 |

每项记录提交与 EXE 标识、Windows 版本及架构、环境、复现步骤、任务和 Run 标识、相关检查点或操作、预期与实际结果。注明失败或跳过原因，未执行项不得记为通过。此前 W5 的单场景记录不能替代本次整套验收。

## 8. 上线与回滚

1. **先落实 P0。** §5.1–§5.4 一起验收。发布前同步修订 [M7 §5 及 W10](m7-work-items.md) 和 `TaskComplete` 工具说明，注明同键重试保留尝试历史、旧字段仍限制同路径、跨路径关联需指明结果修订，并说明无工作项处置流程。保留原有负例。
2. **安排 P1 和 P2。** 已绑定旧执行首次采用建议与 P0 同批交付。若此问题导致 W7 失败，须先修复并复验，不能按优先级豁免。范围子原因可独立发布，需兼容无子原因的旧数据。已有任务缺失检查点的修复单独验证来源与可恢复性。
3. **按契约演进。** 在 [0035](../internal/storage/migrations/0035_task_workspace_reconciliation.sql) 之上追加 [0036](../internal/storage/migrations/0036_task_operation_attempts_and_completion_requests.sql) 与 [0037](../internal/storage/migrations/0037_task_evidence_and_conflicts.sql)。尝试来源、结果关联、完成请求摘要、授权消费和证据版本所需的新结构通过追加迁移建立。实施前确认可用编号，禁止修改已应用迁移。旧记录缺少可验证的请求摘要时不得仅凭文本一致认定幂等。任务通知仅在提交后触发回查。服务方法签名或 DTO 变化时运行 `wails3 generate bindings -ts -d frontend/bindings ./...`，不手改绑定。
4. **限制恢复数据。** 只保存核验所需的受限标识、工作区相对路径、修订、哈希和安全摘要。对拒绝的外部目标不保存宿主绝对路径。禁止把文件正文、凭据或原始工具参数写入恢复记录。
5. **验证回滚。** 先停用新增入口，禁止回退后把未结算或未知操作视作成功。旧程序使用与之兼容的迁移前备份。保留升级后的数据及对应程序以回查历史 Run、拒绝与重试、协调记录、过期回执、结算决定和完成证据。回滚不恢复旧审批，不触发重放。

## 9. 参考资料

- [M7 会话任务与续作](m7-work-items.md)及[原生验收场景](m7-work-items.md#61-windows-真机验收)
- [项目、会话工作区与右侧分栏设计](workspace-design.md)与[任务与执行过程设计](task-runtime-redesign.md)
- [工程契约 §5.7 会话任务与续作](../.rule/engineering-contract.md#57-会话任务与续作must)、[§8.4 会话任务续作验收](../.rule/engineering-contract.md#84-会话任务续作验收must)、[§10.1 安全红线](../.rule/engineering-contract.md#101-禁令must-not)
