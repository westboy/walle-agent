# 会话任务工作区范围失效修复：现状审计与剩余方案

> **发布结论** 暂不建议发布。普通路径拒绝和写冲突可能让任务无法完成，已失效的文件证据又可能让任务错误完成。
>
> **审计基线** 2026-12-16，`main@6d04d0f`。`8c445e0` 修复首轮空摘要，`58683ce` 更新工程契约，`6d04d0f` 摘取工作区协调能力。`feat/task-workspace-reconciliation` 仅供追溯。
>
> **适用范围** 普通会话任务及用户显式采用的旧执行。§2–§4 记录现状，§5–§8 是待实施方案与验收要求。计划、Goal、自动化和单轮完全访问保留各自的准入与授权边界。

## 1. 发布决策

本次审计有两个独立的验收目标。用户纠正输入并满足完成条件后，原任务应能进入 `completed`。当交付物已失效且没有新的有效证据时，即便 Run 成功、模型提交了 `TaskComplete`，任务也不能完成。

| 实施优先级 | 待解决的问题 | 发布条件 |
| --- | --- | --- |
| P0 | 普通路径拒绝被升级为工作区失效 | 模型可纠正输入，越界操作不执行，真实范围失效仍阻断。见 §5.1 |
| P0 | 从错误路径 A 改到 B 后，A 的拒绝无法结算 | 用一对可核验的操作 ID 结算，拒绝用无关成功记录抵消失败。见 §5.2 |
| P0 | 写冲突换到新 Run 后仍受旧操作键阻塞 | 用户明确决定后能安全重试、结算并完成，外部修改受保护。见 §5.3 |
| P0 | 文件被删除后仍能凭旧证据完成 | 声明完成和 Run 收尾均核验当前适用的交付证据。见 §5.4 |
| P0 | 同一路径的最新回执过期后，较早的回执仍能结算失败 | 最新结果失效后不得回退到旧成功记录。见 §5.4 |
| P1 | 已绑定目录的旧 Run 首次采用时没有检查点 | 建议与 P0 同批修复，按 W7 验证正常采用流程。见 §5.5 |
| P1 | 缺少可区分的范围失效原因 | 保留 `workspace_changed` 主码，由领域层按子原因给出恢复动作。见 §5.6 |
| P2 | 已有任务的历史检查点缺失或损坏 | 提供可审计的兼容处理，证据不足时保持阻塞。见 §5.5 |

