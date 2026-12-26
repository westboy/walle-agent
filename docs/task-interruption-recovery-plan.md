# 会话任务中断降噪与无进展熔断修复开发方案（最小状态变更版）

> 状态：已实施（阶段 1–3 规则、后端与前端代码及自动测试已于 2026-12-25 落盘工作区并通过全量自动校验；待用户手动原生 EXE 验收，本方案已替代原“双轨熔断 / 执行前拦截 / NoticeID”版本）
> 2026-12-25 交叉引用注记：无工作项 `oldText` 局部重放准入与自动结算、外部格式化漂移 rebase 处理及写后 `file_read` 交付核验口径已由 [外部格式化漂移与写冲突误阻断修复方案](write-conflict-drift-fix-plan.md) 修订（同步契约 §5.7 第 155、158 行及写后读取核验条目）；本文其余熔断、降噪与历史实证记录保留不变。
> 首次编写：2026-12-24；最小方案重写：2026-12-25；规则落盘与审计同步：2026-12-25
> 适用基线：当前 walle 工作区（含未提交的系统托盘改动、未提交的前端 `inspect_failure` 降噪改动；行号引用以审计时工作区为准，实施时以符号名为准）
> 规则依据：[工程契约 §4](../.rule/engineering-contract.md#4-错误处理契约)、[§5.7](../.rule/engineering-contract.md#57-会话任务单-run-推进与失败归属must)、[§5.8](../.rule/engineering-contract.md#58-对话进度与工具批次must)、[§6](../.rule/engineering-contract.md#6-事件契约前后端宪法)、[§8](../.rule/engineering-contract.md#8-测试契约)、[§9](../.rule/engineering-contract.md#9-静态检查与完成标准)、[§10](../.rule/engineering-contract.md#10-安全红线契约)、[§11](../.rule/engineering-contract.md#11-git-代码提交规范契约)
> 相关设计：[M7 会话任务](m7-work-items.md)、[任务运行时重构](task-runtime-redesign.md)、[对话进度与工具批次](conversation-progress-design.md)、[文件写入可靠性优化](file-write-reliability-optimization.md)

---

## 0. 本次重写结论（先读这一节）

本方案**不新增任何持久状态机或用户可见状态**，也不通过新增 DTO 字段解决展示问题。核心修复收敛为一句话：

> **熔断只描述“当前最新 Run 内、相邻可核实进展或同键有效结算之间，同一规范化操作键无进展累计失败达到 3 次（不要求三次紧挨，其他键失败不打断该键计数）”这一派生事实；真实进展或该键有效结算会解除它，新 Run 认领后只统计新 Run 的失败；模型在同一 Run 内仍可正常调用工具纠错，不在执行前按操作键封禁。**

同时移除目前实际未生效、一旦按原方案“修复”就会制造永久封键的执行前守卫，修正工具提示中对 Shell 接受失败的误导，放宽真实会落到 Run 上的收尾失败码在完成候选有效时的拦截，并把前端紧凑展示精确收窄到两类熔断 `reasonCode`。

### 0.1 明确否决的原方案设计

| 原方案 / 原阶段设计 | 否决原因 | 本方案替代做法 |
| --- | --- | --- |
| 双轨熔断（当前轨 / 历史轨）、`TaskCircuitBreaker`、`HistoricalCircuitBreakers` | 引入两套并行解释体系；历史对象还会带来序列化、审计口径与内存膨胀问题 | 只保留现有 `CircuitBreaker RunFailureCode` 一个字段，含义为“当前最新 Run 未解除熔断”；历史事实只从既有表查询审计，不生成平行状态对象 |
| “Run 即新纪元”同时允许按传入 `runID` 过滤 | `ReviewOperationsForRun` 用传入 `runID`，其余入口无 `runID` 或传空串，5 个以上入口口径分裂 | 运行时统一取同事务 `task.LatestRunID`；仅续作认领前准入例外，用认领前 `task.LatestRunID`（来源 Run）判断能否普通继续 |
| 修复 `decision.Facts = facts` 并启用执行前拦截，且允许“阶段 1 先单独灰度” | `Facts` 是全任务跨 Run 历史；第 4 次同键调用在 `BeginOperation` 前被拦截，不产生新 Attempt，而 Shell 只能被同键成功解封，形成“永远不能再成功执行该键”的永久封死 | **不启用执行前拦截**；原子移除死守卫及其 `RunContext` 接线、`Facts` 回指针和 `CheckTaskOperationCircuit`；绝不分阶段先开守卫 |
| 熔断时改成 `Settled=true, Blocker="", DispatchBlocked=true` | 改变既有字段组合语义，`taskCompletionBlocker`、`DecideTaskTerminal`、续作准入读取字段不同，必然分叉 | 保持现有不变量：`CircuitBreaker != "" ⇒ Settled=false && DispatchBlocked=true && Blocker != ""` |
| 有效完成证据覆盖“未解决熔断” | 与工程契约 §5.7“未解决熔断……阻止完成”正面冲突；也会放过验证命令连续失败的伪完成 | 不覆盖未解决熔断。失败后的真实进展（含工作项完成、后续验证成功）会自动解除熔断；解除后完成证据自然可用 |
| `NoticeID`、`Presentation`（`none/card/compact`）及 Wails 绑定再生成 | `NoticeID` 需要的键集合在结构中不存在，跨任务修订易抖动；`Presentation` 零值与字符串 `""` 不一致；前端已有稳定 key 与 `lastRunId` | 不加 DTO 字段、不改事件、不重新生成绑定；前端用共享 `reasonCode` 谓词判断紧凑态，保留现有挂载 key 与 `watch(lastRunId)` |
| 历史熔断仍显示在任务详情 / 审计 DTO 列表 | 需要新增查询、分页、隐私脱敏与 UI，扩大范围 | 历史失败继续展示在现有操作记录与执行详情中，不新增“历史熔断”列表 |
| 后端分阶段 1～4 分别提交、灰度，允许回滚阶段 2 保留阶段 1 | 任何“守卫已开启、口径未修完”的中间态都比现状更危险 | 规则修订独立；后端口径、死守卫移除、提示修正、测试作为一个不可拆分的实现批次验证和交付 |

### 0.2 审计复核后补充或修正的事实

为避免把审计推断当成事实写进代码，以下结论均已直接核对源码：

1. **`TaskComplete` 的拒绝不会进入业务 `operation_key` 熔断统计。** 测试与生产装配中 `TaskComplete` 均注册为 `EffectNone`（自带事务），`invokeJournaledTool`（`internal/tools/task_effect.go:197`）对 `EffectNone` 不调用 `BeginOperation`。但 `TaskComplete` 失败返回的**工具结果文本**会参与 `toolLoopGuard` 的批次哈希：若模型用相同参数反复调用并拿到相同失败文本，第 4 个相同完整批次仍会以 `no_progress` 结束 Run（`internal/agent/tool_loop.go:23-46`）。
2. **`toolLoopGuard` 代码阈值是 4 个相同完整批次，不是 3 个。** 前 3 个允许修正，第 4 个在下次模型请求前触发 `errNoProgress`（`tool_loop.go:44`）。`docs/m7-work-items.md:41` 和 `docs/task-runtime-redesign.md:103` 写成“三个”属于文档漂移，本次一并修正文档，不改阈值。
3. **同键 Shell 失败会产生多条操作行。** 自迁移 `0042_task_operation_attempt_identity.sql` 起，`(task_id, operation_key)` 只是普通索引（`WHERE retry_of IS NULL`），不再唯一。`BeginOperation`（`task_operation_repo.go:325-326`）只复用“`failed` 且 `not_started=1`、非冲突、同身份版本”的行；普通 Shell 非零退出 `not_started=0`，再次尝试会 INSERT 新操作行。因此熔断必须跨操作行按 Attempt 统计。
4. **自动替代会在一次事务里写多条共享 replacement AttemptID 的决议。** `settleAutomaticSupersessions`（`task_completion_repo.go:510-515`）对多条被拒绝操作插入 `decision='superseded'`，其 `operation_id` 是**被拒绝操作**，`attempt_id` 却填**替代成功操作的 `replacement.AttemptID`**，`task_revision` 也相同。现有熔断代码有两处因此出错：
   - `operation_review.go:177-180` 要求 `attempt.OperationID == resolution.OperationID`，直接把这些替代事件全部 `continue` 丢弃；
   - 即便不丢弃，`:188` 用 `attemptID + decision` 去重，也会把同一替代成功结算的多条不同被拒绝操作折叠成一条。
5. **现有 `ReviewOperationsForRun` 在 Run 结束后会静默返回空判定。** 它调用 `ResumeFacts`（`task_checkpoint_repo.go:141-143` 要求 `run.Status == RunRunning`，否则返回 `ErrNotFound`），而 `task_settlement_policy.go:173-175` 把 `ErrNotFound` 转成 `TaskOperationReviewDecision{}`（全部为零值）返回。这会让“Run 刚结束后的政策复核”与“Run 进行中”得到不同结果。
6. **生产代码从未把 `write_rejected_repeated` / `operation_failed_repeated` 写入 `Run.FailureCode`。** 全仓非测试代码只有常量和领域判定引用它们。真实段末熔断路径是：`ShouldContinue` 返回 `false` → 引擎跳出段循环并以 `StatusDone`、空 `FailureCode`、空 `StopReason` 提交 Run（`engine.go:1923-1940`）→ `DecideTaskTerminal` 因 `OperationReview.CircuitBreaker != ""` 把任务写成 `ready / no_progress`（`terminal.go:24-27`）→ 恢复投影用 `review.CircuitBreaker` 覆盖 `reasonCode` 为细分码（`recovery.go:166-170`）。原方案去放宽 `completionBlockingFailure` 里这两个码属于放宽死分支。
7. **Shell 显式替代实际要求同命令键、同工作项、同范围。** `supersedeFailedOperation`（`task_completion_repo.go:372-390`）经 `DecideTaskSettlement(ExplicitSupersede)` 走到 `sameShellOperationTarget`（`operation_settlement.go:232-239`），要求 `rejected.OperationKey == replacement.OperationKey`。换命令后的成功不能通过 `supersededOperationIds` 结算旧键。
8. **模型根本拿不到普通失败 Shell 的操作 ID。** 只有 `ErrToolRejected` 的 `OperationRejection` 路径在工具文本里输出 `rejectedOperationId`（`guard.go:383-384`），`file_write` 成功会输出 `replacementOperationId`（`task_effect.go:383-385`）；Shell 非零退出返回 `callErr == nil` 的文本，不含操作 ID。现有测试 `task_auto_continue_test.go:387-405` 是测试闭包直接从仓储查 `view.Operations` 拿到 ID 再喂给假模型，掩盖了真实模型无法获得该 ID 的问题。

---

## 1. 问题复盘与根因清单

### 1.1 用户实测链路复盘

用户看到“执行中断反复出现、补充信息后仍然中断”，完整链路是：

```text
Run 1：某 Shell operation_key A 失败累计 >= 3 次（未发生可解除该键的后续成功）
  → 段末 ShouldContinue 看到 review.CircuitBreaker != ""，停止同 Run 自动推进
  → Run 1 落库 status=done, failure_code=""（模型本身正常给出回答）
  → 任务终态政策把任务写为 ready / stop_reason=no_progress
  → ProjectRecoveryWithReview 因 review.CircuitBreaker != "" 返回 inspect_failure

用户点击“补充信息”
  → prepareTaskContinuation 允许 supplement，创建并认领 Run 2，latest_run_id = Run 2

Run 2：模型换成命令 B，成功 17 次，甚至完成工作项并调用 TaskComplete
  → 但 circuit 计算遍历全任务历史，按 key A 独立维护 streaks[A]；B 的成功只清 streaks[B]
  → streaks[A] 仍 >= 3，review.CircuitBreaker 在新 Run 仍然非空
  → taskCompletionBlocker 返回 circuit 的 Blocker → TaskComplete 被拒绝
  → 模型按提示尝试 acceptedFailureOperationIds / supersededOperationIds：
       Shell 不允许 acceptedFailure；不同命令不满足同键替代；模型还拿不到失败 ID
     → TaskComplete 反复失败（相同参数 + 相同结果文本凑满 4 批时触发 toolLoopGuard 的 no_progress）
  → Run 2 收尾时 CircuitBreaker 依然非空 → 任务再次投影 ready / no_progress + inspect_failure
  → 新 Run 对应的新回复再次挂上中断卡，用户看到“怎么又出来了”
```

### 1.2 根因清单（按对结果的影响排序）

| 编号 | 根因 | 关键代码位置 |
| --- | --- | --- |
| R1 | **“未推进”条件未实现，跨 Run 永久粘连**：按 key 各自累计，其他命令成功、工作项推进、新 Run 开始都不清旧 key 的未结清计数 | `internal/workitem/operation_review.go:211-260` |
| R2 | **结算事件归属与去重错误**：自动替代用 replacement 的 AttemptID 记到 rejected 的 OperationID 上，被 Attempt 归属校验丢弃，又被 `(attemptID, decision)` 去重折叠；操作行复用时 `operation.RunID/AttemptID/WorkItemID` 会变；`corrected` 的 `resolution.RunID` 是结算 Run 而 `attempt_id` 是被拒 Attempt | `operation_review.go:154-195`；`task_completion_repo.go:314-316, 367-390, 447-449, 512-515`；`task_operation_repo.go:355-393` |
| R3 | **执行前守卫是潜在地雷**：当前因 `Facts == nil` 恒放行，但每次副作用工具调用前仍白跑一次完整 `ReviewOperationsForRun`（DB 错误时直接拦截工具）；一旦按原方案补上 `Facts`，就变成跨 Run 永久封键，且与 `toolLoopGuard` 叠加 | `operation_review_guard.go:14-40`；`task_effect.go:283-291`；`run_tools.go:148-158`；`conversation_task.go:68-70`（Goal / 计划实施也走 `manageConversationTask` 装配） |
| R4 | **提示文案引导模型做错动作**：Shell 失败尾部明确说“可按 TaskComplete 契约显式接受失败”，但后端只允许接受 `file_write` 写前拒绝；`supersededOperationIds` schema 要求模型填它拿不到的失败命令 ID，且不说明 Shell 需同键；前端描述写“失败历史不会自动清零，不要原样重放” | `internal/tools/builtin/shell_exec.go:169`；`workitem_tools.go:47`；`operation_settlement.go:120-131`；`taskPresentation.ts:113-114` |
| R5 | **完成检查与终态失败码口径错误**：`taskCompletionBlocker` 直接用 `decision.Blocker` 拒绝未解除熔断；`completionBlockingFailure` 未放行契约 §5.7 明确允许“最后答复失败但候选有效时确认完成”的真实 Run 失败码 | `task_terminal_repo.go:247-265`；`internal/workitem/terminal.go:28-36, 47-58` |
| R6 | **政策读取入口分散、事务快照不一致**：5 处 `policy.Review` 调用点各自手工拼 `TaskOperationReviewFacts`（另有已计划删除的守卫内第 6 处构造），均无当前 Run 字段；`ReviewOperationsForRun` 在 Run 非 running 时静默返回空判定；`taskDTO` 分三次查询分别取 `GetView`、`lastRun`、`ReviewOperations`，中间可跨 Run 变更 | `task_settlement_policy.go:145-182`；`task_terminal_repo.go:229-265`；`task_continuation_repo.go:121-136`；`conversation_task_service.go:335-430` |
| R7 | **恢复分支顺序与前端收起范围过宽**：`ProjectRecoveryWithReview` 把熔断分支放在写冲突扫描之前；当前未提交前端改动把**所有** `kind === 'inspect_failure'` 都收起并隐藏错误框/诊断，误伤 `usage_persistence`、`operation_evidence`、`tool_batch_failed`、`internal` | `recovery.go:166-185`；工作区未提交的 `TaskDecisionCard.vue`、`AssistantMessage.vue`、`taskPresentation.ts` |
| R8 | **存储层续作校验缺口**：Service 层 `continueTask` 已拒绝空 `Content`（`conversation_task_service.go:213-215`），但直接调用 `RunRepo.Prepare` 时，`TaskContinuationInput.valid()` 只看 Action 枚举，`supplement` 可用空正文建 Run | `task_continuation_repo.go:19-23, 97`；`run_repo.go:256-271` |

### 1.3 不是根因、不要误改的部分

- **消息流卡片挂载去重机制不是主要根因。** `MessageList.vue:75-90` 已用 `Map<reply.id, task>` 保证每个回复最多一张内联卡，`unlinked` 用 `:key="task.id"`，`task.lastRunId` 指向新 Run 后旧回复不再取到该任务。重复出现是因为**同一个任务在新 Run 上又被后端投影成新的 `inspect_failure`**。不需要 `noticeId` 或改挂载算法。
- **历史失败持久化与审计本身没有错。** 需要修的是派生判定，不是删除 Attempt、Resolution、操作行或失败回执。

---

## 2. 目标、非目标与不可破坏的不变量

### 2.1 目标

1. **真正无进展才停自动推进**：同一规范化 `operation_key` 在当前最新 Run 内、相邻可核实进展或同键有效结算之间实际累计失败 3 次（不要求三次紧挨），才触发当前熔断并停止该 Run 的自动段推进。
2. **有进展即自动解封**：失败后只要发生可核实任务进展（清单首次建立、工作项实际转入 `in_progress/completed`、已登记操作产生新的成功结果），此前的无进展失败计数结束；模型在同一 Run 内换方案成功后无需用户介入即可继续。
3. **新 Run 不被旧熔断拖住**：用户补充信息认领新 Run 后，旧 Run 未解除的熔断不再阻塞新 Run 的段推进、`TaskComplete` 或终态完成；认领前仍禁止无新信息的普通 `continue` 绕过未解决熔断。
4. **完成口径符合 §5.7**：未解除的当前熔断仍阻止完成；但工作项与交付证据均已有效提交后，最后总结阶段的 `context_window_exceeded`、`context_compression_failed`、`iteration_limit`、`no_progress` 不再抹杀已完成的交付。
5. **模型收到真实可执行的纠正提示**：Shell 失败不再误导使用 `acceptedFailureOperationIds`，不诱导模型填写无法获得的 ID，不承诺“刷新重试即可”。
6. **前端只收起两类真熔断**：`write_rejected_repeated`、`operation_failed_repeated` 默认一行收起；其他 `inspect_failure` 系统/持久化错误恢复完整卡片、错误摘要与 `RunDiagnostics`。
7. **零 schema / DTO / 事件契约变更**：不需要数据库迁移，不需要重新生成 Wails TypeScript 绑定。

### 2.2 非目标

- 不新增 `conversation_tasks.state`、`runs.status`、`stop_reason`、`RunFailureCode` 枚举值。
- 不新增 `RecoveryKind`，不修改 `RecoveryProjection` / `TaskRecoveryDTO` 字段。
- 不新增数据库表、列、索引，不修改已应用迁移，不批量重写历史数据状态。
- 不修改 `acceptedFailureOperationIds` 的准入范围（仍仅限可证明未执行、非写冲突的 `file_write` 写前拒绝）。
- 不改变 Shell 自动替代的严格匹配规则（同任务、同非空工作项、同范围、同规范化 `operation_key`、结果修订顺序有效），不同命令的成功只作为“任务进展”解除无进展熔断计数，**不把旧失败操作伪标为 `superseded`**。
- 不修改 `toolLoopGuard` 的阈值（4）和哈希输入构成。
- 不放宽高风险未知（`review_required=true`）、pending、未消费重试、写冲突、权限撤回、工作区身份变化、审批链和文件交付证据校验。
- 不实现“任务概览历史中断列表”，不引入通知中心或免打扰偏好开关。
- 不使用自动鼠标 / 自动窗口脚本做原生 GUI 验收；原生交互由用户手动测试。

### 2.3 不可破坏的不变量（开发与 Code Review 必查）

| 编号 | 不变量 |
| --- | --- |
| I1 | **政策决策字段**（`TaskOperationReviewDecision`）在 `CircuitBreaker != ""` 时必有 `Settled == false`、`DispatchBlocked == true`、`Blocker != ""`、`AllowSupplement == true`、`RecoveryKind == "inspect_failure"`、`ReasonCode == string(CircuitBreaker)`。注意这里的 `RecoveryKind` 是政策结构体字段，不等于最终 `RecoveryProjection.Kind`（后者还受写冲突、Goal/Plan 等更高优先级分支约束，见 I3 与 §4.5.3）。不引入新字段组合。 |
| I2 | 硬阻塞（未收尾 pending、`review_required` 的 unknown、`review_required` 且未做 `no_retry_required` 的 `verified_not_applied`）优先级最高：返回 `CircuitBreaker == ""`、`DispatchBlocked == true`、`Settled == false`、`AllowSupplement == false`、`RecoveryKind == "review_operations"`、`ReasonCode == "operation_unknown"`。 |
| I3 | 写冲突无当前熔断时保持现状：`Settled == false`、`DispatchBlocked == false`（不单独停止 Run 其他工作）、`Blocker != ""`；UI 投影 `review_operations` 且 `allowedActions` 含 `review`，逐项操作显示裁决按钮。写冲突与当前熔断同时存在时，UI 也不得把写冲突藏进紧凑条。 |
| I4 | 未消费 `retry_authorized` 的既有字段语义不变：`Settled=false`、`Blocker != ""`、`DispatchBlocked=false`；不得顺手把它并入 `DispatchBlocked` 而禁止自动/手动推进。 |
| I5 | 普通已知失败（`shell_exec` / `document_render` 的 `failed`）维持 `HasKnownFailures=true`、`Settled=true`、`Blocker=""`（无其他阻塞时）；非冲突 `file_write` 写前拒绝保留 `IsUnsettledWriteRejection`/`hasWriteRejection` 审计与展示元数据（不投影 `verify_write`、不生成逐条路径裁决卡）。历史已知失败不单独阻塞完成。 |
| I6 | **未解除的当前熔断仍然阻止 `TaskComplete` 和终态自动完成。** 不通过调整 `DecideTaskTerminal` 分支顺序绕过它；只允许“已被进展/结算解除”或“不属于当前 `latest_run_id`”的熔断不参与阻止。 |
| I7 | 所有生产政策入口的 `CurrentRunID` 一律取自**同一事务内读取的 `task.LatestRunID`**，不得由调用方传入任意 `runID` 或留空。唯一特殊窗口是 `prepareTaskContinuation` 在 `claimConversationTask` **之前**检查来源任务（此时 `task.LatestRunID` 就是来源 Run）。 |
| I8 | 熔断纯函数只依赖**追加式事实**（Attempt、Resolution、ItemRevision）做计数与顺序判断，不依赖 `operation.status`、`operation.superseded`、`operation.accepted_failure`、`operation.evidence_stale` 等可变当前行标志来回溯改写历史事件；`OperationKey` / `ToolName` 仅在确认行复用不变量后读取。 |
| I9 | 不在工具结果文本中拼接每次新生成的 UUID（如 `operationId`、`attemptId`）或易变时间戳，避免改变 `toolLoopGuard` 对相同失败结果的哈希判定。所有纠正提示文案必须对相同业务结果是常量。 |
| I10 | 不在 `TaskOperationReviewDecision` 挂 `Facts` 回指针；`DecideTaskOperationReview` 单次调用内只计算一次熔断，不在热路径重复加载或重复排序。 |

---

## 3. 目标数据流（不新增状态机）

以下全部是现有 `workitem` 政策函数对既有持久事实的**只读派生计算**，不落库为独立状态：

```text
【A. Run 执行中与段末推进】（task.active_run_id = R1，task.latest_run_id = R1）
工具调用 → 直接走现有准入/审批 → BeginOperation 落库 pending 边界 → 执行 → FinishOperation 写回执
  （无 checkOperationCircuit 执行前拦截）
段末 ShouldContinue（已有 desktop_chat_runner.go:67-91）
  → 校验任务仍 running 且 active_run_id = latest_run_id = R1
  → ReviewOperationsForRun（单只读事务，CurrentRunID = task.LatestRunID）
      ├─ 硬阻塞 DispatchBlocked → 停止自动段推进
      ├─ 当前 R1 内同键无进展失败 >= 3 → CircuitBreaker != "" → 停止自动段推进
      ├─ 无进展后已有真实进展 / 同键结算 → CircuitBreaker == ""，继续走 remaining + progress.advanced 判断
      └─ 写冲突但无上述阻塞 → DispatchBlocked=false，不单独阻断段推进（原有逻辑不变）

【B. 真熔断停止后的任务投影】
Run R1 正常收尾 done / failure_code=""
  → finishTaskAttempt 在同一写事务内 loadTaskOperationReview(CurrentRunID = R1)
  → CircuitBreaker != "" → 任务 ready / no_progress
  → taskDTO 从同一快照取得 task/items/operations/review → recovery.kind = inspect_failure，
     recovery.reasonCode = operation_failed_repeated 或 write_rejected_repeated
  → 前端紧凑条默认收起（只此一条挂到 R1 对应的回复）

【C. 用户补充信息】
ContinueTask(action=supplement, content 非空)
  → prepareTaskContinuation（写事务，认领前 task.LatestRunID = R1）
      ├─ 来源 R1 的 review.CircuitBreaker != "" → 只允许非空 supplement，拒绝普通 continue
      ├─ review.DispatchBlocked（非熔断硬阻塞）→ ErrTaskNeedsReview
      └─ supplement 正文 TrimSpace 为空 → ErrTaskConflict（即使绕过 Service 直调仓储也拒绝）
  → claimConversationTask 原子更新 active_run_id = R2, latest_run_id = R2（R2 全新 Run）
  → 此后所有运行时 review 的 CurrentRunID = task.LatestRunID = R2
      → R1 的失败仍在 Operations/Attempts/Resolutions 里供审计，但不再进入当前熔断失败计数
      → 新 Run 的正常执行、换方案成功、TaskComplete、终态完成均不再被 R1 熔断拦截

【D. 完成候选与终态收尾】
模型调用 TaskComplete（同 Run）
  → 所有工作项 completed 且无 needs_review（TaskUpdate 本身已产生工作项进展，通常已解除此前熔断）
  → 无未解除当前 CircuitBreaker、无写冲突/重试授权/其他完成 Blocker → RecordCompletion 写入候选
Run 最后模型输出若遭遇 context_window_exceeded / context_compression_failed / iteration_limit / no_progress
  → 终态仍按现有高优先级检查：UnknownEffect/scopeChanged、write_conflict、未解除 CircuitBreaker、文件证据 check
  → 上述收尾失败码不再单独否决 CompletionEvidenceReady && !CompletionEvidenceInvalid 的候选 → 任务 completed
  → Run 自身仍如实保留 failed / error 与 failure_code（不为完成任务而篡改 Run 结果）
```

---

## 4. 后端详细设计

### 4.1 原子移除执行前同键守卫（不做“修好守卫”）

本次明确选择**停止自动推进在检查点生效，不禁止单次工具执行**，依据：

- 工程契约 §5.7 同键熔断窗口与计数条款要求无进展累计三次失败“必须停止自动推进”，幂等与禁止永久封键条款明确“已成功、已知失败或普通未知结果不得仅因操作键相同而被永久禁止再次执行”，熔断段末落库事实与检查点边界条款进一步禁止在工具执行前或模型生成前仅因操作键历史失败拦截新尝试或永久封键。
- 执行前拦截发生在 `BeginOperation` 之前，不留 Attempt、不写 Resolution，自己制造无法自解的计数死结（见 0.1）。
- 现有 `toolLoopGuard` 仍保留对“相同工具名 + 相同参数原文 + 相同结果原文”连续 4 批的 Run 级兜底。
- 副作用安全不依赖这个守卫：`invokeRecordedEffect` 在真正调用工具前仍会 `BeginOperation` 持久化 `pending` 未知边界；登记失败直接返回 `OperationEvidenceError` 阻止执行（`task_effect.go:293-317`）。

**具体删除清单（必须与 4.3 的新熔断口径在同一个实现批次落地，禁止单独灰度或单独保留）：**

1. 删除 `internal/agent/operation_review_guard.go`（整个文件只有 `checkOperationCircuit`）。
2. `internal/agent/operation_review_guard_test.go`：其中 `TestTaskOperationFailureReturnsCorrectionHintAndRunRecovers` 验证的是“失败回执交回模型后同 Run 纠正成功”这一有价值契约，与守卫无关，保留该测试并迁移到 `internal/agent/task_operation_feedback_test.go`（文件名可按模块惯例命名）；删除其余守卫专属测试。
3. `internal/agent/run_tools.go` `configureRunContext`：删除 `run.context.CheckOperationCircuit = ...` 赋值（约 156-158 行），保留 `OperationJournal`、`ApprovalWaiting`、`Verification` 等其余装配不变。
4. `internal/tools/guard.go`：从 `RunContext` 删除 `CheckOperationCircuit func(context.Context, string) (message string, blocked bool)` 字段及注释（约 63-65 行）。
5. `internal/tools/task_effect.go` `invokeRecordedEffect`：删除 `rc.CheckOperationCircuit` 调用块（283-291 行）及 `progress.block("operation_circuit_breaker")` 分支；其后从 `attemptID := uuid.NewString()` 起的 `BeginOperation` 流程一字不改。
6. `internal/storage/task_settlement_policy.go`：删除 `TaskOperationReviewDecision.Facts` 字段。
7. `internal/workitem/operation_review.go`：删除导出的 `CheckTaskOperationCircuit` 以及仅为它服务的 `onlyOperationKey` 过滤参数和返回 `OperationIDs` 的结构（全仓已核实无其他引用）。

### 4.2 修正误导模型的工具文案（保持确定性字符串）

#### 4.2.1 Shell 失败尾部提示

文件：`internal/tools/builtin/shell_exec.go:169`

现状错误文案：

> （不要原样重试。请先检查命令、参数、工作目录和可用解释器，再修改执行方案；若失败已证明未执行且无需重试，可按 TaskComplete 契约显式接受失败。）

替换为（不含 ID、时间戳或错误对象指针，对同类结果稳定）：

> （不要原样重复失败命令。请先检查命令、参数、工作目录和可用解释器，再调整执行方案；同一命令后续执行成功会自动结算此前的失败记录。普通命令失败不要求逐个手动裁决，但在连续失败未解决前不要重复提交 TaskComplete。）

注意：

- `shell_exec.go` 原始 `result`（命令输出、退出码错误文本）保持不变；同一命令产生相同失败结果时拼接结果仍完全一致，不影响 `toolLoopGuard` 计数。
- 超时分支 `shellTimeoutResult`（`shell_exec.go:178` 起）已经明确提示外部效果可能无法确认，不改。

#### 4.2.2 `TaskComplete` 参数说明

文件：`internal/tools/builtin/workitem_tools.go`

- `SupersededOperationIDs`（第 47 行）`jsonschema_description` 改为：

  > 可选：仅填写工具回执中已经明确提供过 ID 的失败操作（如文件写前拒绝的 rejectedOperationId），且须满足同路径或既有替代契约。普通 Shell 已知失败不单独阻止完成，同命令成功已由系统自动替代，无需重复填写；不要猜测或编造操作 ID。

- `AcceptedFailureOperationIDs`（第 49 行）保持现有“仅限 `file_write` 写前拒绝”的准确描述不变。
- `NewTaskComplete` 工具主描述（第 162 行）补充一句，降低被拒后盲重试：

  > 当当前会话任务的全部工作项、操作结果和完成条件都已满足时，明确提交任务完成证据。未完成、待核验、存在未解除熔断或仅完成部分步骤时不要调用；若因条件未满足被拒绝，先根据返回原因推进工作或向用户说明现状，不要用相同参数反复重试。

#### 4.2.3 熔断 `Blocker` 文本

`operation_review.go` 当前文案“请查看执行诊断，不要重复提交完成或重放操作”保留核心意图，微调为更明确的稳定文本：

> 当前执行中同一操作连续三次失败且之后没有可核实进展，已停止自动推进。请根据已有诊断调整后续方案；后续验证或工作推进成功会自动解除该暂停，未解除前请勿重复提交 TaskComplete。

不要在 `Blocker` 中拼接每次变化的失败操作 ID 列表或 `task.Revision`，保证相同事实下 `TaskComplete` 失败文本稳定。`RecordCompletion` 仍沿用 `fmt.Errorf("%w。%s", ErrTaskConflict, blocker)` 的包装方式，保持现有调用方与测试 `errors.Is(err, ErrTaskConflict)` 兼容（已核实 `task_recovery_test.go:171` 等依赖），不新增哨兵类型。

### 4.3 统一政策事实加载与所有调用点（同一事务、同一 `CurrentRunID`）

#### 4.3.1 内部事实结构（仅 Go 内部，不进 DTO、不进库）

修改 `internal/storage/task_settlement_policy.go`：

```go
// TaskItemProgressFact 只投影判断工作项状态推进所需的最小列，不读取主题/正文。
type TaskItemProgressFact struct {
    ItemID  string
    Status  string
    Revision int64
    Deleted bool
}

type TaskOperationReviewFacts struct {
    TaskSource  string
    // CurrentRunID 由仓储在同一事务内从 task.LatestRunID 填入；空值不产生当前熔断。
    CurrentRunID string
    ItemRevisions []TaskItemProgressFact
    Operations   []TaskOperation
    Attempts     []TaskOperationAttemptFact
    Resolutions  []TaskOperationResolutionFact
}
```

`TaskOperationReviewDecision` 保留现有 9 个字段（`Settled / Blocker / DispatchBlocked / AllowSupplement / HasKnownFailures / RecoveryKind / ReasonCode / FailureCode / CircuitBreaker`），**只删除 `Facts`**，并补充字段注释说明 §2.3 的不变量。

新增两个未导出仓储辅助函数（放在 `task_settlement_policy.go`）：

1. `loadTaskItemProgressFacts(ctx context.Context, q taskQueryer, taskID string) ([]TaskItemProgressFact, error)`：
   - SQL 只查询元数据列，不 SELECT `subject / description / active_form`：
     ```sql
     SELECT v.item_id, v.status, v.revision, v.deleted
       FROM conversation_task_item_revisions v
       JOIN conversation_task_items i ON i.id = v.item_id
      WHERE i.task_id = ?
      ORDER BY v.revision ASC, v.item_id ASC
     ```
   - 该表主键为 `(item_id, revision)`，因此 `ORDER BY v.revision, v.item_id` 是**严格全序、无并列不确定**，不需要依赖 `rowid`。

2. `reviewTaskOperations(ctx context.Context, q taskQueryer, policy TaskPolicy, task *ConversationTask) (TaskOperationReviewDecision, error)`：
   - `policy.Review == nil` 返回 `ErrTaskPolicyRequired`。
   - 调用现有 `loadTaskSettlementFacts(ctx, q, task, TaskSettlementRequest{})` 加载 `Operations / Attempts / Resolutions`（`TaskSettlementRequest{}` 的 `Request.Kind` 为空，`loadTaskSettlementFacts` 只把它放进结构体不做分支，行为已核实安全）。
   - 调用 `loadTaskItemProgressFacts` 加载 `ItemRevisions`。
   - 返回 `policy.Review(TaskOperationReviewFacts{ TaskSource: task.Source, CurrentRunID: task.LatestRunID, ItemRevisions: ..., Operations: ..., Attempts: ..., Resolutions: ... })`。

#### 4.3.2 六个政策消费入口逐一收口（收口后只剩 1 个 helper 调用 `policy.Review`）

| 入口 | 所在文件 | 改造方式与 `CurrentRunID` 取值 |
| --- | --- | --- |
| ① `ConversationTaskRepo.ReviewOperations` | `task_settlement_policy.go:145` | 保持签名不变；在现有只读 `tx` 内查出 `task` 后调用 `reviewTaskOperations(ctx, tx, r.taskPolicy, task)`；`CurrentRunID = task.LatestRunID`。供兼容调用方与测试使用。 |
| ② `WorkItemRepo.ReviewOperationsForRun` | `task_settlement_policy.go:168` | **不再调用 `ResumeFacts`，不再因 `run.Status != running` 返回空判定**。开启只读 `tx`：`getRunIn(ctx, tx, conversationID, runID)` 读取 Run；按 `run.ConversationTaskID`（为空时再查该会话 `active_run_id = runID` 的任务）定位任务，仍无关联任务才返回零值判定 `nil` error；其余查询/DB 错误原样返回。最后调用 `reviewTaskOperations(ctx, tx, r.taskPolicy, task)`，`CurrentRunID` 取刚读出的 `task.LatestRunID`，**不使用传入的 `runID` 作为统计 Run**。同时省去 `ResumeFacts` 每次额外查询 checkpoint、reconciliation、completion、items 的开销。 |
| ③ `loadTaskOperationReview` | `task_terminal_repo.go:229` | 内部改为 `return reviewTaskOperations(ctx, q, policy, task)`；调用方 `finishTaskAttempt` 传入的 `task` 是在同一写事务内以 `active_run_id = run.ID` 查出的，`task.LatestRunID` 必然等于当前收尾 `run.ID`。 |
| ④ `taskEmptyOperationsSettled` | `task_terminal_repo.go:242` | 改为通过 `reviewTaskOperations` 取 `Settled`，与终态同一口径。 |
| ⑤ `taskCompletionBlocker` | `task_terminal_repo.go:247` | 保持“先检查当前修订下所有工作项 `completed && !NeedsReview` → 再算 `reviewTaskOperations` → 返回 `decision.Blocker`”的结构不变；内部改调统一 helper，不另写熔断分支。 |
| ⑥ `prepareTaskContinuation` | `task_continuation_repo.go:126` | 在 `claimConversationTask` **之前**，对刚查询出的 `task` 调 `reviewTaskOperations(ctx, tx, policy, task)`，此时 `CurrentRunID = task.LatestRunID`（来源 Run）。**认领成功后**，数据库与内存中的 `task.LatestRunID` 均变为新 Run（`claimConversationTask` 第 485-496 行已同步更新内存字段），后续运行时复核自然切到新 Run。 |

#### 4.3.3 Service `taskDTO` 快照一致性

现状 `internal/services/conversation_task_service.go:335-430`：

1. `s.taskRepo.GetView` 查 task/items/operations（快照 1）；
2. `s.runRepo.Get(task.LatestRunID)` 查 `lastRun`（快照 2）；
3. `s.taskRepo.ReviewOperations` 再查一次 task/operations/attempts/resolutions（快照 3，且重复加载了一遍 operations）。

**最小改造（不改 DTO）：**

- 在 `internal/storage/task_checkpoint_repo.go`（`ConversationTaskView` 与 `GetView` 所在文件）新增方法：
  `GetViewWithReview(ctx context.Context, conversationID, taskID string) (*ConversationTaskView, *TaskOperationReviewDecision, error)`
  - 在**同一个** `sql.TxOptions{ReadOnly: true}` 事务中：
    - `queryTask` 读 `task`；
    - `listTaskItems` 读 `items`；
    - 调一次 `loadTaskSettlementFacts` 拿到 `Operations / Attempts / Resolutions`，直接组装 `ConversationTaskView`（不要再调 `loadTaskView` 重复查一遍 operations/settlement facts）；
    - 若 `task.Source` 为 `chat` 或 `legacy` 且 `r.taskPolicy.Review != nil`，在同一 `tx` 内加载 `ItemRevisions` 并用 `CurrentRunID: task.LatestRunID` 计算一次 `review`，指针返回；其他来源返回 `nil`（保持现状不为 plan/goal 额外算 review）；
    - 提交只读事务并返回。
- `ChatService.taskDTO` 改用 `GetViewWithReview` 替代 `GetView` + 后面的 `ReviewOperations`（422-429 行删除第二次查询）；`lastRun` 仍按 `task.LatestRunID` 查询。
- 配合 4.5.3-B 中 `taskDTO` 在调用纯函数前对 `lastRun.ID == task.LatestRunID` 的校验，即使 `lastRun` 查询瞬间任务又被新 Run 认领，也不会把旧任务的熔断投影错挂到不对应的回复上。

### 4.4 熔断纯函数重写（`internal/workitem/operation_review.go`）

#### 4.4.1 原则与范围

- 只重写熔断部分（替换 `taskOperationCircuitBreakerForOperation`、`taskOperationCircuitResult`、`taskOperationReviewEvent`）；`DecideTaskOperationReview` 的操作循环字段规则、`taskOperationReviewBlock`、`hasOperationRetry`、`hasNoRetryRequiredResolution` 保持原语义。
- `TaskOperationReviewFacts.CurrentRunID == ""` 时直接返回不熔断（防御性，绝不退化成“把全历史当当前 Run”）；生产正确性由 §4.3 统一加载与入口测试保证。
- 只把 `facts.CurrentRunID` 对应 Run 的**失败事件**计入当前连续失败；**所有按任务修订顺序排在失败之后发生的有效进展/该键结算事件**都能清零计数（用全局结果提交顺序 `resolution.TaskRevision` 保证因果关系，天然支持跨事务/跨 Run 的后继结算清零当前失败）。

#### 4.4.2 内部事件模型（私有结构，非状态机、不持久化）

```go
type circuitEventKind uint8

const (
    circuitFailure circuitEventKind = iota // 同键实际失败（仅当前 Run 计入）
    circuitProgress                        // 可核实任务进展：清空全部 key 的未结清失败计数
    circuitKeySettled                      // 指定失败键的有效接受/替代/纠正：只清该 key 计数
)

type circuitEvent struct {
    kind             circuitEventKind
    key              string // 规范化 operation_key（与现有 strings.ToLower(strings.TrimSpace(...)) 一致）
    runID            string // 仅 circuitFailure 使用：必须取 attempt.RunID，不取 operation.RunID 或 resolution.RunID
    writeRejection   bool   // 单次失败是否为“file_write 写前拒绝且无写冲突”：来自 attempt.NotStarted / attempt.ConflictVersion
    revision         int64  // 结果/结算/工作项修订对应的 task_revision
    createdAt        time.Time
    operationID      string
    decision         string
}
```

#### 4.4.3 从 `Facts` 构建事件（严格按真实 SQLite 语义）

先建立索引：

- `operationsByID`：`facts.Operations` 按 `ID` 建 map。
- `attemptsByID`：`facts.Attempts` 按 `ID` 建 map。
- 不变量复用说明：
  - `OperationKey` 在同一操作行上永不改变（`retryRejected` 只按相同 `operation_key` 命中复用，`task_operation_repo.go:311-326`）。
  - `ToolName` 在同一操作行上永不改变（`retryRejected` 要求 `tool_identity` 与 `tool_version` 相同）。
  - `operation.RunID`、`operation.AttemptID`、`operation.WorkItemID`、`operation.Status`、`operation.NotStarted` 会被行复用更新，**不能**用来推断历史某次尝试的归属或结果属性。

**（1）工具结果事件：遍历 `facts.Resolutions` 中 `decision ∈ {failed, succeeded, verified_applied}` 的行**

- `failed` / `succeeded` 必须匹配到**属于同一操作行**的 Attempt：
  - 若 `resolution.AttemptID != ""`：`attempt = attemptsByID[resolution.AttemptID]`，要求 `attempt != nil && attempt.OperationID == resolution.OperationID`。
  - 若 `resolution.AttemptID == ""`（仅旧数据兜底）：仅当 `resolution.TaskRevision == operation.ResultRevision` 且 `operation.AttemptID` 能在 `attemptsByID` 中找到满足 `attempt.OperationID == resolution.OperationID && attempt.TaskRevision < resolution.TaskRevision` 的 Attempt 时才采用；否则跳过该条，**绝不拿复用行的最新 Attempt 去顶替旧失败**。
  - 注意：对显式带 `resolution.AttemptID` 的正常数据，**不要**额外强制 `attempt.TaskRevision < resolution.TaskRevision`（部分单元测试和特殊修订边界允许同值，归属由 `AttemptID` + `OperationID` 唯一确定）；只有无 `AttemptID` 的兜底推断才用 `<` 防止误配。
- `verified_applied` 经 `ResolveOperation → updateTaskOperation` 写入，`attempt_id` 为对应 `operation.AttemptID`，按同样规则校验 `attempt.OperationID == resolution.OperationID`；校验失败则不计。
- 生成事件：
  - `failed` → `kind=circuitFailure`，`runID=attempt.RunID`，`writeRejection = operation.ToolName == "file_write" && attempt.NotStarted && attempt.ConflictVersion == ""`。
  - `succeeded` / `verified_applied` → `kind=circuitProgress`（后续成功是真实可核实进展，既清同键也清其他键此前的无进展计数）。
  - 结果事件去重键：`"outcome\x00" + attempt.ID + "\x00" + resolution.Decision`（同一 Attempt 的非幂等结果由 `DecideTaskOperation` 的 `From == Pending` 约束至多一次，幂等回包已在 `FinishOperation` 提前返回）。

**（2）键结算事件：遍历 `facts.Resolutions` 中 `decision ∈ {accepted_failure, superseded, corrected}` 的行**

- 按 `resolution.OperationID` 找到**被拒绝操作行** `operation = operationsByID[resolution.OperationID]`；找不到或 `operation.OperationKey` 为空则跳过。
- **不做** `attempts[resolution.AttemptID].OperationID == resolution.OperationID` 校验，也**不用** `attempt.NotStarted/ConflictVersion` 覆盖结算属性：
  - 自动替代 `attempt_id` 是替代操作的 Attempt（第 0.2-4 条）；
  - `accepted_failure` / 显式 `superseded` 的 `attempt_id` 为空串；
  - `corrected` 的 `attempt_id` 是被拒 Attempt，而 `run_id` 是提交 `TaskComplete` 的结算 Run。
- 生成事件：`kind=circuitKeySettled`，`key = normalize(operation.OperationKey)`，`operationID = resolution.OperationID`，`revision = resolution.TaskRevision`，`createdAt = resolution.CreatedAt`，`decision = resolution.Decision`。
- **去重键必须与被拒操作绑定**，不能只用 `attemptID`：
  `"settle\x00" + resolution.OperationID + "\x00" + strconv.FormatInt(resolution.TaskRevision, 10) + "\x00" + resolution.Decision`。
  这样同一成功回执在一次自动替代事务里结算 5 个旧失败行时，5 个不同 `OperationID` 的结算事件都会保留。
- 键结算只清该 `key` 的计数，不因此顺带清掉另一个毫不相干键的 3 次未进展失败（保守处理“接受无关失败解封一切”的滥用风险；而替代操作本身的 `succeeded` 结果已作为 `circuitProgress` 出现在更早的修订位置）。

**（3）工作项进展事件：遍历 `facts.ItemRevisions`**

先用 `sort.SliceStable` 按 `Revision` 升序排序（SQL 已保证全序，纯函数内排序保证直接传切片的单测也确定）。按 `TaskSegmentProgressTracker.Advanced`（`internal/workitem/task_auto_continue.go:53-88`）的工作项口径推导：

- 状态：`checklistSeen := false`，`lastStatus := map[string]string{}`。
- 对每行 `row`：
  - 若 `!checklistSeen && !row.Deleted`：说明任务首次出现非删除工作项 → `checklistSeen = true`，生成 `circuitProgress` 事件（`revision = row.Revision`）。同一首次修订若有多条 item 行，生成多个 `circuitProgress` 也幂等（都是清空计数）。
  - 若 `row.Deleted`：从 `lastStatus` 删除 `row.ItemID`（对齐 `taskItemJoin` 过滤 `deleted=0` 后该项不在当前清单的语义），不生成进展。
  - 若未删除：`prev, existed := lastStatus[row.ItemID]`；仅当 `existed && prev != row.Status` 且（`row.Status` 为 `in_progress` 或 `completed`）时，生成 `circuitProgress` 事件（`revision = row.Revision`）。严格对齐 `Advanced` 的 `if !existed || previous == status { continue }`：非首个新建的条目（`existed=false`）无论初始状态为何都不算状态转入。随后 `lastStatus[row.ItemID] = row.Status`。
  - 明确不计进展：仅改 `subject/description/activeForm` 导致同状态追加一行 revision（`prev == row.Status`）、`completed` 退回 `pending`、仅把 `needs_review` 改来改去、删除清单项（防 `TaskSegmentProgressTracker` 防过的“删除重建刷进展”）。这些单元测试必须逐项覆盖。

**（4）排序与归并**

- 合并三类事件，统一排序键（稳定排序）：
  1. `revision` 升序；
  2. `createdAt` 升序（工作项 revision 事件的 `createdAt` 可填零值；首次建清单、`TaskUpdate` 状态推进与工具结果/结算来自各自事务的 `bumpTaskRevision`，跨类型不会产生同修订。同事务内 `writeItemReviewRevision` 虽可与结果决议共享 `task_revision`，但其 `status` 未变、不产生 `circuitProgress`，不影响归并）；
  3. `kind` 升序（同修订人为构造数据时先失败后重置，结果确定）；
  4. `operationID` 升序；
  5. `decision` 升序。
- 归并循环（替代现有 `streaks` 逻辑）：

```text
streaks: map[key] -> { failures int, allWrite bool }，新建时默认 allWrite=true

for ev in sortedEvents:
    switch ev.kind:
    case circuitProgress:
        清空整个 streaks（开始新的“未推进”窗口）
    case circuitKeySettled:
        delete(streaks, ev.key)
    case circuitFailure:
        if ev.runID != facts.CurrentRunID: continue   // 非当前最新 Run 的失败：不增加当前计数，也不打断当前键的连续失败序列
        s := streaks[ev.key]（不存在则 allWrite=true）
        s.failures++
        s.allWrite = s.allWrite && ev.writeRejection
        streaks[ev.key] = s
```

  - 解释“非当前 Run 失败不打断当前连续序列”：正常单任务同一时刻只有一个活跃 Run（`claimConversationTask` 第 474-480 行检查会话 busy），事件流按 `task_revision` 全局排序后，其他 Run 的失败只会排在本 Run 第一次失败之前或本 Run 结束之后；加这一条规则后即使测试人为交错不同 RunID 的失败，也严格只统计当前 Run 自己的连续失败，不会被其他 Run 的一条失败“洗断”或“加料”。
- 计算命中码（保持现有优先级）：收集 `streaks` 的 keys 排序后遍历，筛出 `failures >= taskOperationFailureThreshold(3)` 的项；若其中有 `allWrite == false` 则返回 `RunFailureOperationFailedRepeated`，否则若全是写前拒绝返回 `RunFailureWriteRejectedRepeated`；`allowSupplement=true`、`blocked=true`。无命中返回 `("", false, false)`。
- 复杂度：时间 `O((A + R + V) log R)`，空间 `O(K)` 计数（事件切片 `O(A + R + V)`），单次 `DecideTaskOperationReview` 只算一次，不二次调用 `ResumeFacts`。

#### 4.4.4 为什么这套规则同时覆盖“跨 Run 审计”与“不误打断”

| 场景 | 新算法结果 | 原因 |
| --- | --- | --- |
| 同一 Run 内 A 连续失败 3 次，模型结束本轮，无后续成功/工作项推进 | 当前熔断命中，段间停止，任务 `ready/no_progress` | 典型“未推进情况下连续三次失败”，符合契约 §5.7 |
| 同一 Run 内 A 失败 3 次后，模型改用命令 B 成功并继续干其他工作 | 熔断清零，Run 继续自动推进 | B 的 `succeeded` 在 A 之后产生，是真实进展，`circuitProgress` 清空 `streaks` |
| 同一 Run 内 A 失败 3 次后，模型只把剩余工作项 `TaskUpdate` 标为完成并提交 `TaskComplete` | 工作项实际转入 `completed` 产生 `circuitProgress` → 熔断解除 → 若证据有效则完成 | 工作项完成本身是可核实进展，无需“完成证据覆盖未解决熔断”的特权 |
| Run 1 A 失败 7 次熔断；用户补充信息开 Run 2 换 B 成功 17 次 | Run 2 一开始 `CurrentRunID=R2` 就不统计 R1 的 A 失败；B 成功进一步产生进展；`TaskComplete` 不再被旧 A 键拦截 | 旧失败保留为失败操作行审计，但不再投影当前 `CircuitBreaker` |
| Run 1 熔断后用户点普通“继续”（无补充信息） | 认领前按来源 Run 检查到未解除 `CircuitBreaker`，拒绝普通 `continue` | 防止不用新信息的空继续反复重开 |
| A 失败 1 次 → B 失败 3 次 → A 再失败 2 次（期间无任何进展事件） | A 的计数为 3（不是 4 再叠加 B 的次数），B 的计数也是 3；只要任一 key ≥ 3 且之后无进展即触发 | 与契约“同一操作键……连续三次”一致；B 的失败不会清 A 的计数，B 的成功才会作为进展清全部 |

### 4.5 `DecideTaskOperationReview` 与恢复投影优先级

#### 4.5.1 `DecideTaskOperationReview`（单赢家，不改字段语义）

按以下顺序组装返回值：

1. **硬阻塞优先**：调用现有 `taskOperationReviewBlock(facts)`；命中即原样返回（`CircuitBreaker == ""`）。
2. **基础操作扫描**：完整保留现有 `DecideTaskOperationReview` 第 28-74 行的循环和 `hasWriteConflict / hasWriteRejection` 汇总逻辑，得到 `decision`（含 `Settled / Blocker / retry_authorized / HasKnownFailures` 等现有字段）。
3. **当前熔断叠加为唯一熔断出口**：调用一次重写后的 `taskOperationCircuitBreaker(facts)`：
   - 若 `blocked == true`：返回统一构造的熔断决策（严格满足 I1），同时带上扫描出的 `HasKnownFailures`：
     - `Settled: false`
     - `Blocker: <4.2.3 的稳定文案>`
     - `DispatchBlocked: true`
     - `AllowSupplement: allowSupplement`（true）
     - `HasKnownFailures: decision.HasKnownFailures`
     - `RecoveryKind: "inspect_failure"`
     - `ReasonCode: string(code)`、`FailureCode: code`、`CircuitBreaker: code`
   - 若未命中：原样返回第 2 步的 `decision`（其 `CircuitBreaker` 为零值）。

这样所有现有消费者都无需改字段读取方式：

- `desktop_chat_runner.go:75` 继续读 `review.DispatchBlocked || review.CircuitBreaker != ""` → 当前熔断正确停止自动段推进；
- `taskCompletionBlocker` 继续读 `decision.Blocker` → 未解除当前熔断继续阻止 `TaskComplete`；
- `DecideTaskTerminal` 继续读 `OperationReview.CircuitBreaker` → 未解除当前熔断仍落 `ready/no_progress`；
- `prepareTaskContinuation` 继续读 `review.CircuitBreaker` 与 `review.DispatchBlocked`（仅改调统一 helper，见 4.5.2）。

#### 4.5.2 `prepareTaskContinuation` 补充细节

文件：`internal/storage/task_continuation_repo.go` 与唯一调用方 `internal/storage/run_repo.go:264`。

- 函数签名增加 `content string` 参数：
  `prepareTaskContinuation(ctx context.Context, tx *sql.Tx, run *Run, input *TaskContinuationInput, content string, now time.Time, policy TaskPolicy)`。
  （已用全仓 grep 确认非测试调用方只有 `run_repo.go:264`，调整参数无扩散成本。）
- 调用顺序保持在 `RunRepo.Prepare` 的 `findTaskContinuation` **之后**：命中 `RequestID` 幂等重放时直接返回原准备记录，不因后续输入差异误伤合法重放；进入新建分支后再执行非空校验。
- 在 `task` 查询完成且 `err == nil` 检查之后、政策准入与 `claimConversationTask` 之前插入非空校验：

  ```go
  if input.Action == TaskContinuationActionSupplement && strings.TrimSpace(content) == "" {
      return task, ErrTaskConflict
  }
  ```
- 政策准入改为统一 `reviewTaskOperations` 后保持现有分支：
  - `review.CircuitBreaker != ""`：要求 `input.Action == TaskContinuationActionSupplement && review.AllowSupplement`，否则返回 `task, ErrTaskNeedsReview`；由于上面已校验非空正文，这里允许 supplement。
  - 否则 `review.DispatchBlocked`：返回 `task, ErrTaskNeedsReview`。
- `taskReviewBlocksResume`、工作区身份/状态/修订号校验、`claimConversationTask` 逻辑完全不变。

#### 4.5.3 `ProjectRecoveryWithReview` 与快照组装边界（只调领域分支顺序，快照保护放在调用方）

**A. 领域纯函数 `ProjectRecoveryWithReview`**（`internal/workitem/recovery.go:166-185`）

- 保持函数签名与熔断分支条件 `if review != nil && review.CircuitBreaker != ""` **不变**（该纯函数的契约就是“信任调用方传入的已加载 review 决策”；现有 `recovery_test.go:257-297` 两个测试传 `lastRun=nil` 也预期正常投影，不应破坏其纯函数契约）。
- 只做一处调整：把现有“写冲突循环”（原 177-185 行）整体移动到 `if review != nil && review.CircuitBreaker != ""` **之前**：

  ```go
  for _, op := range operations {
      if needsWriteDecision(op) && op.ConflictVersion != "" {
          // 原样返回 RecoveryReviewOperations / review / write_conflict / [review, view_run, end]
      }
  }
  ```

- 其余分支（`retry_finalization`、`active`、`completed/ended`、`plan`、`goal`、`needs_review`、`workspace_unbound`、`capability_unavailable`、熔断分支、`verify_write`、普通 `write_rejection`、`inspect_failure` 系统错误 switch、`finish_result`/`continue_work`）顺序与内容保持不变。
- 效果：
  - 写冲突 + 当前熔断并存时，UI 显示完整 `review_operations` 卡、`review` 按钮和逐项处理入口，不被紧凑条隐藏；
  - 普通非冲突写前拒绝（`verify_write`）与当前熔断同时存在时，仍由当前熔断紧凑条优先展示——合理，因为普通写前拒绝本来就允许模型继续处理，不要求人工裁决；进入新 Run 后当前熔断消失，`verify_write` 再按现有规则出现（`TaskComplete` 本身不被 `verify_write` 阻塞，完成后任务进入 `completed` 卡片自然消失）。

**B. 跨仓储快照组装处 `ChatService.taskDTO`**（`internal/services/conversation_task_service.go`）

`task`、`items`、`operations`、`review` 已由 `GetViewWithReview` 在同一个只读事务中取得并相互一致；只有 `lastRun` 来自 `s.runRepo.Get(task.LatestRunID)` 的后续查询。为防止并发切换 Run 或 `lastRun` 查询异常时把旧 `review` 投影到不匹配的回复，在调用 `ProjectRecoveryWithReview` 前加一层调用方保护：

```go
if review != nil && (lastRun == nil || lastRun.ID != task.LatestRunID) {
    review = nil
}
projection := workitem.ProjectRecoveryWithReview(task, items, operations, lastRun, review)
```

（这里 `task` 必须使用 `GetViewWithReview` 返回的 `view.Task`，与 `review` 同一次事务快照。）

### 4.6 终态与 `completionBlockingFailure`（只改真实失败码白名单，不改开关顺序）

文件：`internal/workitem/terminal.go`

**保持 `DecideTaskTerminal` 的 switch 顺序不变：**

1. `UnknownEffect || stop == scope_changed` → `needs_review`；
2. `stop == write_conflict` → `needs_review`；
3. `OperationReview != nil && OperationReview.CircuitBreaker != ""` → `ready / no_progress`（未解除当前熔断仍阻止完成，符合 I6）；
4. `completionBlockingFailure(facts.FailureCode)` → `ready / 原 stop`；
5. `plan_generation && done` → `awaiting_plan`；
6. 有效完成候选分支（`RunStatus ∈ {done, failed}` + `CompletionRecorded` + `CompletionEvidenceReady` + `!CompletionEvidenceInvalid` + `chat/legacy`）→ `completed`；
7. 空清单记账 `ended` 分支不变（含 `!HasKnownFailures` 条件不变）。

**只修改 `completionBlockingFailure` 的 `switch code` 非阻塞白名单**，在保留现有 4 个临时 provider 码（`provider_rate_limit`、`provider_timeout`、`provider_network`、`provider_server`）的基础上，增加：

- `storage.RunFailureContextWindow`（`context_window_exceeded`）
- `storage.RunFailureContextSummary`（`context_compression_failed`）
- `storage.RunFailureIterationLimit`（`iteration_limit`）
- `storage.RunFailureNoProgress`（`no_progress`）

说明：

- 为什么包含 `RunFailureContextSummary`：工程契约 §5.7 Run 终态与穷尽收尾白名单条款已明确同时列出 `context_window_exceeded` 与 `context_compression_failed`（以及 `iteration_limit`、`no_progress`）。代码里上下文失败对应两种 Run 失败码——窗口不足 `context_window_exceeded`（`conversation_task.go:264`）和上下文压缩/摘要失败 `context_compression_failed`（`conversation_task.go:225` 及 provider `ErrorContextSummary` 映射），二者都可能发生在候选已提交后的收尾阶段，按同一候选复核规则处理。
- 为什么**不**加 `write_rejected_repeated` / `operation_failed_repeated`：它们不会写入 `Run.FailureCode`，加入只是死代码；真正未解除的同键熔断已由第 3 个 case 和 `taskCompletionBlocker` 拦截。
- `CompletionEvidenceReady` 在 `finishTaskAttempt`（`task_terminal_repo.go:177-191`）中已经通过 `taskCompletionBlocker` 检查过“工作项全部完成 + 无熔断 Blocker + 无写冲突/未消费重试/其他未结清 Blocker”，并通过 `check` 与 `CompletionEvidenceInvalid` 核对文件交付版本。因此 `internal`、`operation_evidence`、`usage_persistence`、`tool_batch_failed` 等码仍返回 `true`，继续硬阻止完成。
- Run 自身终态不改写：候选有效时任务进入 `completed`，而 `runs.status` 仍是实际执行结果（例如最后模型调用失败则为 `failed`/`error` 和对应 `failure_code`），符合 M7 第 58 行设计。

### 4.7 存储、迁移、事件与性能边界

- **零迁移**：只读现有 `conversation_task_item_revisions`、`conversation_task_operations`、`conversation_task_attempts`、`conversation_task_operation_resolutions`、`conversation_tasks`、`runs`。不修改 `0019`～`0052` 等任何已应用迁移。
- **零事件/DTO 变更**：`StreamEvent`、`ConversationTaskChangedPayload`、`RecoveryProjection`、`TaskRecoveryDTO` 均不动；事件仍只承担“触发前端重新查询”职责（工程契约 §6.4），不携带执行资格。
- **不需要生成绑定**：不执行、也不需要执行 `wails3 generate bindings`（若工作区其他改动另行要求生成，须单独处理，不能混入本修复）。
- **日志与隐私**：本方案默认**不新增 INFO/WARN 日志**（熔断属预期业务暂停，且任务事件已有触发）。如实现时为定位新增诊断日志，遵守契约 §4.3 / §10：只记 `task_id`、`run_id`、`reason_code`、`failure_count`、`observed_at` 等受控字段；禁止记录命令原文、工具参数/结果、工作项标题/正文、用户输入和宿主路径。`TaskItemProgressFact` 不加载标题正文，天然减少内存与泄露面。

---

## 5. 前端详细设计（在当前未提交改动上收窄，不覆盖用户工作）

### 5.1 工作区前置说明

当前工作区未提交的前端降噪改动已经把：

- `TaskDecisionCard.vue` 的紧凑判断写成了 `props.task.recovery.kind === 'inspect_failure'`；
- `AssistantMessage.vue` 的错误框与 `RunDiagnostics` 隐藏条件也写成了 `messageTask?.recovery.kind === 'inspect_failure'`；
- `taskPresentation.ts` 新增 `taskCompactDescription`，并给非熔断系统错误也返回了紧凑文案；
- `MessageList.test.ts` 把 `usage_persistence` 的断言改成了“不显示 `usage_persistence`”。

这些文件与系统托盘未提交改动（`WindowChrome.vue`、`App.vue`、`internal/app/*`、`api/index.ts` 等）同时存在于工作区。**实施时不得 `git checkout --` 或整文件覆盖回 HEAD**，只能在现有文件内容上把熔断谓词收窄。

### 5.2 `frontend/src/composables/taskPresentation.ts`

1. 新增并导出唯一共享谓词（放在 `taskDisplayStatus` 或 `taskCompactDescription` 附近）：

   ```ts
   export function isTaskCircuitPause(task: ConversationTaskDTO): boolean {
     return task.recovery.kind === 'inspect_failure' &&
       (task.recovery.reasonCode === 'write_rejected_repeated' ||
        task.recovery.reasonCode === 'operation_failed_repeated')
   }
   ```

2. `taskDisplayStatus`：保持当前工作区实现（`inspect_failure` 统一显示 `已暂停`，不再出现 `执行中断` 标签）。`taskHeaderStatus` 保持 `已暂停` 对应 `type: 'default'`、非 active。
3. `taskDescription` 更新两类熔断的完整说明（去掉“失败历史不会自动清零，不要原样重放”的错误承诺）：
   - `write_rejected_repeated`：`'同一写入连续三次未执行，已暂停自动推进。可查看执行详情，或补充新信息后重试。'`
   - `operation_failed_repeated`：`'同一操作连续三次失败，已暂停自动推进。可查看执行详情，或补充新指令后继续。'`
4. `taskCompactDescription` 只对两类熔断返回紧凑文案，其他输入回退到 `taskDescription(task)`，不再为系统错误提供紧凑文案：

   ```ts
   export function taskCompactDescription(task: ConversationTaskDTO): string {
     if (isTaskCircuitPause(task)) {
       return task.recovery.reasonCode === 'write_rejected_repeated'
         ? '同一写入连续三次未执行，已暂停自动推进。'
         : '同一操作连续三次失败，已暂停自动推进。'
     }
     return taskDescription(task)
   }
   ```

5. `taskNeedsDecision`、`taskDecisionActions`、`operationReviewActions` 均不改：紧凑条的展开区仍然只渲染 `allowedActions` 允许的动作（`view_run / supplement / end`），前端不自行增加权限。

### 5.3 `frontend/src/components/TaskDecisionCard.vue`

- 引入 `isTaskCircuitPause`；将局部计算属性改为 `const inspectFailure = computed(() => isTaskCircuitPause(props.task))`。模板中的 `inspectFailure`、`is-inspect-failure` CSS 类名与 `compactDescription` 绑定全部保持不变，减少样式和选择器改动。
- 结果：
  - 两类真熔断：根节点带 `is-inspect-failure` 紧凑样式类，默认 `expanded=false`，显示 `TaskStatusBadge` + 紧凑文案 + `查看详情`，详情区 `v-show` 隐藏，不显示红色标题/重复诊断。
  - `usage_persistence`、`operation_evidence`、`tool_batch_failed`、`internal`：不满足谓词，`is-inspect-failure` 不生效，完整卡片默认展开，直接显示操作按钮和具体 `description`，不需要用户多点一次“查看详情”。
- 展开状态复位：
  - 把现有 `watch(() => props.task.lastRunId, () => { expanded.value = false })` 扩展为同时监听 `task.id`：

    ```ts
    watch(() => [props.task.id, props.task.lastRunId], () => { expanded.value = false })
    ```

  - 同一任务、同一 `lastRunId` 下因工具回执/任务修订触发的普通刷新**不会**改变数组元素值（Vue watch 对源返回新数组时按元素比较，注意：为稳妥起见推荐写成两个来源 `watch([() => props.task.id, () => props.task.lastRunId], () => { expanded.value = false })`），因此用户手动展开后不会被每次刷新强制收起；切换任务或进入新 Run 时自动收起。
- 不使用 `noticeId`、`presentation`；不改动 `resolve(...)`、`runAction(...)` 和逐项操作裁决模板。

### 5.4 `frontend/src/components/AssistantMessage.vue`

- 引入 `isTaskCircuitPause`；将当前未提交的 `inspectFailureTask` 重命名为 `circuitPauseTask`，定义固定为：

  ```ts
  const circuitPauseTask = computed(() => props.messageTask ? isTaskCircuitPause(props.messageTask) : false)
  ```

- 模板中三处条件同步替换：
  - `:class="{ 'error-box': showFailure && !circuitPauseTask }"`
  - `<div v-if="showFailure && !circuitPauseTask" role="alert">`
  - `<RunDiagnostics v-if="showFailure && !circuitPauseTask" ... />`

- 结果：真熔断不显示重复的红框与 `RunDiagnostics`；非熔断的 `inspect_failure`（如 `usage_persistence`）若 Run 状态为 error 且无 `pauseReason`，仍正常显示错误框、`taskFailureDescription` 和可展开诊断。

### 5.5 `frontend/src/components/MessageList.vue`（不改实现，只核对测试）

- `MessageList.vue` 当前未修改（git status 中只有 `MessageList.test.ts`），**本方案不要求改动 `.vue` 挂载实现**。
- 理由：`replies` 按 `runId` 索引、`inline` 按 `reply.id` 存单个 task、`v-for` key 用 `m.id` / `task.id`，同一回复不会插两张卡；续作后 `task.lastRunId` 指向新 Run，旧 Run 回复自然不再挂载当前任务卡。
- 只有历史 Run 自身真实 `status === 'error'` 且无任务卡时保留其自己的错误摘要——这是历史事实展示，不应隐藏。

---

## 6. 规则与文档同步（阶段 1 已落盘并完成审计）

按项目宪章 §4.1 与 §5.2，`.rule/` 是唯一规则权威来源；代码实现不得违反未修订的 MUST 条款。阶段 1 规则修订已落盘到当前工作区（`.rule/engineering-contract.md`、`.rule/contract-index.md`），并于落盘后按用户要求做了对照源码的一致性审计与修正。为避免在方案里复制第二份规则正文导致再次漂移，本节只给出**条款位置映射与要点核对清单**，精确规范文本以 `.rule/engineering-contract.md` 为准。若后续执行 Git 提交，`.rule/` 按契约 §11.2 单独成 `docs(rule): ...` 提交，但须遵守 §9.2 的分支交付约束。

### 6.1 已落盘规则条款映射（`.rule/engineering-contract.md`）

> 行号仅为当前工作区快照参考（因原第 156 行拆为 4 条，其后行号已顺延），实施与评审时以“节号 + 条款主题”定位。

| 条款位置（主题锚点） | 当前落盘要点 | 本方案对应实现章节 |
| --- | --- | --- |
| §5.7 普通任务预算与约束（约 148 行） | 普通聊天自动推进约束列表明确包含“同键无进展熔断”，消除“只受……约束”遗漏熔断的冲突 | §3-A、§4.1、§4.5 |
| §5.7 不打断不等于不展示（约 155 行）与 §5.8 工具准入与核对投影（约 173 行） | 非专项裁决的核对类恢复投影允许动作限定为 `view_run` / `continue`（仅普通可续作核对，熔断禁止）/ `supplement` / `end`；`review`、`recheck`、`retry_sync`、绑定/设置/计划/Goal 等专项入口动作按各自条款提供，不受该四动作集合限制 | §4.5.3、§5.2、§8.1-C |
| §5.7 同键无进展熔断的当前窗口与计数（约 156 行） | `CurrentRunID = task.LatestRunID`（同一事务快照）；按 `task_revision` 统计该 Run 内同规范化 `operation_key` 跨行跨段已提交 `failed`；非当前 Run 失败不计入也不打断；**无进展窗口内累计、不要求三次紧挨**；禁止调用方任意 `runID` 另选窗口；空 `CurrentRunID` 纯函数返回不熔断；历史保留审计 | §4.3、§4.4、I7 |
| §5.7 同键熔断的进展复位、事件归属与分类（约 157 行） | 按 `resolution.task_revision` / 清单项任务修订升序归并；首次非删除清单锁存（删光重建不算首次）、工作项转入 `in_progress`/`completed`、新 `succeeded`/`verified_applied` 清全部键；同状态文案/`needs_review`/删除/回退不算；`accepted_failure`/`superseded`/`corrected` 按被拒 `resolution.operation_id` 的键单独清零；自动替代共享替代 AttemptID 不得丢弃或折叠；归属取 `attempt.run_id/not_started/conflict_version` 快照；两类细分码及多键优先 `operation_failed_repeated`；政策字段不变量（含 `AllowSupplement=true`、`RecoveryKind="inspect_failure"`）；硬阻塞优先且 `CircuitBreaker=""`、`AllowSupplement=false` | I1、I2、I8、§4.4、§4.5.1 |
| §5.7 当前熔断的阻塞、恢复投影与续作准入（约 158 行） | 未解除当前熔断阻止 `chat`/`legacy` 自动段推进与终态自动完成，并阻止 `TaskComplete`/`RecordCompletion`；写冲突、`retry_authorized`（`Blocker != ""`、`DispatchBlocked=false`）、高风险未知各自独立；`ProjectRecoveryWithReview` 在终态重试/活动态/终态任务/Goal/Plan/工作区配置/写冲突 `review_operations` 等更高优先级分支之后落到熔断才投影 `inspect_failure`，任何分支不得因熔断给普通 `continue`；续作认领前按来源 `task.LatestRunID` 拒绝普通 `continue`，仅允许 `AllowSupplement=true` 的非空 `supplement`；空白正文存储层拒绝；新 Run 不继承旧熔断 | I3–I6、§3-B/C、§4.5.2、§4.5.3 |
| §5.7 熔断段末落库事实与检查点边界（约 159 行） | 段末仅因熔断停止时 Run 按真实结果落库（通常 `done`、空 `failure_code`、空 `stop_reason`），细分码只进政策 `CircuitBreaker` 与恢复 `reasonCode`，任务 `ready`/`no_progress`；只在段间、完成、终态、恢复/续作准入检查点判定，禁止工具执行前或模型生成前同键拦截/封键（含 `BeginOperation` 前拦截）；`toolLoopGuard` 兜底；Goal/计划按专属状态机与预算推进 | §4.1、§4.6、E2、I9 |
| §5.7 Run 终态与穷尽收尾白名单（约 162 行） | `Run` 状态非 `done`/`failed` 不得确认完成；穷尽白名单 = 4 个 provider 临时码 + `context_window_exceeded`、`context_compression_failed`、`iteration_limit`、`no_progress`；条件为候选有效、工作项全完成且无 `needs_review`、无当前熔断及其他操作完成阻塞、交付证据复核通过；白名单外非空 `failure_code`（含 `internal`/`operation_evidence`/`usage_persistence`/`tool_batch_failed` 等）仍阻止；Goal/计划按各自验收条款 | I6、§4.6、§8.1-B、S8 |
| §8.4 同键熔断验收测试（约 265 行） | 生产政策同一事务快照取 `task.LatestRunID`；限定改动范围为同键熔断相关改动；SQLite 测试按场景经相关公开 repo 方法提交数据（明确 `WorkItemRepo.RecordCompletion` 等接收者），覆盖非相邻累计、共享 AttemptID、终态非 `done`/`failed` 矩阵等；段间推进、无执行前封键与 `toolLoopGuard` 由 Engine/Runner 集成测试覆盖；禁止只用手工 `Facts` | §8.1–§8.3 |

### 6.1.1 落盘后审计对初版规则文本的修正记录（已合入上表落盘文本）

初版规则落盘后审计发现 6 处若不修正会导致实现违反 MUST 或测试口径分裂的问题，已全部在 `.rule/` 与本方案同步修正：

1. **“核对类投影只能提供查看执行/继续/补充/结束”会误禁 `review` 动作**：`review_operations` 的 `AllowedActions` 含 `TaskActionReview`（`recovery.go:179-183`），`recheck_workspace`、`retry_finalization` 也各有 `recheck`/`retry_sync`。已改为只约束“非专项裁决的核对类恢复投影”，并显式豁免专项动作。
2. **“`CircuitBreaker != ""` 时恢复投影必为 `inspect_failure`”与更高优先级分支冲突**：写冲突 `review_operations`（本方案 §4.5.3-A 移到熔断前）、Goal/Plan 专属分支（E6）与终态重试分支均不返回 `inspect_failure`。已区分政策结构体 `RecoveryKind` 字段与最终 `ProjectRecoveryWithReview` 投影，并明确更高优先级分支清单与“任何分支不给普通 `continue`”。
3. **“连续三次”与“首次建立非删除清单”存在歧义**：可能被实现成 `lastKey == key` 相邻三连，或清空清单再建项刷“首次进展”。已明确“无进展窗口内累计、不要求紧挨”与“首次建立状态锁存（删光重建不算首次）”；同时审计发现本方案原 §4.4.3(3) 伪代码 `!existed || prev != row.Status` 与 `TaskSegmentProgressTracker.Advanced` 的 `if !existed || previous == status { continue }` 不符（会把非首个新建 `in_progress` 项误算进展），已改为 `existed && prev != row.Status && ...` 并加括号消除优先级歧义。新增 U18、U19、U20 锁定。
4. **硬阻塞优先级、政策字段 `RecoveryKind`/`AllowSupplement` 与 `retry_authorized` 不变量未写全**：初版只写 `Settled/DispatchBlocked/Blocker` 三项，遗漏 I1/I2/I4 中其余消费者依赖的不变量。已完整写入规则（政策 `AllowSupplement=true`、`RecoveryKind="inspect_failure"`，硬阻塞优先且 `CircuitBreaker=""`、`AllowSupplement=false`，`retry_authorized` 保持 `DispatchBlocked=false`）。
5. **穷尽收尾白名单缺少 Run 状态边界且未点名硬错误码**：初版未明确 `cancelled` 等非 `done`/`failed` Run 不得完成，也未点名 `internal` 等硬错误码与 Goal/计划来源边界。已补齐，与 `finishTaskAttempt`（`task_terminal_repo.go:154`）和 `DecideTaskTerminal`（`terminal.go:34-35`）一致。
6. **§8.4 测试条款过度捆绑且方法名不精确**：初版要求任何“完成提交”改动都跑全部方法并要求 Engine 覆盖 SQLite 矩阵，`RecordCompletion` 未写接收者。已把范围限定为同键熔断相关改动，明确 `WorkItemRepo.RecordCompletion` 等真实接收者，按场景调用相关方法，并把 SQLite 矩阵与 Engine/Runner 场景分工写清（与本方案 §8.2/§8.3 一致）。另补 §5.7 普通任务预算条款“普通聊天自动推进只受……约束”遗漏“同键无进展熔断”的冲突。

### 6.2 `.rule/contract-index.md`（已同步）

- A 段主题索引已覆盖 §5.7 与 §8.4（原条目无需改标题）。
- B 段“会话任务 / 工作项……”关键词行末尾已追加 4 个关键词：`无进展熔断`、`熔断进展复位`、`最新 Run 熔断窗口`、`收尾失败码白名单`；未新建索引章节。

### 6.3 设计文档同步状态

| 文档 | 当前状态 | 同步内容 |
| --- | --- | --- |
| `docs/m7-work-items.md` | **已同步（代码已落地，实施状态说明已更新）** | 头部新增实施状态说明（代码与自动测试已完成，原生 EXE 验收待用户执行，既有历史验收记录不代表新口径已通过真机验收）；§2.1 表补 `ready` 熔断进入条件与第 4 批 `no_progress` 阈值、Run `done`/空 `failure_code` 与任务 `ready/no_progress` 区分；§2.3 区分政策 `RecoveryKind` 与最终恢复分支优先级、前端按 `reasonCode` 紧凑、8 码穷尽白名单与 `done`/`failed` 边界、显式替代/纠正/接受失败的准确匹配规则（`file_write` 显式替代按同路径非同键，Shell 按同键）、消除 Shell 是否须结算失败的自相矛盾；§5 边界句同步 |
| `docs/task-runtime-redesign.md` | **已同步** | `toolLoopGuard` 第 4 批触发 `no_progress`；当前最新 Run 非相邻无进展累计三次、检查点判定与禁止执行前封键、进展/结算复位；续作非空 `supplement` 与新 Run 不继承旧熔断 |
| `docs/ui-design-spec.md` | **已同步（仅改本轮相关的既有未提交句子）** | 将原“所有 `inspect_failure` 默认收起”收窄为仅两类熔断 `reasonCode` 收起，其他系统/持久化错误保持完整诊断卡与错误说明 |
| `docs/ui-copywriting.md` | **已同步（仅改本轮相关的既有未提交句子）** | 两类熔断补充信息统一为“仅在允许时”（对应 `allowSupplement`），紧凑段落同步收窄到两类 `reasonCode`，非熔断 `inspect_failure` 保留完整诊断卡 |
| `docs/architecture-design.md` | **无需为本方案改动** | 架构层只引用 §5.7 原则，无与本规则冲突的熔断计数描述（其中未提交的 D11 系统托盘段落属于托盘工作，保持不动） |
| 本文件（`docs/task-interruption-recovery-plan.md`） | 已同步为“已实施（待真机验收）” | 2026-12-25 阶段 2–3 代码与自动测试已完成并写入实施记录（见 §14.2）；用户完成 M1～M6 原生验收后再回填验收结论与日期，不提前填写已通过 |

> 其他文档引用说明：`docs/superpowers/plans/2026-12-1*.md` 为历史实施计划（记录当时口径，不回改历史记录）；`docs/run-reliability-repair-plan.md:357`、`docs/document-generation-design.md:1447` 等其他专题文档中的旧版跨 Run / 替代提示片段，若后续实施对应专题条目，须以本次修订后的 §5.7 与 M7 迁移口径为准，本次不扩散改写其未实施条目。

---

## 7. 代码改动清单汇总

### 7.1 后端生产代码

| 文件 | 修改内容 |
| --- | --- |
| `internal/agent/operation_review_guard.go` | **删除文件**（移除执行前同键拦截） |
| `internal/agent/run_tools.go` | 删除 `run.context.CheckOperationCircuit` 装配 |
| `internal/tools/guard.go` | 从 `RunContext` 删除 `CheckOperationCircuit` 字段与注释 |
| `internal/tools/task_effect.go` | 删除 `invokeRecordedEffect` 中的 `rc.CheckOperationCircuit` 调用块（283-291 行），其余操作登记/回执逻辑不动 |
| `internal/tools/builtin/shell_exec.go` | 替换 169 行失败尾部文案，删除“Shell 可 TaskComplete 显式接受失败”误导 |
| `internal/tools/builtin/workitem_tools.go` | 更新 `SupersededOperationIDs` schema 描述与 `TaskComplete` 主描述，防猜 ID、防被拒盲重试 |
| `internal/storage/task_settlement_policy.go` | 新增 `TaskItemProgressFact` 与 `ItemRevisions`、`CurrentRunID`；从 Decision 删除 `Facts`；新增 `loadTaskItemProgressFacts` 与 `reviewTaskOperations`；改造 `ReviewOperations` 和 `ReviewOperationsForRun`（单只读事务、Run 结束后也返回真实判定、不再调 `ResumeFacts`） |
| `internal/storage/task_checkpoint_repo.go` | 新增 `GetViewWithReview`：单只读事务内一次加载 facts 并同时返回 `View` 与 `Review` |
| `internal/storage/task_terminal_repo.go` | `loadTaskOperationReview`、`taskEmptyOperationsSettled`、`taskCompletionBlocker` 统一走 `reviewTaskOperations`；保留工作项完成检查与 `Blocker` 返回逻辑 |
| `internal/storage/task_continuation_repo.go` | `prepareTaskContinuation` 增加 `content string`；存储层拒绝空白 `supplement` 正文；认领前用统一 `reviewTaskOperations` 做来源 Run 熔断/硬阻塞准入 |
| `internal/storage/run_repo.go` | `Prepare` 调用 `prepareTaskContinuation` 时传入 `input.Content`（保持在 `findTaskContinuation` 幂等重放之后） |
| `internal/workitem/operation_review.go` | 重写熔断事件构建、全序排序、进展复位与键结算复位、当前 Run 失败过滤、去重键；删除 `CheckTaskOperationCircuit` 与 `onlyOperationKey`；更新熔断 `Blocker` 文案；保持其他字段语义不变 |
| `internal/workitem/recovery.go` | 仅把写冲突循环移到 `review.CircuitBreaker` 分支之前；熔断分支条件与其余分支不变（保持纯函数契约） |
| `internal/workitem/terminal.go` | 仅扩充 `completionBlockingFailure` 白名单（增加 `RunFailureContextWindow`、`RunFailureContextSummary`、`RunFailureIterationLimit`、`RunFailureNoProgress`）；switch 顺序不动 |
| `internal/services/conversation_task_service.go` | `taskDTO` 改用 `GetViewWithReview` 的同一快照结果，删除第二次 `ReviewOperations` 调用；调用纯函数前加 `review != nil && (lastRun == nil || lastRun.ID != task.LatestRunID)` 时置空 `review` 的快照保护；DTO 结构不变 |

### 7.2 前端代码（在现有未提交内容上修改）

| 文件 | 修改内容 |
| --- | --- |
| `frontend/src/composables/taskPresentation.ts` | 新增 `isTaskCircuitPause`；更新两类熔断 `taskDescription`；收窄 `taskCompactDescription` |
| `frontend/src/components/TaskDecisionCard.vue` | 紧凑条件改用 `isTaskCircuitPause`；展开复位改为 `watch([() => props.task.id, () => props.task.lastRunId], ...)` |
| `frontend/src/components/AssistantMessage.vue` | 错误框与 `RunDiagnostics` 的隐藏条件改用 `isTaskCircuitPause` |
| `frontend/src/components/MessageList.vue` | **不改实现** |

### 7.3 测试文件

- 修改/扩充：`internal/workitem/operation_review_test.go`、`internal/workitem/terminal_test.go`、`internal/workitem/recovery_test.go`、`internal/workitem/operation_settlement_integration_test.go`、`internal/services/conversation_task_service_test.go`、`internal/agent/task_auto_continue_test.go`、`internal/agent/tool_loop_test.go`（仅确认行为不回退，不改现有断言）、`internal/tools/builtin` 中 Shell 失败文案相关测试（若无则新增小测试）。
- 新增：`internal/storage/task_circuit_review_test.go`（集中放 S1～S8 的 SQLite 集成测试，保持 `storage` 包内，不挤入无关测试文件）。
- 迁移：`internal/agent/operation_review_guard_test.go` 中保留模型纠正恢复测试，移到 `internal/agent/task_operation_feedback_test.go` 后删除原守卫测试文件。
- 前端：`frontend/src/composables/taskPresentation.test.ts`、`frontend/src/components/TaskDecisionCard.test.ts`、`frontend/src/components/MessageList.test.ts`。

---

## 8. 测试方案

### 8.0 现有测试基线适配清单（先改这些，避免误把旧口径断言当回归）

实现新算法后，以下**现有**测试会因为输入结构或旧跨 Run 口径改变而失败，属于预期内的测试更新，必须按下面精确方式改写，不能靠给纯函数加“兼容旧行为”后门来让它们硬过：

1. `internal/workitem/operation_review_test.go` 的 `reviewFailureFacts`（第 11-31 行）：
   - 构造 `TaskOperationReviewFacts` 时补上 `CurrentRunID: "run"`，与新必填窗口一致。
2. 同文件 `TestTaskOperationCircuitBreakerCountsAcrossRowsAndRuns`（第 33-42 行）：
   - 该测试名与断言明确要求“跨 Run 累计触发当前熔断”，正是本次修订的 §5.7 口径。
   - 拆成两个测试：
     - `TestTaskOperationCircuitBreakerCountsAcrossRowsInCurrentRun`：3 次失败全部属于 `CurrentRunID` 但分属不同 `OperationID` / 模拟不同段 → 断言命中熔断；
     - `TestTaskOperationCircuitBreakerDoesNotInheritPriorRunFailures`：其中 1 次失败属于旧 `run-2`、`CurrentRunID="run"` 只有 2 次失败 → 断言 `CircuitBreaker == ""`。
3. 同文件 `TestTaskOperationCircuitBreakerResetsAfterEffectiveSuccess`（第 70-99 行）：
   - 现有构造把 success 放在 `run-2`、前 5 次失败放在 `run`，后面 2 次失败也在 `run-2`。改为同一当前 Run（统一 `RunID="run"`）下的“失败 3 次 → 同键或异键 `succeeded` → 再失败 1～2 次不熔断、满 3 次才熔断”，让测试真正验证“进展复位”而不是被 Run 过滤顺带掩盖。
4. `internal/workitem/operation_settlement_integration_test.go:240-245`（`TestReusedWriteOperationCircuitBreakerUsesPersistedAttemptResults` 内手工 `DecideTaskOperationReview(TaskOperationReviewFacts{...})`）：
   - **删除手工拼 `TaskOperationReviewFacts`**（这里没传 `CurrentRunID` 和 `ItemRevisions`，且绕过仓储），改为调用真实仓储入口 `f.tasks.ReviewOperations(ctx, view.Task.ConversationID, view.Task.ID)` 获取决策后再断言 `CircuitBreaker` 与 Attempt 元数据。
5. 同文件 `TestWriteCircuitBreakerAllowsOnlyExplicitSupplement` 的 Run 收尾（第 272-277 行）：
   - 现状手工向 `runs.Finish` 传 `MessageStatus: StatusError, FailureCode: string(storage.RunFailureWriteRejectedRepeated)`，这不是真实生产段末熔断路径（第 0.2-6 条）。
   - 改为模拟真实段末收尾：`MessageStatus: storage.StatusDone`、`FailureCode: ""`、`StopReason: ""`，让 `DecideTaskTerminal` 根据已落库的 3 次写前拒绝事实自行得出 `CircuitBreaker` 并把任务写成 `ready / no_progress`；随后继续断言普通 `continue` 被拒 `ErrTaskNeedsReview`、非空 `supplement` 被接受。把第 285 行 `"补充信息"` 保持非空（新增空白正文失败断言放 S1）。
6. `internal/workitem/terminal_test.go:47-54`“终态复核同键熔断阻止完成”和 `internal/workitem/recovery_test.go:257-297` 两个 `lastRun=nil` 的熔断纯函数测试：
   - **保持不变**，它们分别锁定 I6 和纯函数契约，应当继续原样通过。
7. `internal/workitem/operation_settlement_integration_test.go` 及 `task_recovery_test.go` 中依赖 `errors.Is(err, ErrTaskConflict)` 的断言：
   - 保持不变（本方案不改 `RecordCompletion` 的错误包装类型）。

### 8.1 纯领域单元测试（`internal/workitem`）

#### A. 熔断计数与进展复位（`operation_review_test.go`）

| 编号 | 用例 | 精确断言 |
| --- | --- | --- |
| U1 | 当前 Run 同键跨 3 个不同操作行各失败 1 次，无进展 | `CircuitBreaker == operation_failed_repeated`，`Settled=false`，`DispatchBlocked=true`，`Blocker != ""`，`AllowSupplement=true`，`RecoveryKind="inspect_failure"`，`ReasonCode` 同 `CircuitBreaker` |
| U2 | 同一操作行复用（Attempt1～3 的 `AttemptID` 不同、`operation.RunID` 被改成最新 Run） | 计数仍按各 `attempt.RunID` 归属；`writeRejection` 分类取各 Attempt 的 `NotStarted/ConflictVersion` 而非当前行字段 |
| U3 | 3 次失败全部满足 `file_write` + `NotStarted` + 空冲突；其中 1 次改为非未启动或带 `ConflictVersion` | 前者码为 `write_rejected_repeated`；后者按现有 `allWrite=false` 规则为 `operation_failed_repeated`（锁定既有分类口径） |
| U4 | 当前 Run 同键失败 3 次后，**不同操作键 B** `succeeded` 一次 | `CircuitBreaker == ""`，`DispatchBlocked == false`（后续成功作为进展清全部键） |
| U5 | 当前 Run 同键失败 3 次后，`ItemRevisions` 中某工作项从 `pending` 变为 `in_progress` 或 `completed` | 熔断解除，`CircuitBreaker == ""` |
| U6 | 当前 Run 同键失败 3 次后，仅发生以下事件：同状态 `in_progress → in_progress`（改标题）、`completed → pending`、`needs_review` 变化、删除已有工作项 | 均**不**产生进展事件，熔断仍然保持 |
| U7 | 任务尚无清单，同键失败 3 次后首次 `TaskCreate`（`ItemRevisions` 首次非删除行，状态可为 `pending`） | 与 `Advanced` 首次建清单口径一致，产生 `circuitProgress` 解除熔断 |
| U8 | A 失败 3 次 → B 成功（进展）→ A 再失败 1 次 | A 当前计数从 0 重算为 1，`CircuitBreaker == ""`；再补 2 次 A 失败后才重新达到 3 |
| U9 | `CurrentRunID="run-2"`：历史 `run-1` 同键已失败 7 次，`run-2` 内 0 次失败 | `CircuitBreaker == ""`；历史 `failed` 决议完整保留在输入中不被修改 |
| U10 | `CurrentRunID="run-2"`：`run-2` 的 A 失败 2 次之间交错一条 `run-1` 的 A 失败，随后 `run-2` 再失败 1 次（中间无进展） | 只统计 `run-2` 的 3 次失败，命中熔断；非当前 Run 的失败既不增加也不打断当前计数 |
| U11 | 当前 Run 同键失败 3 次后，收到该键的 `accepted_failure`（`AttemptID=""`、`RunID` 为另一结算 Run） | 该键清零，熔断解除；若同任务另一键 C 也有 3 次未进展失败，C 不被该键结算顺带清除 |
| U12 | **自动替代真实形态**：两条不同被拒操作 `op1`（key A）、`op2`（key B）的 `superseded` 决议共享 `replacement.AttemptID` 和相同 `task_revision`，`Attempt` 的 `OperationID` 是第三个替代操作 `op3` | 两条结算事件**都不被丢弃、不被折叠**：key A 和 key B 各自的计数都被清零；若 `op3` 的 `succeeded` 也在流中，其 `circuitProgress` 清空全部键 |
| U13 | 去重与幂等：重复追加同一 `AttemptID` 的同一 `failed` 决议切片；重复追加同一 `(OperationID, TaskRevision, Decision)` 结算行 | 不重复增加失败、不重复产生不同结果（确定性幂等） |
| U14 | 旧数据无 `resolution.AttemptID` 且 `resolution.TaskRevision != operation.ResultRevision`（操作行已被后续尝试复用） | 不用当前行最新 Attempt 猜测旧结果，跳过该条；硬阻塞如该任务另有 `review_required` unknown 仍正常阻塞 |
| U15 | `pending`、普通 `unknown` 穿插在同键失败之间 | 不计入失败次数，也不重置连续失败（忽略重复回包/待处理/普通未知） |
| U16 | 硬阻塞与熔断同时满足 | 返回硬阻塞：`CircuitBreaker == ""`、`DispatchBlocked=true`、`Settled=false`、`AllowSupplement=false`、`RecoveryKind="review_operations"`、`ReasonCode="operation_unknown"` |
| U17 | `CurrentRunID=""` | 返回不熔断（绝不退化为全历史熔断） |
| U18 | 当前 Run 内无进展窗口中 A、C 交错失败：A → C → A → C → A（其他键失败穿插，无成功/工作项推进/键结算） | A 的窗口累计为 3，命中熔断；防止误实现为“紧挨着的连续三次（`lastKey == key`）”（契约 §5.7 当前窗口与计数条款） |
| U19 | 首次建清单锁存：建项（rev1，`checklistSeen` 置真）→ 全部删除（rev2，`Deleted=true`）→ 新建 `pending` 项（rev3）→ 同键失败 3 次（rev4–6）且无其他事件 | rev3 因 `checklistSeen` 已锁存不算“首次建立非删除清单”，rev4–6 之后无任何进展事件，熔断命中（防“删光重建刷首次进展”） |
| U20 | 非首个新建项不计状态转入：任务已有清单项 → 同键失败 2 次 → 新建一个状态直接为 `in_progress` 的条目（`existed=false`）→ 同键再失败 1 次（期间无其他事件） | 该新建条目不产生 `circuitProgress`（对齐 `Advanced` 的 `!existed` 跳过逻辑），同键计数达到 3，熔断命中 |

#### B. 终态矩阵（`terminal_test.go`）

1. **白名单放行**：对 `context_window_exceeded`、`context_compression_failed`、`iteration_limit`、`no_progress` 及原有 4 个 provider 临时码逐一测试：
   - `RunStatus` 分别为 `done` / `failed`，`CompletionRecorded=true`、`CompletionEvidenceReady=true`、`CompletionEvidenceInvalid=false`，无 UnknownEffect、无熔断、非写冲突停因 → 任务 `State=completed`、`StopReason=""`。
2. **白名单附带条件不满足时不放行**：上述每个码在以下任一条件下仍不得完成：
   - `CompletionEvidenceReady=false`；
   - `CompletionEvidenceInvalid=true`；
   - `UnknownEffect=true` 或 `StopReason=scope_changed`；
   - `StopReason=write_conflict`；
   - `OperationReview.CircuitBreaker != ""`（即便候选字段为 true，显式锁定 I6“未解除当前熔断优先阻止完成”）；
   - `RunStatus` 不是 `done` / `failed`（例如 `cancelled`）→ 不进入 `completed`，保持 `ready`（锁定契约 §5.7 非 `done`/`failed` 不得确认完成）。
3. **硬错误绝不放行**：`internal`、`operation_evidence`、`usage_persistence`、`tool_batch_failed`、`provider_auth`、`provider_quota`、`provider_invalid_request`、`model_not_found` 即使有 `CompletionRecorded=true, CompletionEvidenceReady=true` 也必须阻止完成。
4. **空清单结束记账边界不变**：`CircuitBreaker` 或 `HasKnownFailures` 存在时不得误判 `ended`。

#### C. 恢复投影（`recovery_test.go`）

1. 写冲突操作 + `review.CircuitBreaker != ""` 同时存在 → `Kind == review_operations`、`PrimaryAction == review`、`ReasonCode == write_conflict`、`AllowedActions` 含 `review`、不含 `inspect_failure` 紧凑分支。
2. 纯当前熔断 → `Kind == inspect_failure`，`ReasonCode` 为细分熔断码，`AllowedActions` 为 `view_run`、`supplement`、`end`（`AllowSupplement=true`）。
3. 保持现有纯函数契约测试 `TestProjectRecoveryUsesSharedCircuitBreakerDecision` 与 `TestProjectTaskRecoveryGeneralCircuitAllowsExplicitSupplement` 原样通过（传入 `lastRun=nil` + 非空 `review.CircuitBreaker` 仍返回 `inspect_failure`）。
4. 非熔断 `inspect_failure`（`internal`、`usage_persistence`、`operation_evidence`、`tool_batch_failed`）在 `CircuitBreaker == ""` 时仍返回 `inspect_failure` 及原有 `allowedActions` 规则（有副作用可能时不给 `supplement`）。

**Service 快照保护测试**（`internal/services/conversation_task_service_test.go`）：覆盖 4.5.3-B 的 `taskDTO` 前置保护逻辑——当 `lastRun == nil` 或 `lastRun.ID != task.LatestRunID` 时即使 `review.CircuitBreaker` 非空也不向该回复投影熔断卡；当 `lastRun.ID == task.LatestRunID` 且恢复 `inspect_failure` 时正常投影。由于 `lastRun` 与 `GetViewWithReview` 分两次查询、难以靠时序稳定制造竞争窗口，建议把“组装 `task/items/operations/lastRun/review` 并调用 `ProjectRecoveryWithReview`”抽成 `conversation_task_service.go` 内一个 10 行左右的未导出纯组装函数（不新增导出 API），对它直接传不匹配 `lastRun` 做确定性单测，`taskDTO` 本体调用该函数。

### 8.2 真实 SQLite 仓储集成测试（禁止手搓 `Facts`）

以下测试必须使用临时目录 / 测试 DB，按场景通过真实仓储公开方法（`RunRepo.Prepare`、`WorkItemRepo.BeginOperation`/`FinishOperation`、`ConversationTaskRepo.ResolveOperation`、`WorkItemRepo.RecordCompletion`、`RunRepo.Finish` 中与场景相关的调用；涉及核验决议或用户结算的用例经 `ResolveOperation` 走真实路径）提交数据，与工程契约 §8.4 一致：

| 编号 | 场景 | 关键步骤与断言 |
| --- | --- | --- |
| S1 | **用户问题完整复现与治愈** | Run 1：创建 1 个工作项，用同一 Shell 规范化键（`not_started=false`）通过 `BeginOperation`/`FinishOperation` 登记 7 次失败（产生多个不同 `operation.ID`、同一 `operation_key`）→ `RunRepo.Finish` 正常段末收尾（Run `done`、空 `failureCode`）。断言：任务 `ready`、`stop_reason=no_progress`，`ReviewOperations` 返回 `CircuitBreaker=operation_failed_repeated`，恢复 `inspect_failure`。随后：`Action=continue` Prepare 失败 `ErrTaskNeedsReview`；空白正文 `Action=supplement` Prepare 失败 `ErrTaskConflict` 且任务 `latest_run_id` 未变；非空 `supplement` Prepare 成功，Run 2 认领，`latest_run_id=Run2`。Run 2 用**不同命令键 B** 成功 17 次（`BeginOperation`/`FinishOperation`）并完成任务工作项 → 调 `RecordCompletion`（带有效 summary/evidence/必要文件证明）**必须成功** → 收尾 Run 2 → 任务 `completed`、恢复 `none`（`kind=none`）、不再出现 `inspect_failure`。 |
| S2 | **旧 Run 熔断不误停新 Run 首个检查点** | Run 1 同键失败 3 次并正常收尾；用户 supplement 认领 Run 2。在 Run 2 尚未执行任何工具前分别调用 `ReviewOperationsForRun`、`ReviewOperations`、终态前操作检查：均返回 `CircuitBreaker == ""`（R1 旧熔断不进入 R2）；`prepareTaskContinuation` 再准备普通 `continue`（基于 Run 2 无熔断）不再被 R1 熔断拒绝。 |
| S3 | **`ReviewOperationsForRun` 生命周期一致** | 对同一个已绑定任务，分别在 Run `running` 时和 `Finish` 之后调用 `ReviewOperationsForRun`：两次返回相同的 `CircuitBreaker` / `Settled` / `Blocker`，不再因 `ResumeFacts` 的 `ErrNotFound` 在结束后变成全零放行。传入不匹配的 `runID`（不属于该任务或过期 Run）也不能改变以 `task.LatestRunID` 为准的统计窗口。 |
| S4 | **一次同键成功自动结算多行旧失败** | 同一 Shell `operation_key` 连续失败 3 次（3 个不同 operation 行）→ 第 4 次同键 `succeeded`。真实触发 `settleAutomaticSupersessions`：断言 3 行旧失败均被标 `superseded=1`，并写入 3 条共享 replacement `AttemptID` 的 `superseded` 决议；随后 `ReviewOperations` 返回 `CircuitBreaker=""`、`Settled=true`、`HasKnownFailures=false`。此测试直接证明第 0.2-4 条归属/去重修复在真实 SQL 数据上生效。 |
| S5 | **写前拒绝行复用 + 跨路径 `corrected`** | `file_write` 同键写前拒绝（复用同一 operation 行）多次后产生冲突版本变化或改路径成功，再通过 `TaskComplete` 提交合法的 `correctedOperations`（模型从 `rejectedOperationId` 回执拿 ID 的真实路径）：结算前后查询政策，验证 `corrected` 决议按 `resolution.OperationID` 清零对应被拒键，不被 `resolution.RunID` 或 `attempt_id` 误过滤。 |
| S6 | **并发/交错下 `GetViewWithReview` 同快照** | 构造任务在 `GetViewWithReview` 返回前已提交的修订状态，断言返回的 `view.Task.Revision`、`view.Operations` 与 `*review` 严格对应（实现上用同一事务读一次 facts，断言 `review` 与对同一 `view` 手动调政策结果完全一致，且不存在两次查询拼出的版本错位）。 |
| S7 | **旧库升级兼容** | 使用现有迁移测试方式，从 0036 之前（无 `resolutions.run_id/attempt_id`、无 `attempts` 表或空关联）迁移到最新 schema，保留旧 `failed`/`unknown` 行：政策计算不 panic、不把无主旧失败归到最新 Attempt；`review_required` 的 unknown 升级后仍按现有迁移规则正确处理并阻塞；无需新增迁移文件。 |
| S8 | **真实终态失败码与有效完成候选** | 通过 `RecordCompletion`（含真实文件证据与终态 `check`）提交有效候选，再分别以 `context_window_exceeded`、`context_compression_failed`、`iteration_limit`、`no_progress` 作为 `FinishRunInput.FailureCode` 调 `RunRepo.Finish`：断言 Run 保留传入的 `status/failureCode`，任务进入 `completed`、恢复 `none`。对照组：相同候选但 Run 失败码为 `internal`、`operation_evidence`、`usage_persistence`、`tool_batch_failed`，或候选文件 SHA/修订已过期、或仍有未解除当前熔断 → 任务**不得**进入 `completed`。 |

### 8.3 Engine / DesktopChatRunner 集成测试（mock 模型 + 真实工具守卫链）

文件建议放在 `internal/agent/task_auto_continue_test.go` 或新增聚焦的 `internal/agent/task_circuit_recovery_test.go`（使用现有 `newAutoTaskHarness`，隔离数据目录、mock 模型）：

| 编号 | 场景 | 期望断言 |
| --- | --- | --- |
| E1 | **同 Run 内失败后换方案自愈，不中断长任务** | 模型脚本：建 1 个未完成工作项并保留后续待办 → 同参数命令 A 连续失败 3 次（或第 3 次后段内继续）→ 改调不同命令 B 成功 → 给出阶段回答（仍有剩余工作项）。断言：段间 `ShouldContinue` 返回 true，**同一 Run** 进入下一段并继续执行，未提前结束 Run；全程只 1 个 Run ID。 |
| E2 | **同 Run 内真实无进展后暂停一次，状态口径一致** | 模型脚本：同键失败 3 次后不做任何成功操作、不推进工作项，直接输出阶段文本。断言：只执行 1 个 Run，`result.Status == done`、`result.FailureCode == ""`（Run 如实正常收尾），任务 `State=ready`、`StopReason=no_progress`；`ChatService` 同层或 DTO 投影 `recovery.kind == inspect_failure`、`reasonCode` 为对应熔断码、`allowedActions` 含 `view_run/supplement/end` 且不含普通 `continue`；不出现 `Facts` 守卫拦截文本。 |
| E3 | **补充信息开新 Run 后完成证据可提交** | 接 E2 状态，用 `ContinueTask` 等价仓储/Service 路径提交 `supplement`（非空内容），新 Run 模型换 B 成功、更新工作项完成并调用真实 `TaskComplete` 工具（不从测试闭包偷塞 DB ID）：断言 `TaskComplete` 工具返回成功 JSON（含 `completion.id`），无第二次 `inspect_failure`，新 Run 终态后任务 `completed`。 |
| E4 | **反复 `TaskComplete` 被拒与 `toolLoopGuard` 互不放大** | 在确有当前未解除熔断的场景，模型用**相同参数**反复调 `TaskComplete`（不带非法 `acceptedFailureOperationIds`）：`TaskComplete` 是 `EffectNone` 不产生业务操作行，失败文本稳定；前 3 个相同批次返回工具结果供模型修正，第 4 个相同完整批次仍按既有 `toolLoopGuard` 触发 `RunFailureNoProgress`（与 `tool_loop_test.go:32` 的 `m.turn == 5` 口径一致），不无限空转。模型若改调不同成功命令 B，则正常推进解除熔断。 |
| E5 | **`toolLoopGuard` 不被文案修改削弱** | 同一 Shell 命令、相同原始参数、相同退出失败结果重复发起：断言仍在第 4 个相同完整批次后以 `no_progress` 终止（工具实际执行次数保持现有测试预期，证明没有往结果里塞每次变化的 UUID）。 |
| E6 | **Goal / Plan 来源边界不回归** | 对 `task.Source` 为 `goal` / `plan` 的任务构造同键失败与 `review`：`ProjectRecoveryWithReview` 仍在 `goal`/`plan` 专属分支提前返回（`view_goal`/`await_plan` 等），不出现 chat 专属紧凑中断卡；Goal 预算与计划确认门槛不变。 |
| E7 | **诊断轨迹（trajectory）关闭后判定不变** | 关闭 trajectory / 诊断持久化后重复 E2、E3：所有判定均来自持久 Attempt/Resolution/ItemRevision/Run/Task，不依赖诊断事件，重启恢复（`RecoverInterrupted`）后结果一致。 |

### 8.4 前端 Vitest 测试

1. `frontend/src/composables/taskPresentation.test.ts`：
   - `write_rejected_repeated`、`operation_failed_repeated`：`isTaskCircuitPause === true`，`taskDisplayStatus` 为 `已暂停`（非 `执行中断`），`taskCompactDescription` 为对应一句话，展开态 `taskDescription` 含新文案且**不含**“失败历史不会自动清零”。
   - `usage_persistence`、`operation_evidence`、`tool_batch_failed`、`internal`（均为 `kind='inspect_failure'`）：`isTaskCircuitPause === false`，`taskCompactDescription(task) === taskDescription(task)`，保留各自具体说明。
   - `taskDecisionActions` 在两类熔断下仍严格等于 `allowedActions` 中允许的前端动作（含 `view_run/supplement/end`，无 `continue`、无 `accepted_failure`）。
2. `frontend/src/components/TaskDecisionCard.test.ts`：
   - 两类熔断：默认 `aria-expanded="false"`、详情区 `display:none`、文案为紧凑一句话、含 `查看详情`，不含 `执行中断`；触发按钮 click 后详情可见且包含 `查看执行`、`补充信息`、`结束任务`。
   - `kind='inspect_failure'` + `reasonCode='usage_persistence'` / `'internal'`：**没有** `is-inspect-failure` 紧凑类，详情区**不处于** `display:none`，操作按钮无需点击展开即可见。
   - 展开后保持相同 `task.id` + 相同 `lastRunId`（仅 `revision` / `operations` 变化）重渲染：`expanded` 保持用户选择；修改 `lastRunId` 或 `task.id` 后重新收起。
3. `frontend/src/components/MessageList.test.ts`：
   - 修正当前工作区被改宽的断言：真熔断回复断言包含 `已暂停`、不含 `执行失败` / `error-box`；而 `failureCode='usage_persistence'` 且任务为非熔断 `inspect_failure` 的回复**恢复断言显示错误诊断**（应包含对应错误说明/诊断标识，不再断言“不包含 `usage_persistence`”）。
   - 同一任务同一 `lastRunId` 连续两次响应式更新（模拟任务事件触发刷新）：容器内 `data-task-id="<id>"` 的元素数量恒为 1，不会重复插入。
   - 任务推进到新 Run（`lastRunId` 指向新回复，新 Run 恢复为 `continue_work` 或 `none`）：旧回复不再渲染该任务的当前恢复卡，底部 `unlinked` 也不重复出现同一任务 ID。

---

## 9. 实施顺序、原子性与工作区保护

### 9.1 严格顺序（没有“先开守卫”的阶段）

```text
阶段 0  保护现场与确认基线（不提交、不清理用户改动）
   ↓
阶段 1  规则修订（.rule/）先行落盘并完成一致性审计（已于 2026-12-25 在工作区完成；代码尚未实施）
   ↓
阶段 2  后端一次性实现（死守卫移除 + 新熔断口径 + 统一加载 + 续作/终态 + 提示文案 + 全部后端测试）
          —— 内部小步编译可以，但不把任何半成品作为可运行/可灰度版本交付
   ↓
阶段 3  前端收窄谓词与测试 + 代码落地后移除 M7 迁移态说明 / 回填文档状态（M7、运行时、UI 口径文档已在阶段 1 同步）
   ↓
阶段 4  全量自动校验（Go build/vet/test、前端 build/test、格式与跨平台构建）
   ↓
阶段 5  用户手动原生 EXE 验收（不用自动鼠标/窗口脚本）→ 用户确认后回填验收记录与文档状态
```

### 9.2 工作区保护硬要求（当前 dirty worktree 必读）

当前 `git status --short` 包含大量与本任务无关或部分重叠的用户改动，包括但不限于：

- 系统托盘相关：`internal/app/app.go`、`internal/app/system_tray.go`、`internal/app/system_tray_test.go`、`docs/system-tray-design.md`、`frontend/src/App.vue`、`frontend/src/api/index.ts`、`frontend/src/components/WindowChrome.vue`、`WindowChrome.test.ts` 等；
- 未提交的前端降噪改动：`TaskDecisionCard.vue/.test.ts`、`AssistantMessage.vue`、`taskPresentation.ts/.test.ts`、`MessageList.test.ts`（本方案在其上继续修改，不还原）；
- 其他文档与未跟踪文件（如若干 `.pptx`、异常命名的未跟踪文件等）：**一律不读取改动内容以外操作、不删除、不加入提交**。

执行规则：

1. 开始前记录 `git status --short` 与 `git diff` 摘要，实施结束对比确认只新增/修改本方案列出的文件。
2. 禁止 `git checkout -- <file>`、`git restore`、`git reset --hard`、`git clean -fd`。
3. **默认不自动执行 `git commit` 或 `git add`**。完成后把改动留在工作区供用户审阅；只有用户明确要求提交时才执行 Git 提交。
4. 若用户要求提交：
   - 遵守 §11.2：`.rule/` 规则修订单独提交为 `docs(rule): ...`；
   - 后端与前端功能修复 + 测试 + 对应 `docs/` 同步作为一个原子修复提交（跨 `workitem` / `storage` / `agent` / `tools` / `services` / `frontend`，按 §11.1 可省略 scope，建议：`fix: 修正无进展熔断与任务中断提示`），**一个提交内完整移除旧守卫接线，不存在只含守卫改动的提交**；
   - **分支交付原子性**：`docs(rule)` 提交与上述原子实现提交必须作为同一交付批次进入主分支（例如同一分支/PR 先后两个原子提交一次合入）；禁止让 `docs(rule)` 单独长期合入主干而代码实现迟迟不跟进，避免主干 MUST 与代码行为长期背离。本地规则先行期间的部分迁移窗口已在 M7 头部迁移状态显式标注（宪章 §3.2）；
   - 当前未提交的系统托盘改动和前端降噪改动若与目标文件重叠，**提交前必须先请用户确认归属**（优先由用户先提交托盘等独立工作，或由用户确认哪些未提交 UI hunk 属于本次修复），不得用 `git add -A` / `git commit -a` 混入无关文件。

### 9.3 各阶段验收门槛

- 阶段 1 完成标准（已达成）：规则文本与本方案 §6.1 映射要点一致、无自相矛盾（2026-12-25 已做落盘后审计并修正，见 §6.1.1 与 §14.1）；`contract-index.md` 同步；M7 明确标注迁移态，无把目标契约冒充已验证现状的表述。
- 阶段 2 完成标准：上述 U/S/E 测试全部通过；`grep` 确认 `CheckOperationCircuit`、`CheckTaskOperationCircuit`、`decision.Facts` 在代码库中零残留。
- 阶段 3 完成标准：前端聚焦测试通过；`grep` 确认前端没有 `noticeId` / `presentation` 相关实现残留（文档否定说明除外）。

---

## 10. 完整自动校验与跨平台验证

按工程契约 §9.1、§9.3 在仓库根目录执行并**如实记录实际命令、工作目录、退出码**（不把失败、超时或部分目标成功写成通过）：

1. Go 全量：

   ```text
   go build ./...
   go vet ./...
   go test ./...
   ```

2. 前端全量（包管理器按 `frontend/package.json` 为 `pnpm`）：

   ```text
   pnpm --dir frontend build
   pnpm --dir frontend test
   ```

3. 跨平台编译验证：
   - `scripts/build.sh` 的 `TARGETS` 实际为 `windows/amd64`、`darwin/amd64`、`darwin/arm64`、`linux/amd64`（GUI + CLI 共 8 个二进制；不含 `windows/arm64`，不要在汇报中写错目标）。
   - 在 Windows 上通过 Git Bash 运行，若本地搜索工具已就绪或为避免外网下载拖慢验证，可显式使用脚本自带的跳过选项做纯编译验证：

     ```text
     WALLE_SKIP_SEARCH_TOOLS=1 bash scripts/build.sh
     ```

     （`scripts/build.sh:46` 支持该环境变量；若使用默认打包模式且未跳过，超时上限 300 秒不够时应说明并分步或热缓存重跑，未跑完的目标明确标记未验证。）
   - 注意：本方案本身不改平台专用 API，但因工作区同时存在未提交的系统托盘改动，跨平台构建同时会编译托盘代码；验证结果应注明“基于当前含托盘改动的工作区”。

4. 格式与差异检查：
   - 只对所有改动/新增的 `.go` 文件运行 `gofmt -l <files...>`，确认无输出；**不要**直接 `gofmt -l .` 扫 `.cache` 等生成目录。
   - `git diff --check`；对尚未跟踪的新增文档/测试文件，用只读脚本检查行尾空格与 Tab 缩进（Markdown 允许代码块内 Tab），并确认所有相对 Markdown 链接目标文件存在。

---

## 11. 回滚方案

- **无数据库迁移**：不存在 schema 回滚或降级脚本；不需要删除任何新写入的 Attempt、Resolution、Completion 或检查点。
- **回滚单位必须是完整修复**：如果本修复上线后出现误判回归，回滚时一次性回退“后端新口径 + 死守卫移除 + 工具文案 + 前端 `isTaskCircuitPause` 收窄”。不要单独回退其中一半，尤其**禁止**通过“恢复 `CheckOperationCircuit` 接线并补上 `Facts`”来应急——那会立刻引入跨 Run 永久封键。
- **向后数据兼容**：新代码只向现有决议表写入既有 `decision` 值（`failed/succeeded/accepted_failure/superseded/corrected`），旧版本代码能原样读取这些行；本方案期间已完成（`state='completed'`）的任务在旧版本上同样返回 `RecoveryNone`，不会因回滚被重新打开。
- **紧急前端回退**：若仅紧凑交互有视觉问题而后端正确，可单独回退前端紧凑样式但保留后端正确判定（最坏表现只是恢复为展开卡片，不会错误执行工具或误标完成）；反之不能只回退后端保留前端对旧投影的假设而不检查文案。

---

## 12. 验收标准（自动与用户手动严格分开）

### 12.1 自动化验收标准（实施方负责达成并给出真实命令证据）

1. `CheckOperationCircuit` / `CheckTaskOperationCircuit` / `decision.Facts` 代码引用清零；工具执行路径不再在 `BeginOperation` 前做同键熔断查询。
2. 同 Run 同键无进展失败 3 次才触发当前熔断；后续成功操作或真实工作项推进后自动解除；新 `latest_run_id` 认领后不再携带旧 Run 熔断。
3. 真实 SQLite 下自动替代共享 replacement AttemptID 的结算决议全部生效，不被误丢弃或折叠。
4. 未解除当前熔断仍阻止 `TaskComplete` 和终态完成；历史 Run 熔断、普通已知 Shell 失败不单独阻止完成。
5. `context_window_exceeded`、`context_compression_failed`、`iteration_limit`、`no_progress` 在候选与交付证据有效时允许任务完成；`internal/operation_evidence/usage_persistence/tool_batch_failed` 与未解除熔断仍阻止完成。
6. `toolLoopGuard` 原测试保持全绿，证明确定性失败文本未被 UUID 破坏。
7. 前端只有两类真熔断 `reasonCode` 默认收起并隐藏重复红框；其余 `inspect_failure` 保持完整卡片与诊断。
8. `TaskContinuationInput` 即使绕过 Service 也不能用空白正文创建 `supplement` Run，且 `RequestID` 幂等重放正常。
9. §10 全部适用自动校验命令真实执行并通过（无法执行或超时的项明确标未验证，不冒充通过）。

### 12.2 用户手动原生验收清单（由用户测试，实施方不跑自动鼠标/窗口脚本）

构建 Windows 原生 GUI EXE（`wails3 build` 或 `scripts/build.sh` 产出的 Windows 包；macOS 如需验证同版本行为亦可，但本问题主现象不依赖托盘平台代码）。建议在隔离数据目录或普通测试会话执行，逐项记录通过/失败：

| 编号 | 用户操作 | 预期现象 |
| --- | --- | --- |
| M1 真实无进展暂停只提示一次且轻量 | 让模型对**同一条必然失败的命令**（退出码非零、输出稳定）连续尝试 3 次，不做其他成功操作也不更新工作项状态，然后让模型总结 | 该轮暂停；回复下方只出现**一行默认收起**的轻量提示（如“同一操作连续三次失败，已暂停自动推进”），不出现红色“执行中断”大卡或重复红框；点“查看详情”可展开并看到“查看执行 / 补充信息 / 结束任务”。反复切换会话、刷新、重启应用后仍是同一条收起提示，不翻倍 |
| M2 同 Run 换方案成功不中断 | 新指令让模型先用命令 A 失败 3 次，随后在同轮继续改用命令 B 成功并推进后续工作项 | 不出现暂停卡，任务在同一轮内继续推进直至完成（或仅在正常工作项边界展示正常状态） |
| M3 补充信息后新 Run 可恢复并完成 | 在 M1 暂停状态下点击“补充信息”，输入明确的新方案（让模型换用 B 命令并验证），提交 | 新 Run 开始后**不再弹出旧失败键的中断卡**；模型执行 B 成功并调用 `TaskComplete` 成功；任务最终显示“已完成”，不出现“任务状态已变化，请刷新后重试”导致的死循环 |
| M4 普通“继续”入口约束 | 在 M1 未解除熔断时（若 UI 或其他入口触发普通 `continue`）尝试继续 | 后端不允许无新信息的普通 `continue` 绕过熔断（UI 紧凑条本身不提供“继续执行”按钮，只提供查看/补充/结束） |
| M5 硬阻塞不被紧凑条掩盖 | 按现有 M7 测试条件构造一个显式 `review_required` 高风险未知或真实文件写冲突（若具备测试环境） | 高风险未知进入完整待核验卡；未解决写冲突显示 `review_operations` 核对卡与逐项按钮，不被压成一行“连续失败”提示 |
| M6 非熔断内部错误仍给完整诊断 | 若使用可控故障注入测试版本模拟 `usage_persistence` 或 `operation_evidence`（普通手测可标记 N/A 并以自动化测试代替） | 显示完整卡片与执行诊断，不被错误收起成一行通用“执行已暂停” |

用户反馈验收结果后，才把验收日期、平台/架构、构建版本、对应任务 ID / Run ID、M1～M6 逐项结果写入 `docs/m7-work-items.md` 的验收记录章节，并将本方案状态更新为“已实施”。未收到用户结果前状态只能写“已实施（待真机验收）”。

---

## 13. 风险与缓解

| 风险 | 影响 | 缓解措施 |
| --- | --- | --- |
| 进展复位被“刷无关成功命令”规避 | 模型交替执行琐碎成功命令与失败命令，理论上一直达不到“未推进”连续 3 次 | 这正是契约“未推进”的语义定义；同时受现有 Run 内共享迭代安全上限（`MaxIterations` 内部化）、段上限（`MaxSegments=1000`）和 `toolLoopGuard` 约束，不会无限运行；`TaskComplete` 仍须所有工作项完成与交付证据通过 |
| `CurrentRunID` 在认领前/认领后含义混淆 | 若 `prepareTaskContinuation` 误用新 Run 做认领前检查，会放行空 `continue` | §4.3.2 与 §4.5.2 明确统一从传入 helper 的 `task.LatestRunID` 读取，认领前 `task` 尚未更新；S1/S2 测试同时断言认领前拒绝普通 `continue`、认领后新 Run 不带旧熔断 |
| `ItemRevisions` 排序或状态去重与 `TaskSegmentProgressTracker` 不一致 | 段间认为有进展但熔断未清，或反之 | 使用完全相同的判定类别（首次建清单、`in_progress/completed` 状态变化），并在 U5～U7 单测逐项对齐“同状态改文案不算、删除不算、首次算”；加载 SQL 用主键全序 `(revision, item_id)` 保证确定性 |
| 移除执行前守卫后同键失败次数在一个模型 turn 内超过 3 次才到段末检查 | 单次 Run 内可能比 3 多执行几次失败尝试 | 工程契约 §5.7 同键熔断窗口与检查点边界条款要求的是“停止自动推进”而非事前禁止工具；模型 turn 内仍能根据错误自我纠正（U4/E1 正是利用这一点）。极端盲重由第 4 个相同批次 `toolLoopGuard` 兜底。比“事前拦截不留 Attempt 导致永久封键”安全得多 |
| 新旧数据混合（旧行无 `attempt_id`、行被复用） | 旧失败错配最新 Attempt 导致假熔断 | 严格限制无 `AttemptID` 兜底条件并写 U14、S7 测试；无法可靠归属的失败只保留审计，不计入当前熔断；硬阻塞不因此放宽 |
| `lastRun` 在 `taskDTO` 中晚于 view 查询 | 新 Run 刚启动瞬间把旧熔断挂到新 `lastRunId` | ① 一次 `GetViewWithReview` 取同快照 task+review；② `taskDTO` 组装前校验 `lastRun.ID == task.LatestRunID`（不匹配则置空 `review`）；③ 纯函数中 active 分支本就优先于熔断分支 |
| 与未提交的系统托盘/前端改动冲突 | 覆盖用户工作、提交混入无关文件或编译失败 | 遵守 §9.2：不 checkout/reset、不整文件覆盖前端未提交改动、不自动 commit；验证结果注明包含当前工作区基线 |
| 文档状态提前写成已完成 | 违反宪章/契约 §9.3 验证证据真实性 | 代码与自动测试完成只标“已实施（待真机验收）”；收到用户 M1～M6 反馈后再写“已实施/已验收” |

---

## 14. 审计发现追踪矩阵（闭环核对）

| 上轮审计发现 | 在本方案中的处置 | 验证用例 |
| --- | --- | --- |
| B1 阶段 1 单独开守卫导致跨 Run 永久封键 | 永不开启执行前同键守卫，原子删除整条死接线与 `Facts`；禁止阶段 1 灰度 | 代码 grep 检查、E2、E4、§11 回滚约束 |
| B2 同 Run A 失败 3 次后换 B 持续成功仍被段末旧 key 熔断杀掉 | `circuitProgress`（后续成功操作/工作项推进）清空无进展失败计数；A 后续也可再次尝试 | U4、U8、E1 |
| B3 守卫拦截不记 Attempt，与 `toolLoopGuard` 叠加触发 `no_progress` | 删除执行前拦截；`toolLoopGuard` 保留为唯一批次重复兜底；不在结果里加 UUID 破坏哈希 | E4、E5、§4.2 文案约束 |
| H1 5 个策略入口 `CurrentRunID` 未定义 / 空值口径漂移 | 统一 `reviewTaskOperations` 从同事务 `task.LatestRunID` 取值；`ReviewOperationsForRun` 不再用 `ResumeFacts` 失败返空；续作明确区分认领前来源 Run 与认领后新 Run；`GetViewWithReview` 同快照 + `taskDTO` 组装前校验 `lastRun.ID` | S1、S2、S3、S6、Service 组装单测（§8.1-C） |
| H2 Attempt/Resolution/Operation 归属不一致，自动替代与纠正清零失效 | 失败事件取 `attempt.RunID` / Attempt 元数据并校验 `attempt.OperationID == resolution.OperationID`；结算事件按被拒 `resolution.OperationID` 归属；去重键改为 `(OperationID, TaskRevision, Decision)`；不依赖 `operation.RunID/Status` | U2、U11、U12、S4、S5 |
| H3 熔断与写冲突并存时紧凑分支遮蔽 `review` 按钮；`retry_authorized` 语义风险 | `recovery.go` 写冲突循环移到熔断分支前；`retry_authorized` 保持 `DispatchBlocked=false` 不动 | `recovery_test` C1、I3/I4、M5 |
| H4 放宽了死失败码，真正 Run 失败码没放宽 | 只扩 `completionBlockingFailure` 真实码白名单（含 `context_compression_failed`），switch 顺序不动；未解除当前熔断仍阻止完成 | `terminal_test` B1～B3、S8 |
| 复杂度项：`NoticeID` / `Presentation` 零值与抖动 | 全部取消；前端共享 `isTaskCircuitPause` 按 `kind + reasonCode` 判断；展开复位只看 `task.id` 与 `lastRunId` | 前端三组 Vitest |
| 复杂度项：前端把所有 `inspect_failure` 收起 | 共享谓词收窄到两类熔断 `reasonCode`；修正 `MessageList.test.ts` 对 `usage_persistence` 的错误期望 | 前端 Vitest + M6 |
| 复杂度项：热路径每次工具调用双份全历史审查 | 删除 `BeginOperation` 前的守卫查询；`ReviewOperationsForRun` 去掉 `ResumeFacts` 多余查询；`taskDTO` 去掉重复 `ReviewOperations`；单次 Review 只跑一次熔断归并 | S3、S6、代码审查 |
| 新补充根因：Shell 提示误导接受失败、schema 诱导猜 ID、无 ID 来源 | 改 `shell_exec.go:169` 与 `workitem_tools.go` schema/工具描述；明确 Shell 同键成功自动结算、已知失败不单独阻塞完成 | S1、E3、E4、文案单测 |

### 14.1 规则落盘后审计复核闭环（2026-12-25）

本轮只修改 `.rule/` 与 `docs/`，**未修改业务代码**，因此下列 U/S/E 与 Vitest 验证项是代码实施阶段必须执行的验收用例（当前未运行、不计为通过）；文本一致性、源码符号核对与格式/链接检查已在本轮执行。

| 编号 | 规则落盘后审计发现（对照源码） | 处置状态与落点 | 后续实施验证 |
| --- | --- | --- | --- |
| RA-1 | 初版 §5.7“核对类投影只能提供查看执行/继续/补充/结束”与 `review_operations` 的 `TaskActionReview`（`recovery.go:179-183`）、`recheck`/`retry_sync` 专项动作冲突 | 已修正规则 §5.7/§5.8：约束“非专项裁决的核对类恢复投影”，显式豁免 `review`/`recheck`/`retry_sync` 等专项动作 | 现有恢复投影测试不回归；§8.1-C |
| RA-2 | 初版“`CircuitBreaker != ""` 时恢复投影必为 `inspect_failure`”与写冲突卡（§4.5.3-A 移到熔断前）、Goal/Plan 专属分支（E6）、终态重试分支互斥 | 已区分政策字段 `RecoveryKind` 与 `ProjectRecoveryWithReview.Kind`，明确更高优先级分支顺序与“任何分支不因熔断给 `continue`”；I1 同步澄清 | U16、`recovery_test` C1–C4、E6 |
| RA-3 | “连续三次”可被误读为严格相邻三次；“首次建立非删除清单”未写锁存，删光重建可刷进展 | 规则 §5.7 明确无进展窗口累计（非相邻也算）与首次建立锁存 | U18、U19 |
| RA-4 | 方案 §4.4.3(3) 原伪代码 `!existed \|\| prev != row.Status` 与 `TaskSegmentProgressTracker.Advanced` 的 `if !existed \|\| previous == status { continue }`（`task_auto_continue.go:67`）不一致，非首个新建 `in_progress` 项会被误算进展 | 已改为 `existed && prev != row.Status && (status in_progress/completed)`，加括号消除优先级歧义；规则“实际状态转入”表述与之吻合 | U20、E1 |
| RA-5 | 初版政策不变量漏写 `AllowSupplement=true`、`RecoveryKind="inspect_failure"`、硬阻塞优先级与 `retry_authorized`（`DispatchBlocked=false`）语义 | 已完整写入规则 §5.7，与 I1–I4 一致 | U1、U16、I4 相关现有测试 |
| RA-6 | 初版穷尽白名单未显式限定 Run `done`/`failed`、未点名硬错误码与 Goal/Plan 来源边界 | 已写入规则 §5.7，与 `task_terminal_repo.go:154`、`terminal.go:34-35` 对齐；M7 §2.3 同步 | `terminal_test` B1–B3（含 `cancelled` 反例）、S8 |
| RA-7 | 初版 §8.4 把所有 repo 方法无差别绑到每个改动并要求 Engine 覆盖 SQLite 矩阵，`RecordCompletion` 接收者未写；§5.7 预算条款“只受……约束”漏列同键熔断 | 已限定改动范围与相关方法、明确 `WorkItemRepo.RecordCompletion` 等接收者、区分 SQLite 矩阵与 Engine/Runner 场景；补 §5.7 预算条款熔断项 | 本轮源码方法签名核对通过；代码阶段按 §8.2/§8.3 执行 |
| RA-8 | 文档漂移：M7 新句把 `file_write` 显式替代误写为要求 `operation_key` 相同（实际按同 `target_path` 匹配，`operation_settlement.go:134-147, 221-230`），且漏写 Shell 显式同键替代；`ui-design-spec.md` / `ui-copywriting.md` 既有未提交改动把所有 `inspect_failure` 写成收起 | 已修正 M7 §2.3 显式结算匹配规则；将两份 UI 文档的紧凑范围收窄到两类熔断 `reasonCode` | 前端三组 Vitest（§8.4）+ M5/M6 |

---

本方案实施后，系统保留**一个**任务状态模型、**一套**现有恢复投影和**一个**纯函数派生的当前熔断判断：该停的（同键无进展累计 3 次失败且之后毫无进展、高风险未知、写冲突完成阻塞、证据/内部持久化错误）照样停；不该反复打断的（已经换方案成功推进、用户补充信息进入新 Run、已有有效交付证据只是最后总结阶段命中收尾白名单）不再反复弹卡。


### 14.2 代码实施与自动校验记录（2026-12-25）

- **实施范围**：阶段 2（后端）与阶段 3（前端）已一次性落地到当前工作区，未执行 `git add` / `git commit`。系统托盘等其他未提交改动保持原样。
  - 后端：删除 `operation_review_guard.go` 及其 `RunContext`/`task_effect` 接线与 `Facts` 回指针；迁移恢复测试到 `task_operation_feedback_test.go`；重写 `operation_review.go` 当前 `latest_run_id` 窗口、非相邻累计、进展/键结算复位与真实 SQLite 事件归属；统一 `reviewTaskOperations` 政策事实与 `GetViewWithReview` 单事务快照；续作拒绝空白 `supplement`、来源熔断准入；写冲突投影优先于熔断；扩充终态 8 码收尾白名单；修正 Shell 与 `TaskComplete` 提示文案。
  - 前端：新增共享 `isTaskCircuitPause`，仅两类熔断 `reasonCode` 默认收起并隐藏重复红框/`RunDiagnostics`；`usage_persistence`/`operation_evidence`/`tool_batch_failed`/`internal` 恢复完整卡片与错误诊断；展开状态按 `[task.id, lastRunId]` 复位；新增客户端 happy-dom 交互测试。
- **实际执行并通过的自动校验（工作目录均为仓库根目录）**：
  - `go build ./...`：通过（退出码 0）。
  - `go vet ./...`：通过（退出码 0）。
  - `go test ./...`：全部包通过（退出码 0）。
  - `pnpm --dir frontend build`：通过（含 `vue-tsc --noEmit`，退出码 0）。
  - `pnpm --dir frontend test`：通过（Vitest 87 文件 552 项 + Node 测试 23 项，退出码 0）。
  - 跨平台编译：因本机未安装 `bash`（`where bash` 与 `C:\Program Files\Git\bin\bash.exe` 均不存在），**未直接执行** `bash scripts/build.sh`；改用 PowerShell 按 `scripts/build.sh:96-110` 完全相同的参数（`CGO_ENABLED=0`、非 Windows `-tags purego`、`-trimpath`、`-ldflags "-s -w"`、GUI `.` 与 CLI `./cmd/walle`）对 `windows/amd64`、`darwin/amd64`、`darwin/arm64`、`linux/amd64` 共 8 个目标逐一执行 `go build` 到临时目录并清理，**8 个目标全部编译成功（退出码均为 0）**。该结果基于当前同时含未提交托盘代码的工作区。
  - 格式与静态检查：对全部改动/新增的 `.go` 文件运行 `gofmt -l` 输出为空；`git diff --check` 退出码 0；`grep` 确认 `CheckOperationCircuit` / `CheckTaskOperationCircuit` / `decision.Facts` 在 `internal/` 代码中零残留。
- **未执行项**：§12.2 的 M1～M6 原生 Windows EXE 交互验收未执行（按用户要求交由用户手动测试，未运行自动鼠标或窗口脚本）。


## 14.3 会话收尾追加修复：写冲突 `retry_authorized` 消费死锁（2026-12-25）

在会话完成核验时发现一条独立的存量死锁（与本方案同键熔断相邻但根因不同）：

- 真实 `file_write` 写冲突拒绝（`not_started=true`、`conflict_version` 非空且非 `unverified`）按设计允许用户授权 `retry_authorized`（`DecideTaskOperation`），其资格**独立于 `review_required`**（`review_required=false`）。
- 但 `WorkItemRepo.BeginOperation` 对 `RetryOf` 一律要求 `priorReviewRequired && input.ReviewRequired`（原 `task_operation_repo.go` 第 329 行），导致写冲突授权重试永远无法插入 `retry_of` 子记录；同时同路径其他写入被 `status='retry_authorized'` 的冲突行拦截（`ErrTaskWriteConflict`），`ResolveOperation` 的用户裁决分支又不允许 `RetryAuthorized` 转出，`TaskComplete` 的三个结算参数也只接受 `failed`。一旦进入该状态即形成无出口的完成阻塞。
- 既有测试 `TestConflictAuthorizationHasSingleConsumer` 手工给 `file_write` 传了生产中不会出现的 `ReviewRequired: true`，掩盖了该缺陷。

修复与规则同步：

1. `.rule/engineering-contract.md` §5.7 新增 `retry_authorized` 双路径消费条款，明确写冲突重试独立于 `review_required` 的准入字段、原子单次消费、版本漂移后按新 `failed` 冲突恢复及重启退回 `failed` 语义；同步 `.rule/contract-index.md` 与 `docs/m7-work-items.md` W10。
2. `internal/storage/task_operation_repo.go`：写冲突 `RetryOf` 消费改为独立校验（`review_required` 两侧均为 `false`、原行处于未消费 `retry_authorized`、操作键含兼容键/目标路径/冲突版本/工具身份与版本/工作区身份一致），并向 `file_write` 传递 `RetryVersion` 做写入前复核；高风险未知/未生效重试仍走原 `review_required=true` 分支。不新增表、迁移或状态枚举。
3. 测试：修正 `TestConflictAuthorizationHasSingleConsumer` 夹具 `ReviewRequired=false` 使其覆盖真实路径；新增 `internal/storage/task_write_conflict_retry_test.go`（单次消费、4 路并发唯一消费者、篡改矩阵、版本漂移后接受失败、重启过期后接受失败）和 `internal/agent/task_write_conflict_retry_e2e_test.go`（真实 `file_write` 外部改文件触发冲突 → 授权重试 → 新 Run 自动携带 `RetryOf` 写入成功 → `TaskComplete` 成功 → 任务 `completed`）。
4. 校验：`go build ./...`、`go vet ./...`、`go test ./... -count=1`、`pnpm --dir frontend build`、`pnpm --dir frontend test`（87 文件 552 项 Vitest + 23 项 Node）、8 个跨平台 GUI/CLI 二进制编译（`windows/amd64`、`darwin/amd64`、`darwin/arm64`、`linux/amd64`，参数同 `scripts/build.sh`，输出至临时目录后清理）、`gofmt` 与 `git diff --check` 均通过。

运行时说明：上述代码修复对**重新编译启动后的新二进制**生效。修复前已运行进程内遗留的未消费写冲突 `retry_authorized`（`93f12507…`）在当前运行二进制里仍无法由工具消费；正常重启应用后由既有 `RecoverInterrupted` → `expireConflictRetries` 将其退回 `failed`（保留 `conflict_version`）并进入写冲突核对，届时用户点「接受本次失败」（或在新二进制下点「允许按此版本重试一次」）即可解封后完成。全程不需要也不允许直接 SQL 改库。