P0 五项须同时通过。表中优先级表示实施顺序，区别于上次审计的缺陷严重程度。所有涉及会话任务续作的发布仍须通过[工程契约 §8.4](../.rule/engineering-contract.md#84-会话任务续作验收must)及本文 §7 的验收。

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

### 2.2 本轮审计复现的四个问题

以下结果来自 `6d04d0f` 上的临时 Go 测试，使用隔离 SQLite 数据库。涉及模型的场景使用模拟模型。临时用例验证了缺陷存在，尚未作为修复后的回归用例入库。

| 验证层次 | 复现步骤 | 实际结果 | 修复后的期望 |
| --- | --- | --- | --- |
| Engine 与 SQLite | 首轮成功写入 `receipt.txt`，外部删除文件。续作不重新读取，模型声称内容一致并提交完成。 | `EvidenceStale=true`，任务仍为 `completed` | 要求文件存在的任务保持未完成，直到取得满足条件的新证据。 |
| SQLite 仓储 | 同一路径依次产生拒绝 A、成功 B、成功 C。模拟文件删除后的协调，只把 C 标为过期，再请求替代 A。 | B 仍能使 A 被结算 | B 和 C 均不能证明当前内容有效。 |
| SQLite 仓储 | 按当前写冲突路径保存 `failed` 且 `not_started=false` 的回执，任务恢复为可继续后，在新 Run 以同键发起操作。 | `BeginOperation` 返回 `ErrTaskOperationDuplicate` | 未授权重放仍被阻止，用户明确授权并重新准入后允许一次合法重试。 |
| Service、Engine 与 SQLite | 对已绑定目录的历史 Run 调用 `ContinueLegacyTask`，项目、路径及目录身份未变。 | 新 Run 的入口检查点为空，Run 以 `scope_changed / workspace_changed` 失败，任务进入 `needs_review`。收尾才写出检查点。 | 首次采用在启动前建立经核验的初始基线，目录未变时不产生范围失败。 |

## 3. 已落地能力及边界

- **准入与内容协调。** [Engine](../internal/agent/engine.go) 在普通续作认领后、模型调用前核对任务归属、项目、绑定与目录身份。已绑定任务的目录被替换或不可用时，保留任务原范围并记录失败 Run。相关文件、Git 分支、HEAD、暂存区及未跟踪状态的变化由 [ReconcileWorkspace](../internal/storage/task_workspace_reconciliation_repo.go) 原子记录。事务更新过期标志、检查点、任务修订和活动 Run，提交后发布通知并回读任务事实。协调本身不改写文件。[taskResumeText](../internal/agent/conversation_task.go) 提醒模型先读取当前文件，提示本身不构成完成证据。
- **临时检查失败。** 启动检查超时、Git 索引未合并或临时 I/O 错误按 `temporary_failure / workspace_inspection_failed` 处理。启动检查已失败时跳过收尾重采。收尾采集失败时通过 `preservedTaskCheckpointInput` 沿用已验证的基线和回执引用。已有测试覆盖收尾采集超时、基线超限及未合并索引，一次性和持续超时的完整重试过程仍须补测。
- **手动复核与未知结果。** 手动复核要求没有活动 Run，检查任务修订和来源归属，追加检查点和协调记录，更新任务修订及受影响的回执，保留历史 Run 的检查点引用和修订。目录复核通过后若仍有未知副作用，[领域策略](../internal/workitem/reconciliation.go) 将任务保持在 `needs_review` 并转为 `unknown_effect`。现有测试已验证这一步，后续核验、重启与完成还需串联验证。
- **基线与路径安全。** [taskCheckpointBaseline](../internal/agent/conversation_task.go) 对新基线的 `WorkspacePath` 和 `Git.Root` 取哈希。[inspectTaskFile](../internal/agent/task_workspace_reconcile.go) 检查父路径和目标类型，拒绝符号链接、特殊文件和权限失效。普通任务可以记录文件变成目录等内容变化，计划实施仍按已确认版本单独校验。

## 4. 原有八项问题的复核结果

| 审计项 | 当前判断 | 可核对的依据与后续动作 |
| --- | --- | --- |
| 路径纠正后无法完成 | 部分修复 | [同键重试、同工作项同路径显式替代](../internal/storage/file_write_operation_test.go)已覆盖。跨路径纠正仍缺明确关联。 |
| 重读无法解除写冲突 | 保护生效，恢复未完成 | [WriteHistory](../internal/gitdiff/history.go) 保留上次写入哈希。仍需解决新 Run 的授权与持久化操作键。 |
| 目录失效在认领前直接返回 | 已覆盖普通续作 | [目录身份和无效根回归](../internal/agent/task_workspace_reconcile_test.go)验证失败 Run 及模型零调用。旧 Run 首次采用另见 §5.5。 |
| 临时检查失败变成范围失效 | 已覆盖收尾分类 | [收尾回归](../internal/agent/task_checkpoint_finalization_test.go)验证失败分类及基线保留，重试链路见 §6.2。 |
| 范围复核与未知操作互相阻塞 | 已覆盖复核后的状态转换 | [复核回归](../internal/agent/conversation_task_recheck_test.go)覆盖有、无内容变化两种情况。仍要验证最终恢复。 |
| 过期回执用于完成与替代 | 部分修复 | [替代查询](../internal/storage/task_completion_repo.go)已过滤 `evidence_stale=1` 的行。多次写入和最终完成仍可漏检。 |
| 手动复核改写历史 Run | 已有回归断言 | [TestRecheckTaskWorkspaceEstablishesBaselineAfterFirstRunScopeChange](../internal/services/conversation_task_service_test.go) 校验原 Run 的检查点、任务修订、旧请求冲突和新 Run 关联。 |
| 绝对路径与特殊文件 | 已有保护 | [基线持久化测试](../internal/agent/conversation_task_test.go)与[链接检查测试](../internal/agent/task_workspace_reconcile_test.go)已覆盖主要路径，仍保留 Windows Junction 实测。 |

## 5. 剩余修复规格

以下字段和动作属于设计提案。实现时由 `workitem` 决定允许的转换，`agent` 负责执行与现场核验，`storage` 负责归属校验和事务，`services` 负责参数校验、编排及 DTO 转换。新增行为须遵守[工程契约 §5.7](../.rule/engineering-contract.md#57-会话任务与续作must)。

### 5.1 P0 区分普通拒绝、范围失效和未知结果

先核对实际目录、权限和操作所处阶段，再分类。不能只凭“打开失败”或“尚未写入文件”决定是否交给模型重试。

| 场景 | 工具及持久化行为 | Run 与恢复动作 |
| --- | --- | --- |
| 普通只读请求超出授权根、来源不允许使用附加根，或在登记前拦截对只读附加根的写入 | 返回 `ErrToolRejected` 对应的安全工具结果，标记未执行。没有操作 ID，不创建待结算写入或虚构回执 | Run 继续，允许模型纠正输入，不扩大授权 |
| 已登记的 `file_write` 因参数有误、路径不在允许范围、原文不可读或不匹配而拒绝，且可证明写入尚未启动 | 通过 `rejectFileWrite` 和 `ReportToolRejected` 写入 `failed + not_started=true`、安全原因及操作 ID。不执行后置 Hook | 允许同键重试或按 §5.2 结算，不产生 `workspace_changed` |
| 写入前发现冲突 | 保留独立的冲突原因和未启动证据，排除普通拒绝的自动重试路径 | 按 §5.3 停止当前 Run，等待用户决定 |
| 主目录身份、项目、绑定、可用性或权限失效，或发现符号链接、Junction、特殊文件 | 保留 `ErrOperationScope`。即使尚未登记操作也必须阻止越界访问 | `scope_changed / workspace_changed`，按 §5.6 恢复 |
| 基线检查超时、临时 I/O 故障、Git 未合并索引 | 保留已验证基线，区分检查错误与工具参数错误 | `temporary_failure / workspace_inspection_failed`，允许稍后重试 |
| 可能已产生副作用但缺少确定结果，或已写入却无法保存证据 | 保留未知边界及 `ErrOperationOutcome` 或 `ErrOperationEvidence` 错误链，禁止补记 `not_started` | 停止执行。结果未知时先核验，不自动重放 |

主目录失效、权限撤回和路径安全检查失败优先于普通参数拒绝。`OpenFileToolPath` 不能仅凭 `ErrWorkspaceRootNotFound` 推断主目录失效。附加根撤销或身份无效时拒绝访问该根，不回退到其他目录。显式授权的单轮完全访问仍按[工程契约 §10.2](../.rule/engineering-contract.md#102-单轮完全访问must)校验，授权到期和撤回沿用 `authorization_expired`、`authorization_revoked`。

以目标写操作为单位判断“未启动”。已开始的前置 Hook 等操作保留自己的结果。进入创建目录、打开可写文件、截断或写入阶段后，不能依赖错误文本推断没有副作用。回执提交失败时禁止向模型返回可安全重试的提示。

### 5.2 P0 跨路径纠正必须关联两条操作记录

[现有替代查询](../internal/storage/task_completion_repo.go)要求文件目标路径非空且相同、成功回执晚于拒绝，并用 `COALESCE` 比较工作项 ID。两个空 ID 也会被判为相同，因此不能只删除路径约束。保留 `supersededOperationIds` 的同路径写入和 Shell 结算语义，跨路径纠正另用显式关联。

建议给 [TaskComplete](../internal/tools/builtin/workitem_tools.go) 增加可选的 `correctedOperations`。下例中，A 是已登记的拒绝，B 是写入正确目标的成功操作。

```json
{
  "summary": "已将报告写入约定的输出目录",
  "evidence": "已重新核验报告的目标路径和内容",
  "correctedOperations": [
    {
      "rejectedOperationId": "op-A",
      "replacementOperationId": "op-B"
    }
  ]
}
```

工具结果或同任务的持久查询需提供可引用的操作 ID。模型声明关联和理由，服务端依据持久记录判定。仅有 `evidence` 文本、拒绝 ID 或路径相似性均不足以结算。

1. **校验归属。** 当前 Run 必须持有该任务执行权。A、B 必须都是 `file_write`，属于同一会话、任务和工作区，且具有相同的非空工作项 ID。[soleInProgressItem](../internal/storage/task_operation_repo.go) 无法确定唯一归属时，禁止跨路径配对。允许用户明确处理已知失败，再独立验证交付物。
2. **校验拒绝。** A 必须是可纠正的可信写前拒绝，尚未接受、替代或重试成功。真实失败、结果未知、待执行、冲突待确认均不适用。登记前拦截没有 A，完成时无需结算。旧数据缺少可信标志时不得根据文案补造。
3. **校验替代。** B 的实际成功修订须晚于 A 的最近拒绝修订，按 `conversation_task_operation_resolutions.task_revision` 判断。B 的规范目标必须符合该工作项的交付条件，按 §5.4 仍有效。目标关系无法证明时拒绝配对。不得用无关写入、旧版本或已失效的成功记录代替。
4. **原子提交。** 同一请求中有重复、歧义、与 `supersededOperationIds` 重叠或无效的关联时，整组回滚。成功时将两端操作 ID、对应结果修订、结算决定和验证依据与完成候选、检查点一起提交。保留原始拒绝及重试历史。幂等判断须包含关联对。原样重发返回原结果，复用同一请求标识但改变关联时返回冲突。

### 5.3 P0 写冲突必须能跨 Run 安全恢复

[WriteHistory](../internal/gitdiff/history.go) 按本轮上一次写入的哈希保护外部修改。[BeginOperation](../internal/storage/task_operation_repo.go) 按任务和操作键跨 Run 去重。开启新 Run 只会重建前者。冲突恢复必须同时处理这两层约束。

1. **停止与留证。** 遇到 `gitdiff.ErrWriteConflict` 时停止当前 Run，保留原错误链。建议使用独立的 `write_conflict` 停因和失败码。任务保留进度，由恢复投影提示用户核对现场。记录冲突操作 ID、目标、可信未启动事实和可核验的版本引用。并发写入仍在进行时，先查清在途操作的结果。保留原快照和撤销证据，不以新版本覆盖旧记录。
2. **阻止自动重试。** 同一 Run 内重读不得刷新 `WriteHistory.last`。冲突须排除在普通 `not_started` 同键重试和[自动续作](../internal/workitem/task_auto_continue.go)之外。用户未作决定时不重放，普通“继续”不等同于批准重写。
3. **明确授权。** 用户核对现场后，可针对该操作明确允许重试、接受已知失败或结束任务。将决定绑定到任务修订、冲突 ID 和用户复核的目标版本。复用 `retry_authorized` 与 `retry_of` 表达一次授权和一次实际重试。现有 `failed + not_started=false` 记录不得批量改写为可直接重试。
4. **重新准入。** 新 Run 重新核对目录身份、当前权限、工具、审批和 Hook，并读取当前内容。写前再次比对用户复核的版本。若版本又变，保留新现场并重新请求决定。换键或改参数不能绕过冲突保护。
5. **结算和完成。** 同键重试在登记新操作的事务中消费一次授权。异键重写也须先取得针对原冲突的决定，显式关联新操作并验证当前结果，不能通过 §5.2 的普通纠正绕过授权。成功后按关联回执结算原冲突。若重试结果未知，先核验再决定下一步。用户接受失败只解决操作处置，仍须满足交付条件。

### 5.4 P0 最新有效回执与完成证据

[当前检查](../internal/agent/task_workspace_reconcile.go)按路径去重，逆序遍历时每条路径只处理首个带指纹的成功回执。[替代查询](../internal/storage/task_completion_repo.go)仍可命中更早的成功行。[taskCompletionBlocker](../internal/storage/task_terminal_repo.go) 也未将依赖文件的完成条件与当前文件版本逐一核对。以下判定应同时用于替代、`TaskComplete` 和终态复核。

**只使用当前适用的结果。** 按任务、工作区身份和平台等价的规范相对路径确定目标。先按持久化结果修订识别影响该目标的最新写入，再判断是否有效。不能用操作登记时间、行号或过滤过期记录后的最后一条成功记录代替结果顺序。未启动拒绝没有改写文件，仍须单独结算。存在尚未核验的副作用时，不得推定先前内容仍然有效。

同一路径先后写入 B、C 后，如 C 对应的文件被删除或修改，C 已失效，B 也不能重新取得资格。协调事务应使旧版本不能被选择，保留每次写入的历史结果。各查询共用同一有效性判定。过期标志不删除幂等记录，也不产生重写授权。

**依据交付条件核验现场。** 由任务和工作项已确认的目标确定需验证的路径及条件，不能因为模型省略文件引用就跳过核验。引擎通过当前许可的只读能力取得文件存在性、类型和内容指纹等可信事实，将证据绑定到任务、工作项、目标、来源和版本。重读只有在能够验证实际条件时才构成新证据。模型声称“已核验”、沿用旧摘要或重新计算基线都不能单独证明完成。

| 交付条件 | 现场变化 | 完成判定 |
| --- | --- | --- |
| 指定文件必须存在并满足内容要求 | 文件已删除，或当前内容与要求不符 | 拒绝完成，说明缺失的交付物或验证项，不自动恢复文件 |
| 当前版本仍满足内容要求 | 文件被外部修改后，已取得针对新版本的可信验证结果 | 可引用新证据，旧写入回执仍保留过期状态 |
| 用户要求删除文件 | 经授权核验，确认目标已不存在且没有未决操作 | 按删除条件验收，不要求重新创建文件 |
| 文件与本次完成条件无关 | 仅存在历史过期回执 | 不据此阻塞其他交付，仍核对适用条件和未决操作 |

**两次核验。** `TaskComplete` 提交时校验适用目标与证据，缺失或无效时拒绝候选并回滚本次结算。Run 收尾前重新核验现场，在终态事务内核对最新证据引用、任务修订、工作项、操作结果及替代关系。若声明后文件再变或出现未知结果，不能写入 `completed`。保留原声明及原因，由领域层提供继续、重新核验或处理未知操作的动作。临时检查失败沿用 §3 的保留基线语义。

### 5.5 旧执行首次采用（P1）与历史检查点兼容（P2）

[adoptLegacyTask](../internal/storage/task_continuation_repo.go) 会创建任务并复制旧清单，当前没有同时建立初始检查点。已有 [TestContinueLegacyTaskAdoptsHistoricalRun](../internal/services/conversation_task_service_test.go) 使用未绑定会话，无法覆盖已绑定目录的首次采用。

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
| [TestFileWritePathErrorsAreScoped、TestFileWriteManagedEdit、TestWriteConflictStopsInsteadOfRereadRetry](../internal/tools/builtin/write_tools_test.go) | 分开测试普通输入错误与真实范围失效。调整普通越界和写冲突的错误类型断言，保留重读后不能覆盖外部修改的断言。 |
| [TestAdditionalRootReadToolsAndWriteBoundaries](../internal/tools/builtin/additional_roots_test.go) | 更新只读附加根写入的拒绝分类，保留只读边界、来源限制、目标文件未变和安全路径检查。 |
| [TestTaskContinuationUsesDurableFactsAndDoesNotReplayFileWrite](../internal/agent/conversation_task_test.go) | 区分“已重读且新版本满足条件”和“模型声称内容一致”。保留续作幂等、原始回执可查及文件未被重放的断言。 |
| [TestTaskContinuationWorkspaceIdentityChangeFailsRunBeforeModel、TestTaskContinuationReconcilesExternalFileChangeBeforeModel](../internal/agent/task_workspace_reconcile_test.go) | 目录替换时在模型调用前停止，内容变化时先提交协调记录再调用模型。 |
| [TestTaskFinalizationCaptureTimeoutPreservesTemporaryClassification](../internal/agent/task_checkpoint_finalization_test.go)、[TestConversationTaskTerminalPreservesLastVerifiedBaselineWhenScopeChanged](../internal/storage/conversation_task_repo_test.go) | 保留临时错误分类、历史基线及原尝试停因的断言。 |
| [TestRecheckTaskWorkspaceEstablishesBaselineAfterFirstRunScopeChange](../internal/services/conversation_task_service_test.go) | 保留首轮空摘要复核成功、复核零模型调用、历史 Run 不变和下一轮引用新检查点的断言。 |

### 6.2 新增或扩展回归

分类、转换和投影用纯单元测试。需要验证事务、重启或真实执行序列时，使用隔离 `WALLE_DATA_DIR`、临时 Git 与非 Git 项目、本地模拟模型及 SQLite，通过公开入口执行。将 §2.2 的四个隔离复现改为固定回归，断言修复后的结果。

| 场景 | 必须验证的结果 |
| --- | --- |
| 普通 `file_read`、`dir_list`、`grep` 请求授权根外的路径，再改成合法路径 | 模型收到可纠正的拒绝结果，可以继续调用。无越权读取，无 `workspace_changed`。 |
| `file_write` 登记前与登记后分别被拒绝 | 前者无待结算操作，后者有可信 `not_started` 回执及操作 ID。文件不变，无后置 Hook。缺少可信回执时禁止降级。 |
| 同工作项 A 被拒绝，改写 B 成功 | 成对指定有效 ID 且重新验证 B 后，结算记录可回查，最终任务为 `completed`。只提供 A 或仅有解释文本不能结算。 |
| 伪造或过期关联 | 跨会话、跨任务、跨工作项、空工作项、成功早于拒绝、无关目标、重复关联、真实失败或未知结果均不能替代。混合有效和无效关联时整组回滚。 |
| 同一路径 A 拒绝、B 成功、C 成功，随后删除或修改文件 | 即使只有 C 被显式标为过期，也不能使用 B 结算 A。再次续作和重启后判定相同。 |
| 必需交付物丢失、恢复或再次改变 | 删除后不重读直接提交必须失败。重新核验合格的新版本后可完成。提交候选后、终态前再改变文件，任务不能完成。另测以删除为目标及无关文件变化。 |
| 写冲突的完整恢复 | 同 Run 重读不解锁。无授权的新 Run 不能重放。明确授权后，同键重试和异键纠正分别验证结算，最终可完成。版本再次变化时阻止覆盖。重复请求只执行一次。 |
| 已绑定与未绑定旧 Run 首次采用 | 绑定目录身份一致时，首次启动前已有可验证基线，不多出失败 Run。未绑定不借用默认目录。重复采用保持同一任务。身份失效、证据不足和未知副作用不放行。 |
| 范围失效与内容变化 | 替换主目录或改变绑定时，模型、工具和执行型 Hook 调用次数均为零。内容与 Git 变化时先同步、再读取，不重放写入。符号链接、Junction、特殊文件仍阻断。 |
| 启动或收尾阶段一次性超时、持续超时 | 保留原基线及回执引用，持久化 `temporary_failure / workspace_inspection_failed`。持续失败不改成范围失效，故障消失后能显式重试成功。 |
| 范围复核与未知操作并存 | 目录未恢复时继续阻塞。复核成功后进入 `unknown_effect`，重启仍需核验。分别验证已生效、未生效和明确重试的后续处理，直至任务完成或用户结束。 |
| 旧任务已有检查点但摘要为空、完全无检查点、引用损坏 | 分别执行 §5.5，验证不会绕过身份校验、伪造历史或无限重复无效复核。 |
| 前端决策卡和恢复动作 | 覆盖旧主码、可选子原因、临时故障、写冲突、过期回执、未知操作、并发点击与迟到事件。复核或核验后按最新修订更新按钮。 |

Engine 用例核对工具调用顺序、实际写入次数、磁盘内容、操作结果修订、任务终态及恢复动作。模型轮次取决于工具编排，不以固定调用次数代替这些断言。对禁止派发的场景显式断言零调用。

### 6.3 并发验收

在隔离的 Engine 与 SQLite 集成环境中，用同步屏障控制请求进入和事务提交的顺序，交换先后顺序各跑一次。不要靠固定延时制造竞争。记录请求标识、任务修订、Run、操作 ID 和检查点。每组结束后重启并回读持久记录，核对返回结果、实际写入次数和恢复动作。

#### 6.3.1 两个请求同时结算同一条拒绝记录（§5.2，W3、W10）

同一活动 Run 中，准备尚未结算的可信写前拒绝 A 和符合条件的成功写入 B。让两个 `TaskComplete` 请求基于相同任务修订同时提交。

- **相同请求重发。** 两次都提交 A → B，使用同一请求标识及相同内容。两次返回同一完成候选，只新增一条 A 的替代决定、一个完成候选和一个对应检查点，任务修订只推进一次。
- **不同关联竞争。** 另备一条单独校验也合格的成功写入 C。用不同请求标识分别提交 A → B 和 A → C。只有先提交的事务能结算 A，另一请求返回可判定的冲突。若失败请求还包含其他替代项，整组回滚，不得覆盖已提交的关联或留下部分结算。

#### 6.3.2 两个 Run 竞争消费同一次写冲突重试授权（§5.3，W2、W3、W10）

用户核对目标版本后，对冲突操作 A 只授权重试一次。让两个不同请求标识的续作请求携带同一任务修订，同时尝试认领任务并消费该授权。

- **并发认领。** 最多一个 Run 获得执行权。目标版本未变且准入通过时，只有一条 `retry_of=A` 的重试记录，实际写入一次。另一请求被拒绝，不派发模型、工具或执行型 Hook。重放任一请求不得再次消费授权。
- **旧 Run 迟到。** 在旧 Run 登记重试前暂停其请求，待旧 Run 结束、新 Run 认领任务后，让两个 Run 的登记请求竞争同一授权。即使旧请求先到，也必须因失去执行权被拒绝。只有持有当前任务修订且通过准入的新 Run 可以消费仍有效的授权。
- **中断恢复。** 在授权消费与重试登记事务提交前中断，两者应一起回滚。提交后若已发起写入但未保存确定结果，重启后保留已消费状态并进入待核验。迟到请求不能再次写入，核验前不得自动重放。

#### 6.3.3 `TaskComplete` 提交与必需文件证据过期并发（§5.4，W5、W8）

任务要求交付文件保持已核验版本。让 `TaskComplete` 读取该版本的证据，在下列两个时点分别从外部删除文件或改成不符合要求的内容。

- **证据先过期。** 先提交过期标记和新修订，再放行基于旧修订的完成请求。拒绝完成，回滚该请求中的全部替代决定，不写入完成候选，不覆盖最新检查点。
- **候选先提交。** 在候选提交后、Run 终态复核前使证据失效。保留候选和失效原因，终态事务不得将任务置为 `completed`。重启后仍不能引用旧回执完成。取得符合交付条件的新证据，并通过声明和终态两次核验后，任务才可完成。

## 7. 发布验收门槛

### 7.1 P0 功能验收

- [ ] 普通路径拒绝不触发工作区失效。登记前拒绝不产生悬而未决的写入，登记后只对可信未启动操作开放纠正。
- [ ] A 改 B 可通过明确关联完成。无关成功、真实执行失败、未知结果和无归属记录不能被错误结算。
- [ ] 冲突能从停止、用户核对、明确授权走到新 Run 安全写入并完成。未经确认、重复请求或目标再次改变时不覆盖外部修改。
- [ ] 已删除或失效的必需交付物不能凭旧证据完成。新证据必须在声明和终态两次核验中均有效。
- [ ] 最新回执失效后不回退到较早成功，重复续作和重启后仍保留历史及防重放约束。

### 7.2 工程检查与 Windows 原生验收

- [ ] 通过状态机、SQLite、Engine 和服务层回归，按 §6.2 记录本次发布涉及的用例结果。分期实施的用例注明未实施，不计入已通过项。
- [ ] §6.3 三项并发验收全部通过。保存各提交顺序及重启回读结果，确认同一拒绝只结算一次、同一授权只消费一次、失效证据不能使任务完成。
- [ ] `gofmt -l` 对变更 Go 文件无输出。`go build ./...`、`go vet ./...`、`go test ./internal/...` 全部通过。
- [ ] `npm --prefix frontend run build` 和 `npm --prefix frontend test` 通过，覆盖[恢复投影展示](../frontend/src/composables/taskPresentation.test.ts)、[任务决策卡](../frontend/src/components/TaskDecisionCard.test.ts)和[工作区通知](../frontend/src/components/TaskWorkspaceNotice.test.ts)。
- [ ] 如涉及平台相关代码，`scripts/build.sh` 全部目标平台产物构建成功。
- [ ] 按 [M7 §6.1](m7-work-items.md#61-windows-真机验收) 使用待发布提交构建的原生 Windows EXE，**逐项执行 W1–W12**。下表列出本次复验重点，完整步骤与通过标准以 M7 为准。

| 编号 | 本次重点 |
| --- | --- |
| W1–W4 | 显式继续不重放、中断边界、未知结果、并发与幂等、任务归属及历史修订 |
| W5–W6 | 文件和 Git 同步、目录替换、临时检查失败、审批与授权变化，以及计划、Goal 和自动化隔离 |
| W7 | 旧库升级、已绑定与未绑定旧执行采用、关闭诊断、重启后证据回查 |
| W8–W10 | 收尾失败与证据复验、供应商错误投影、路径拒绝、冲突恢复、同路径替代和跨路径显式关联 |
| W11–W12 | 输入区按服务端资格展示动作，普通“继续”不隐式绑定任务 |

每项记录提交与 EXE 标识、Windows 版本及架构、环境、复现步骤、任务和 Run 标识、相关检查点或操作、预期与实际结果。注明失败或跳过原因，未执行项不得记为通过。此前 W5 的单场景记录不能替代本次整套验收。

## 8. 上线与回滚

1. **先落实 P0。** §5.1–§5.4 一起验收。发布前同步修订 [M7 §5 及 W10](m7-work-items.md) 和 `TaskComplete` 工具说明，明确旧字段仍限制同路径，新关联单独验证。不得通过放宽旧接口或删除负例让测试通过。
2. **安排 P1 和 P2。** 已绑定旧执行首次采用建议与 P0 同批交付。若此问题导致 W7 失败，须先修复并复验，不能按优先级豁免。范围子原因可独立发布，需兼容无子原因的旧数据。已有任务缺失检查点的修复单独验证来源与可恢复性。
3. **按契约演进。** 当前最新迁移为 [0035](../internal/storage/migrations/0035_task_workspace_reconciliation.sql)。如需保存关联、证据版本或子原因，实施时确认下一个可用编号，按当前基线从 `0036` 起追加迁移，禁止修改已应用迁移。任务通知在事务提交后经事件总线发布，仅触发回查。服务方法签名或 DTO 变化时运行 `wails3 generate bindings -ts -d frontend/bindings ./...`，不手改绑定。
4. **限制恢复数据。** 只保存核验所需的受限标识、工作区相对路径、版本、哈希和安全摘要。拒绝的外部目标不保存宿主绝对路径。禁止将文件正文、凭据或原始工具参数写入恢复记录。
5. **验证回滚。** 先停用新增入口，禁止回退后把未结算或未知操作视作成功。旧程序使用与之兼容的迁移前备份。保留升级后的数据及对应程序以回查历史 Run、拒绝与重试、协调记录、过期回执、结算决定和完成证据。回滚不恢复旧审批，不触发重放。

## 9. 参考资料

- [M7 会话任务与续作](m7-work-items.md)及[原生验收场景](m7-work-items.md#61-windows-真机验收)
- [项目、会话工作区与右侧分栏设计](workspace-design.md)与[任务与执行过程设计](task-runtime-redesign.md)
- [工程契约 §5.7 会话任务与续作](../.rule/engineering-contract.md#57-会话任务与续作must)、[§8.4 会话任务续作验收](../.rule/engineering-contract.md#84-会话任务续作验收must)、[§10.1 安全红线](../.rule/engineering-contract.md#101-禁令must-not)
