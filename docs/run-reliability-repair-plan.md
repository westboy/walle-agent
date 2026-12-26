# Run 可靠性与任务恢复修复方案（审计版）

> 状态：P0 进度可靠性与子任务隔离、P1 Shell 失败结算、P2 写冲突操作级恢复已实施；P1 的 operation_key 审计、五状态投影和失败码完整性仍待实施。
>
> 复核日期：2026-12-21。代码基线为 `53f74535bc7a5a02fecb6126b11e87750167ec6f`，工作区另有大量未提交改动；本文以函数名、错误链和测试行为为锚点，不覆盖现有工作。
>
> 证据来源：当前源码、迁移、现有测试、本地日志，以及对本地 SQLite 的只读查询。没有执行写库脚本，没有修改真实数据库，也没有把历史验收结果当成本轮验证结果。
>
> 规则依据：[工程契约 §4](../.rule/engineering-contract.md#4-错误处理契约)、[§5.7](../.rule/engineering-contract.md#57-会话任务单-run-推进与失败归属must)、[§5.8](../.rule/engineering-contract.md#58-对话进度与工具批次must)、[§6](../.rule/engineering-contract.md#6-事件契约前后端宪法)、[§8](../.rule/engineering-contract.md#8-测试契约)、[§10](../.rule/engineering-contract.md#10-安全红线契约)。
>
> 相关设计：[文件写入可靠性优化](file-write-reliability-optimization.md)、[任务运行时重构](task-runtime-redesign.md)、[对话进度与工具批次](conversation-progress-design.md)、[M7 会话任务](m7-work-items.md)。

## 1. 总结论

用户粘贴的分析方向基本正确，但其中两项需要纠正，一项不能按“简单放宽”处理：

1. **Run 失败统计真实，但快照已变化。** 当前只读库有 571 个 Run：363 done、181 failed、24 cancelled、3 interrupted、0 running。失败率约 31.7%，未正常完成率约 36.4%。
2. **进度冲突取消整个 Run 是已修复的真实缺陷。** 现在 `conversationProgress.err` 只保存致命错误，实时正文/思考和非结构延迟调用展示失败走内存降级；`runStream.consumeAttempt` 仍只检查致命错误。精确重放、必需边界失败和终态持久化契约见[对话进度设计 §4.3](conversation-progress-design.md#43-重放展示降级与终态顺序)。
3. **同键 UNIQUE 是历史已修复问题。** 迁移 `0042_task_operation_attempt_identity.sql` 已把旧唯一索引改成普通索引，本地库也已应用。当前新库和已升级库不会仅因同键新尝试撞 UNIQUE；需要补的是全状态回归和启动期结构审计。
4. **写冲突停止整个 Run 是原规则，现已改为操作级恢复。** 工程契约 §5.7 已先修订再实现：冲突只阻塞受影响目标，Run 继续；安全的 `oldText` 局部重放可自动结算，内容完全一致的整文件写入可按可信 no-op 成功结算；内容不同、追加或版本不明仍禁止自动重写。
5. **TaskComplete 依赖模型手工列出失败 Shell ID 是真实结构性问题。** 当前领域层把所有未结算 `shell_exec failed` 都作为完成阻塞，并提示模型枚举 ID。普通已知失败不应普遍成为完成门槛。
6. **不能把所有 `ErrProgressConflict` 都吞掉。** 完全重复回放、迟到但完全相同的更新可以幂等忽略；归属不一致、内容/长度不一致、无法证明的偏移、批次准入失败和终态无法可靠保存仍必须停止。

推荐优先级：

- **P0**：进度冲突分类、幂等重放、可降级展示错误与业务执行隔离、子任务展示失败隔离、终态重试幂等。
- **P1**：操作键全状态回归与迁移审计、Shell 失败结算政策收敛、五类用户状态投影、新 Run 失败码完整性约束。
- **P2**：写冲突操作级恢复的规则修订与实现已落地；历史 Shell 存量审计、`internal` 诊断细分和不膨胀失败码枚举仍待实施。

## 1.1 2026-12-21 P0 实施状态

P0 已在当前工作区实现，保留原有未提交改动，没有新增数据库迁移、持久化失败码、StreamEvent/DTO 字段或前端状态机。

- 存储层增加诊断用 `ProgressConflictError`，补齐文本、思考、批次、调用和终态尾部的精确重放；安全忽略终态后的迟到非终态观察，但不授予执行资格。
- Agent 层将 `err` 限制为致命错误；实时正文/思考非结构失败降级，正文在批次、段和终态边界重试完整后缀。自动段推进在 `ShouldContinue` 后调用 `commitSegment`，段边界失败保持致命。
- 工具守卫分离业务错误与延迟展示错误，PostToolHook 始终看到真实业务结果；journaled 工具运行前进度失败保存 `failed + not_started` 且不派发工具。
- 终态尾部先进入 `run_finalizations` 意图，再由 `Finish` 原子提交；重试只同步终态，不重跑模型或工具。
- 子 Run 不增加 blanket swallow：展示降级正常返回摘要，批次/文本/证据/未知效果/取消/终态失败继续传播。
- 诊断记录类型化冲突、阶段、受控 ID、修订/长度、SQLite 数值码和 `progress_degraded`；完全访问终态按日志契约保留脱敏根因、错误链、观察点和调用栈，不输出组件明细。

P1 的 operation_key 全状态审计和五状态前端投影不在本轮范围内；Shell 失败结算已按 §7.2 实施，P2 写冲突操作级恢复已按 §9 实施。

## 2. 当前证据基线

### 2.1 Run 与任务

| 指标 | 当前只读快照 |
| --- | ---: |
| Run 总数 | 571 |
| done | 363 |
| failed | 181 |
| cancelled | 24 |
| interrupted | 3 |
| running | 0 |
| 失败率 | 31.7% |
| 未正常完成率 | 36.4% |
| completed 任务 | 147 |
| ready 任务 | 86 |
| ended 任务 | 35 |
| needs_review 任务 | 14 |

失败码分布：

| failureCode | 数量 |
| --- | ---: |
| internal | 49 |
| iteration_limit | 30 |
| 空值 | 26 |
| operation_evidence | 19 |
| workspace_changed | 12 |
| write_conflict | 9 |
| operation_failed_repeated | 9 |
| no_progress | 7 |
| operation_unknown | 5 |
| write_rejected_repeated | 3 |
| tool_batch_failed | 3 |
| provider_auth | 3 |
| provider_timeout | 2 |
| budget_exhausted | 2 |
| provider_network | 1 |
| model_not_found | 1 |

`internal` 的阶段分布为：`run_error` 25 条（chat 22、goal 3），`conversation_progress` 24 条（chat 13、subagent 9、goal 2）。这说明 `internal` 不是单一根因，不能靠新增一个公开错误码解决。

26 条空失败码全部是 2026-12-06 至 2026-12-09 的历史 subagent Run；2026-12-10 之后没有新的空失败码。它们应归类为历史数据质量问题，而不是当前分类器仍在普遍漏写失败码。当前代码已经把进度错误映射到 `operation_evidence` / `tool_batch_failed`。

### 2.2 进度冲突

- 数据库中有 31 个 failed Run 的 `failure_phase=conversation_progress`：24 个历史 `internal`、2 个 `operation_evidence`、5 个历史空码。
- 当前本地日志保留 17 条终态 `conversation_progress` 记录；日志与数据库数量不同是保留范围不同，不能把其中一个当作另一个的完整分母。
- 基线快照的最新示例中，子 Run 在工具批次后发生进度冲突，父 Run 又因 `task` 工具返回该错误而失败；该传播链与修复前源码一致。
- 现有存储层已经支持相当一部分幂等重放：文本重复范围会比较已保存字节，批次同 ID 精确重放会比较调用身份，调用完全相同回执会直接提交当前修订。因此修复重点不是“关闭冲突检查”，而是“把已有幂等能力补完整并正确分类”。

### 2.3 操作键与 Shell

- 本地 schema 版本为 46；迁移 42 应用于 2026-12-18 12:01:54（本地时间）。
- `idx_task_original_operation` 当前是普通索引，不是 UNIQUE 索引。
- 日志中的 3 条 UNIQUE 错误均发生在 2026-12-18 11:54:36，早于迁移应用，属于旧索引时期的历史故障。
- `shell_exec failed` 共 1267 条，其中 472 条已标记 superseded；仍有 795 条未结算失败，分布为 ready 573、ended 118、needs_review 104。
- 这些数字说明手工/存量结算负担真实存在，但不能据此把“任意后续成功 Shell”自动认定为替代。

## 3. 逐条确认与纠正

| 用户判断 | 结论 | 说明 |
| --- | --- | --- |
| Run 中断率统计真实 | **确认，需更新快照** | 方向正确；当前为 571/363/181/24/3/0，不再是 570/362/179/24/3/2。 |
| 状态、失败码、停因、恢复情境、操作状态过多且耦合 | **部分确认** | 底层分别建模是工程契约要求，不能简单合并；但前端仍从原始状态和 recovery.kind 派生“待完成”“执行中断”等额外展示状态，职责分散。 |
| 进度冲突会错误中止整个 Run | **修复前确认，P0 已修复** | 原实现由 `recordErrorLocked` 直接取消 Run cause，流消费又主动检查该错误；现仅致命进度错误进入该路径。 |
| 重复 operation_key 仍会撞 UNIQUE | **历史问题，当前已修复** | 迁移 42 已修复；需补迁移审计和 succeeded/failed/unknown 全状态 Attempt 回归。 |
| write_conflict 整 Run 停止过重 | **政策问题，不是实现 bug** | 当前 §5.7 明确要求停止并进入待核验；改变前必须修订规则。 |
| TaskComplete 过度依赖模型手工列出失败 ID | **确认** | `DecideTaskOperationReview` 明确要求模型枚举失败 Shell ID，结构性负担真实存在。 |
| 所有进度冲突都不应停止 Run | **不成立** | 真实结构破坏、批次准入失败、数据库不可用和终态保存失败必须停止。 |
| 继续新增失败码即可解决 internal | **不成立** | 已有 30 个失败码；应先补诊断维度、分类和完整性约束，而不是继续膨胀枚举。 |

## 4. 根因分析

本节保留修复前的审计证据，用于解释 P0 的实施动机；当前行为以 §6 为准。

### 4.1 进度错误边界把四种不同问题混成一种致命错误

修复前 `conversationProgress` 只有 `err` 一个终态字段；本轮 P0 的拆分见 §6.3：

- 完全重复回放；
- 迟到但内容完全相同的更新；
- 工具状态/思考等可降级展示错误；
- 文本身份、偏移、归属等结构冲突；
- SQLite 不可用或终态无法保存。

修复前这些情况最终都走 `recordErrorLocked -> CancelCause -> fail("conversation_progress")`。P0 已将它们分开，见 §6.3。

### 4.2 进度重放能力已存在，但没有形成完整契约

存储层已有以下正确基础：

- `writeProgressText` 支持重叠字节完全一致的重放；
- `AppendProgressThinking` 支持重复范围和重复 seal；
- `RegisterProgressBatch` 支持同 BatchID 精确重放；
- `UpdateProgressCall` 支持完全相同回执的幂等提交。

缺口主要是：

- 终态后的重复尾部仍可能返回冲突；
- 迟到但可证明相同的调用状态没有统一的“已提交结果优先”恢复规则；
- 错误缺少类型化子原因，日志无法区分 duplicate、offset gap、content mismatch、invalid transition 和 database unavailable；
- agent 层没有“安全重放 / 可降级 / 致命”的政策分层。

### 4.3 子 Run 展示错误会穿透成父 Run 业务失败

子任务使用独立 Run 和独立进度对象，但 `spawnOne` 直接把 `result.Err` 返回给父级 `task` 工具。只要子 Run 因展示错误失败，父 Run 的工具批次也会失败。

应区分的边界是：

- 子任务业务结果已确认，仅思考或工具状态展示失败：子 Run 应完成，父 Run 继续。
- 子任务文本/批次身份冲突，无法证明业务结果：子 Run 仍失败，父 Run 接收失败是合理行为。
- 子任务结果未知、权限撤回：保持现有安全停止，不得为了隔离展示错误而放宽；写冲突按 P2 操作级恢复，只阻塞受影响目标。

### 4.4 Shell 失败结算政策过宽且过窄同时存在

- `latestQualifiedShellSuccess` 只要求后续存在成功 Shell，且 scope 在非空时相同；不要求同工作项，也不证明命令语义等价。显式替代路径过宽。
- `DecideTaskOperationReview` 又把所有未结算 Shell 失败都当作完成阻塞，要求模型枚举 ID。普通已知失败的完成门槛过严。
- 自动替代目前只覆盖严格同路径 `file_write`，没有覆盖最安全的同 operation_key Shell 成功。

### 4.5 用户展示状态没有完全收敛

`task-runtime-redesign.md` 已确定用户只看到五类状态，但 `taskPresentation.ts` 仍额外派生：

- `finish_result -> 待完成`；
- 特定 `inspect_failure -> 执行中断`；
- 原始任务状态到中文标签的映射；
- recovery.kind 到描述、按钮和颜色的第二套映射。

这使前端承担了本应由领域投影决定的展示资格。

## 5. 设计原则与复杂度红线

1. **业务结果、操作证据、展示投影、诊断信息分权。** 展示失败不能反写业务失败；诊断字段也不能成为恢复资格的数据源。
2. **不新增并行状态机。** 不新增 TaskRuntime、TaskNextAction、BlockedCard 或第二套 OperationReview 流程。
3. **不盲目新增持久化失败码。** 稳定 `failureCode` 继续表示恢复行为；冲突子原因进入日志和错误类型。
4. **不吞掉真实冲突。** 只有能证明已提交、重复或等价的更新才幂等忽略。
5. **不自动重放未知副作用。** 不因“减少中断”而放宽 workspace、审批、Hook、完全访问和结果未知保护。
6. **不批量猜测历史关系。** 795 条历史 Shell 失败不能仅凭时间顺序批量标成已替代。
7. **保留现有未提交工作。** 本方案只新增独立设计文档；实施时按文件和工作树现状逐项合并，不能回退或覆盖已有改动。

## 6. P0：进度可靠性与子任务隔离（已实施）

### 6.1 建立类型化进度冲突，不新增数据库枚举

在 `internal/storage/message_progress.go` 及相邻写入文件中增加类型化错误，例如：

```go
type ProgressConflictError struct {
    Kind             string
    Stage            string
    PartID           string
    BatchID          string
    CallID           string
    ExpectedRevision int64
    ActualRevision   int64
    ExpectedLength   int64
    ActualLength     int64
    Cause            error
}
```

约束：

- `Error()` 只返回固定安全文本，不包含正文、工具参数或宿主路径。
- `Unwrap()` 同时保留 `ErrProgressConflict` 和底层 cause。
- ID 只接受现有 `isProgressToken` 校验后的受控值。
- `Kind` 是诊断字符串，不写入数据库，不进入前端恢复枚举。

实际 `Kind`：

| Kind | 含义 | 处理 |
| --- | --- | --- |
| `invalid_input` | 非法身份、编码、偏移或更新形状 | 致命 |
| `owner_mismatch` | 会话、Run、消息或写准入归属不一致 | 致命 |
| `identity_mismatch` | Part/Batch/Call 身份、顺序或标签不一致 | 致命 |
| `offset_gap` | 偏移超过已提交长度且无法证明连续性 | 致命 |
| `length_mismatch` | canonical 实际长度与 `committed_length` 不一致 | 致命 |
| `content_mismatch` | 同偏移内容或终态尾部不同 | 致命 |
| `sealed_update` | 已封闭片段收到非等价追加或 seal | 致命；精确 seal 重放除外 |
| `invalid_transition` | 非等价非法状态转换 | 致命 |
| `finalized_update` | 终态后收到非等价更新 | 致命 |
| `revision_mismatch` | 乐观修订提交失败 | 致命 |
| `receipt_mismatch` | 调用状态与可信操作回执不一致 | 致命 |

精确重复不是错误，统一由 `ProgressCommit.Replayed=true` 表达；`Kind` 只用于日志和测试，不写入数据库或前端恢复枚举。

### 6.2 存储层补齐幂等重放（已实施）

- 文本、思考、批次的精确重放返回当前 `ProgressCommit` 并设置 `Replayed=true`；不增加修订、不复制内容。
- 文本比较前校验 canonical UTF-8 字节长度等于 `committed_length`；重试可验证已提交重叠前缀后追加剩余后缀，避免模糊提交成功但回包失败时重复或中断。思考 seal 的精确重叠必须结束于已有长度，空 seal 重放幂等。
- 批次重放校验 BatchID、调用数量、顺序、CallID、UpstreamID 和工具标签；尚未执行的初始状态/原因必须一致，已推进的合法身份重放不用当前状态反推初始状态。
- 调用重放先读取 manifest、位置和调用并规范化省略字段，因此终态后的完全相同回执仍幂等。终态调用收到迟到 `queued`/`waiting_approval`/`running` 且原因为空、未带耗时、操作 ID 兼容时安全忽略。
- `not_executed` 携带操作 ID 时必须匹配 `failed` 业务回执，不能把 succeeded 回执改写成未执行；终态分类保留回执的 `not_started`，不因延迟展示失败降级成普通 `failed`。
- `finalizeMessageProgress` 验证重复终态尾部是最后一个已封闭文本片段，且长度、偏移和内容完全一致；`sameFinalizationIntent` 同时比较 `ProgressTail`。

验收矩阵：

| 场景 | 期望 |
| --- | --- |
| 同一文本范围重复提交两次 | 只保存一次，修订不重复增长 |
| 迟到文本范围与已提交字节一致 | 返回当前提交，不取消 Run |
| 同偏移但内容不同 | `content_mismatch`，停止 |
| 偏移出现无法证明的缺口 | `offset_gap`，停止 |
| canonical 长度与 `committed_length` 不符 | `length_mismatch`，停止 |
| 同 BatchID 精确重放 | 不重复插入调用 |
| 同 BatchID 调用顺序/标签不同 | `identity_mismatch`，停止 |
| 终态调用收到完全相同回执 | 幂等成功 |
| 终态后迟到非终态观察 | 满足兼容条件时安全忽略，不授予执行资格 |
| 终态调用收到不同结果 | 类型化冲突，不静默倒退 |
| 终态事务重试同一尾部 | 不重复追加文本 |
| 文本重试重叠前缀一致并带未提交后缀 | 只追加剩余后缀，不复制重叠内容 |
| 已封闭片段重复 seal | 幂等成功 |
| 已启动调用的业务回执为 `failed + not_started` | 终态保留 `not_executed + not_started` |

### 6.3 agent 与守卫层拆分（已实施）

`internal/agent/conversation_progress.go` 保留单写者和稳定身份注册表：

- `err` 只保存致命错误，`failure()` 和 `runStream.consumeAttempt` 不会因展示降级中止。
- 实时正文非结构失败时设置当前 turn 的 `degraded`，停止重复实时写入但继续收集输出；批次、段和终态边界从最后 `committed` 偏移重试完整后缀，边界失败仍致命。
- 思考非结构失败后停止该思考 turn 的后续写入，正文、工具和模型继续；不伪造已保存的思考。
- `UpdateCall` 对 `not_executed`、`succeeded`、`failed`、`stopped`、`unknown` 的延迟展示失败返回内部 `ErrProgressDisplay`；结构性冲突记录致命错误但不立即取消，先让守卫完成 PostToolHook。`waiting_approval`、`running` 和准入失败仍立即致命。
- 取消、超时、`ErrNotFound` 和所有类型化进度冲突保持致命。

`internal/tools/guard.go` 将业务结果与延迟展示错误分离：

- `tool.finished` 和 PostToolHook 只接收真实业务结果。
- 非结构 `ErrProgressDisplay` 被忽略；致命进度错误在 PostToolHook 后合并返回。
- `tool.progress_failed` 独立记录降级/冲突诊断，不泄露正文、参数、输出、URL、凭据或宿主路径。
- journaled 工具 `progress.started()` 失败时保存 `failed + not_started`，返回 `ErrToolNotStarted + 原错误`，工具执行数必须为 0。

### 6.4 终态与安全停止边界

| 失败时点 | 处理 |
| --- | --- |
| 文本/思考精确重放 | 继续，不取消 |
| 工具状态展示更新失败，但操作回执已提交 | 降级展示，继续业务 |
| 批次登记失败，工具尚未派发 | 停止，工具执行数必须为 0 |
| 文本身份/偏移/归属冲突 | 停止，不猜测修复 |
| SQLite 在业务回执前不可用 | 停止新派发，保留在途结果 |
| SQLite 在业务回执后不可用 | 停止新派发，尽力保存终态；失败则 `terminal_persistence` |
| 终态尾部重复 | 幂等完成 |
| 终态无法可靠保存 | `terminal_persistence` / `task_state_conflict`，只重试同步，不重跑模型或工具 |

`engine.finish` 先以 `progress.terminalTail()` 构造最后正文尾部并执行 `SaveFinalization`，再由 `Finish` 在同一事务中提交 Run、消息、任务、进度、检查点和用量并删除意图。`SaveFinalization` 失败时不预写尾部；`Finish` 失败时意图保存精确尾部，重试只同步终态，不重跑模型、工具或 Hook。旧 `ProgressTail=nil` 意图继续按保存值重试，新意图不能替换为不同尾部。不得为了降低中断率跳过终态事务。

### 6.5 子 Run 与父 Run 隔离（已实施）

- `internal/agent/subagent.go` 不增加 blanket swallow。子 Run 业务成功但思考或调用展示降级时正常返回摘要；真实失败继续返回错误。
- 展示降级只在子进度/守卫层表达，不新增用户可见状态机。
- 回归覆盖子 Run 思考/调用展示失败后父任务成功、工具执行一次，以及子 Run 批次失败向父任务传播且工具执行数为 0。
- `task_batch` 的并发、按序聚合和单失败隔离语义保持不变。

### 6.6 P0 实际改动文件

| 文件 | 改动 |
| --- | --- |
| `internal/storage/message_progress.go` | 类型化冲突与安全诊断详情 |
| `internal/storage/message_progress_write.go` | 文本、思考、批次幂等重放与长度校验 |
| `internal/storage/message_progress_calls.go` | 调用回执、迟到更新和终态尾部幂等 |
| `internal/storage/message_progress_read.go` | 类型化真实数据破坏检查 |
| `internal/storage/run_finalization.go`、`run_repo.go` | 比较并保存终态尾部意图 |
| `internal/agent/conversation_progress.go` | fatal/degraded/replay 分层与展示诊断 |
| `internal/agent/engine.go` | `terminalTail -> SaveFinalization -> Finish` |
| `internal/tools/call_progress.go`、`guard.go`、`task_effect.go` | 业务/展示错误分离、PostToolHook、未启动回执 |
| `internal/agent/run_logging.go` | 冲突子原因与降级诊断 |
| 相关测试 | 故障注入、重放、终态重试、子任务集成和流式降级回归 |

`internal/agent/run_stream.go` 与 `internal/agent/subagent.go` 无需生产分支改动：前者通过回归确认只检查致命错误，后者在进度/守卫层修复后保持真实失败传播。没有新增数据库表或迁移。

## 7. P1：操作键、Shell 结算与失败码完整性

### 7.1 operation_key：确认历史修复，补全回归和审计

不再新增迁移 42 的替代迁移。实施内容：

1. **启动期 schema 审计**
   - 迁移完成后查询 `sqlite_master`，确认 `idx_task_original_operation` 存在且不是 UNIQUE。
   - 若仍为 UNIQUE，视为启动期结构不变量失败，给出明确诊断并拒绝启动；不能等到运行中撞 UNIQUE 才表现为 `operation_evidence`。
   - 审计只检查结构，不修改数据。
2. **全状态 Attempt 回归**
   - 同键首次 `succeeded` 后，模型主动再次调用：创建新 operation 行和新 Attempt。
   - 同键首次已知 `failed` 后：按现有政策创建新 Attempt；可信未启动拒绝仍可复用原行。
   - 同键普通 `unknown` 后：允许模型主动新尝试，不因同键永久禁止。
   - 同键 `pending` 并发：只允许一个执行者，第二个得到 `ErrTaskOperationDuplicate`。
   - 高风险 `retry_of`：未授权、错误来源、错误工具身份/版本必须拒绝。
3. **错误分类**
   - `BeginOperation` 的预期重复返回 `ErrTaskOperationDuplicate`。
   - 真正 SQLite UNIQUE 继续作为结构/存储错误记录 `sqlite_code`，不能把两者混为一种用户提示。

主要文件：`internal/storage/task_operation_repo.go`、`internal/storage/task_operation_attempt_migration_test.go`、存储启动装配与测试。

### 7.2 Shell 失败结算（已实施）

1. **自动同键替代**
   - 失败 Shell 与后续成功 Shell 的规范化 `operation_key` 相同。
   - 同任务、同非空工作项、同 scope/工作区身份。
   - 失败和成功均有有效 Attempt 与结果修订。
   - 只取拒绝/失败之后首个合格成功。
   - 在成功回执事务内自动结算，关系原因为 `same_key_success`，模型无需在 `TaskComplete` 中枚举该 ID。
2. **显式替代收紧**
   - 显式 Shell 替代同样要求同键、同工作项、同 scope 和有效结果修订。
   - 不再接受“任意后续成功 Shell”或跨工作项的成功。
   - 非相同命令纠正保留为普通失败审计，不从 `evidence` 自由文本猜测替代对象。
3. **普通已知失败不再普遍阻塞完成**
   - 普通 Shell 非零退出和启动失败是操作审计事实；当其工作项已完成且适用验证证据通过时，不单独阻止任务完成。
   - Shell 超时保持 `unknown` 审计语义，返回模型且不单独阻塞完成，但不自动结算。
   - 仍阻塞完成的情况：同键三次熔断、高风险未知、写冲突、未消费重试、失败关联的工作项未完成、交付证据失效。
   - 模型可以继续修正、重试或说明；不再要求每次完成前手工审计所有历史 Shell ID。
   - 操作必须已有明确工作项绑定；无法绑定到工作项的历史失败只作为审计事实，除非触发同键熔断或高风险未知，否则不凭空阻塞完成。

工程契约 §5.7 已同步为：

> 普通已知失败是操作审计事实，不单独阻止任务完成。只有同键熔断、高风险未知、写冲突、未消费重试、失败关联工作项未完成或交付证据失效时，才阻止完成。可证明的同键后续成功由系统自动结算；非相同命令纠正必须提供结构化替代关系和证据。

已修改：

- `internal/workitem/operation_review.go`：移除“所有 failed Shell 都枚举 ID”的完成阻塞，保留熔断和高风险未知。
- `internal/workitem/operation_settlement.go`：Shell 自动替代要求同键、同工作项、同 scope、首个合格成功；显式替代同步收紧。
- `internal/storage/task_completion_repo.go`：自动结算复用现有 `conversation_task_operation_supersessions`，不新建平行表。
- `internal/agent/conversation_task.go`：续作提示明确 Shell 已知失败无需用户确认。
- `.rule/engineering-contract.md` 与 `docs/m7-work-items.md`：同步“普通已知失败不单独阻塞完成”的规则。

历史 795 条未结算 Shell 失败：

- 第一版只做只读审计和 shadow 统计，不批量改写。
- 后续如确认需要在线补结算，只允许严格同键、同工作项、同 scope、有效 Attempt 的关系，并先生成 dry-run 报告。
- 不把历史任务直接标记完成，不从时间顺序推定命令语义等价。

### 7.3 新 Run 失败码完整性

1. 在 `FinishRunInput` 或 `RunRepo.finishOnce` 增加校验：
   - `MessageStatus=error` 必须有非空 `FailureCode`；
   - cancelled 必须有 `user_cancelled` / `interrupted` / 授权撤回等适用分类；
   - 空分类属于终态意图错误，不能静默写库。
2. 为所有 `fail`、`cancelRun`、checkpoint failure、finalization failure 路径增加表驱动测试。
3. 26 条历史空码不直接改库：
   - 当前 KPI 单独标记为历史未分类；
   - 读取层可显示“历史记录未分类”，不得从英文错误文本推断；
   - 如未来补数据修复，必须使用追加迁移或受控恢复代码，并保留审计依据。

### 7.4 internal 诊断细分，不新增持久化枚举

在 `run_logging.go` 和进度错误中增加安全诊断字段：

- `progress_conflict_kind`；
- `progress_stage`；
- `progress_degraded`；
- `operation_stage`（已有）；
- `cause_kind=write_conflict` / `operation_rejection`（当前部分路径仍为 unknown）；
- 已有 `failure_phase`、`sqlite_code`、`error_chain`、`run_id`、`operation_id`。

对 49 个历史 `internal` 按阶段和根因做只读分类统计；当前代码已经能把新的进度错误映射到 `operation_evidence`，不要再新增 `conversation_progress` 持久化失败码。

## 8. P1：用户可见状态收敛为五类

### 8.1 后端提供非持久化展示投影

在 `TaskRecoveryDTO` 增加一个兼容字段，例如：

```go
DisplayState string `json:"displayState"` // running | paused | needs_action | completed | ended
```

该字段由 `workitem.ProjectRecoveryWithReview` 的同一结果派生，不写数据库，不新增任务状态枚举。

映射建议：

| 领域恢复情境 | displayState |
| --- | --- |
| active | running |
| continue_work / retry_later / finish_result / inspect_failure | paused |
| review_operations / verify_write / recheck_workspace / fix_configuration / bind_workspace / retry_finalization / await_plan / await_acceptance | needs_action |
| view_goal | paused |
| completed / none 且任务 completed | completed |
| ended | ended |

`finish_result` 不再显示“待完成”，而显示“已暂停”，主操作仍可为“整理并完成”。`inspect_failure` 不再显示“执行中断”，显示“已暂停”或“待处理”，详细原因进入诊断。

### 8.2 前端只渲染，不再推导资格

修改 `frontend/src/composables/taskPresentation.ts`：

- `taskDisplayStatus` 只消费 `recovery.displayState`。
- 移除 `finish_result -> 待完成` 和特定 `inspect_failure -> 执行中断` 的特殊分支。
- 保留 `taskPrimaryLabel`、`taskDescription` 对主操作和 reasonCode 的展示，但不得改变状态类别或允许动作。
- 对旧 DTO 缺少 `displayState` 时做兼容回退，回退规则集中在单一函数，不散落组件。

同步组件：`TaskDecisionCard.vue`、`Composer.vue`、`AssistantMessage.vue` 及前端测试。

验收：所有 recovery.kind 快照都只映射到五类用户状态；旧 DTO 兼容；按钮仍由 `allowedActions` 决定。

## 9. P2：写冲突操作级恢复（已实施）

### 9.1 规则修订

工程契约 §5.7 已改为：

> 写冲突只阻塞受影响目标，不停止整个 Run。模型可读取当前版本后进行安全的 `oldText` 局部重放；新尝试成功时由系统按严格修订顺序自动结算原冲突。全文件覆盖、追加、版本不可核验或无法证明同一目标时，不自动重写，跳过该目标并继续其他工作；未解决冲突在终态统一投影为核对入口并阻止完成。用户仍可接受本次失败或针对已核实版本明确允许重试一次。版本保护、审批和结果未知边界不因继续执行而放宽。

> 2026-12-21 补充：若冲突目标的当前文件 SHA-256 与目标整文件写入完全一致，允许在写前证明 no-op 并自动结算（`content_already_present`），即使没有工作项；不执行实际覆盖。内容不同、追加或版本不可核验仍按原边界拒绝。

> 2026-12-25 修订（详见 [外部格式化漂移与写冲突误阻断修复方案](write-conflict-drift-fix-plan.md)）：写冲突的同路径局部重放与自动结算属于目标文件内容级处理，不再要求 `work_item_id` 非空或相等（`key_version=2` 局部成功原因码 `same_path_rebase`，可信 no-op 原因码 `content_already_present`）；`oldText` 局部替换准入不要求存在 `in_progress` 工作项（用户已授权但未消费的 `retry_authorized` 仍须按原键绑定消费，不得改参绕过）。同一 Run 内 `file_write` 写入后文件被外部进程（如 Spotless）格式化漂移时，基于当前磁盘文本完成唯一 `oldText` 匹配的局部替换直接执行并按 rebase 排除出本 Run 净 diff 归因，不落冲突行；全量覆盖与追加仍判冲突并保留写前保护。交付指纹核验承认本 Run 最后一次真实写入之后的 `file_read` 当前磁盘指纹（写入回执 `SHA256` 不回写），未写后读取、读后又写或声明后磁盘再变仍拒绝完成。

同步修改 `docs/m7-work-items.md`、`docs/workspace-design.md`、`docs/ui-design-spec.md` 和写冲突 UI 文案。

### 9.2 实现方向

- `internal/tools/guard.go`
  - 写冲突继续保留 `gitdiff.ErrWriteConflict` 错误链和操作回执。
  - 在已证明 `not_started` 的 `file_write` 拒绝场景，返回模型可见结果，不再作为致命工具错误取消整个 Run。
  - 同目标全文件覆盖和追加仍由 `BeginOperation` 的冲突门控阻止实际写入；`key_version=2` 的 `oldText` 局部编辑允许读回当前版本后重放。2026-12-21 补充：整文件写入仅在当前文件 SHA-256 与目标内容完全一致时以可信 no-op 成功结算。
- `internal/storage/task_operation_repo.go`
  - 同目标全量覆盖/追加准入时设置 `WriteConflict` 交工具证明 no-op 或在写前拒绝；`key_version=2` 的 `oldText` 局部编辑（`file_write` 且有安全相对路径）在无未消费 `retry_authorized` 行时直接放行，由工具按当前磁盘文本唯一匹配自证安全，不再要求 `work_item_id` 非空或归属相等。2026-12-25 修订更新（替代原「无工作项仅 no-op / 版本不明拒绝准入」口径）；未消费的 `retry_authorized` 仍不得被未绑定授权的改参调用绕过。
  - 自动重放不消费用户的一次性 `retry_of` 授权；显式授权重试仍保持单次消费和重启失效。
- `internal/workitem/operation_settlement.go`
  - 写冲突的同路径局部重放成功（`key_version=2`）按同任务、同规范化目标路径、同非空相等 `scope`、同已验证主根与严格结果修订顺序自动结算原冲突（不要求 `work_item_id` 非空或相等），关系原因使用 `same_path_rebase`。2026-12-25 修订去掉了原「同工作项」条件。
  - 不自动结算全文件覆盖、追加、过期回执、`unverified` 冲突或无法证明目标的历史冲突；内容完全一致的可信 no-op 成功除外（`content_already_present`）。
- `internal/agent/engine.go`
  - 写冲突不再必然走 `fail("tool_batch_error")`。
  - Run 可结束为 done/paused，但任务完成检查仍看到未决冲突并阻止完成。
- `internal/workitem/recovery.go`
  - 冲突仍提供查看、接受失败、授权重试、结束等动作；未自动解决的冲突在终态统一展示，不逐个中断 Run。
- `internal/storage/conversation_task_repo.go` / `finishTaskAttempt`
  - 不再因单个写冲突把整个任务无条件锁在 needs_review；保留冲突操作和恢复投影即可。

验收：

- 冲突后目标文件不被自动覆盖；
- 模型可以读取当前版本并继续其他独立工作；
- 安全的 `oldText` 局部重放可自动结算原冲突；
- 同目标全文件覆盖和追加在未授权时仍被拒绝；但当前内容已与目标完全一致的整文件写入可作为 no-op 成功结算；
- 用户授权后只消费一次 `retry_of`；
- 重启不恢复未消费授权；
- 写冲突不再制造整 Run 失败，但仍阻止任务完成。
- 2026-12-25 补充验收：工作项全部完成后外部格式化漂移不拦截基于当前文本的 `oldText` 局部修改且不产生冲突行；无工作项或跨工作项的写冲突可经同路径 `oldText` 成功一次结算；格式化后只读 `file_read` 写后核验可通过 `TaskComplete`（未读取、读后再写、读后磁盘再变仍拒绝）。

## 10. 实施顺序与交付物

### Phase 0：特征测试和只读基线（已实施）

- 记录当前 571 个 Run、31 个进度阶段失败、26 个历史空码、795 个未结算 Shell 失败的只读基线。
- 进度重放、迟到更新、终态重试和子任务展示失败的特征测试随 P0 实施一并补齐，并先于行为验收通过。

### Phase 1：P0 存储幂等（已实施）

- 类型化冲突；
- 文本/思考/批次/调用重放；
- 终态尾部幂等；
- 存储层故障注入测试。

### Phase 2：P0 agent 与子任务隔离（已实施）

- fatal/degraded/replay 分层；
- 流消费只中止致命错误；
- 子 Run 展示失败不穿透父 Run；
- 终态保存失败继续走 finalization retry。

### Phase 3：P1 操作键与失败码（待实施）

- schema 审计；
- succeeded/failed/unknown/pending/retry_of 全状态回归；
- 新 Run 失败码非空约束；
- 诊断字段补全。

### Phase 4：P1 Shell 结算（已实施）与状态投影（待实施）

- 严格同键 Shell 自动结算；
- 收紧显式替代；
- 普通已知 Shell 失败不再普遍阻塞完成；
- 后端 `displayState` 与前端五类状态收敛仍待实施。

### Phase 5：P2 写冲突规则与实现（已实施）

- 先提交规则修订；
- 再实现操作级恢复；
- 最后做 Windows 真机验收。

每个 Phase 独立提交，先测试后行为；规则文件单独提交。

## 11. 测试与验收

以下清单同时保留 P0 与后续 P1/P2 目标；当前声明 P0 进度可靠性、P1 Shell 结算和 P2 写冲突操作级恢复范围内已执行的验证，其余 P1 场景仍待实施。

### 11.1 单元与存储测试

- 进度冲突矩阵中的每个 Kind 都有测试。
- 精确重放不增加修订、不重复插入、不取消 Run。
- 内容/长度/归属/偏移冲突必须停止。
- 批次登记失败时工具执行数为 0。
- 终态重试不重复追加文本。
- operation_key 全状态 Attempt 与 pending 并发去重。
- Shell 自动替代只接受严格关系；无关成功、过期结果、跨工作项、跨 scope 不能结算。
- 新 failed Run 不允许空 failureCode。
- 所有 recovery.kind 只映射到五类 displayState。

### 11.2 SQLite / Engine 集成

使用隔离 `WALLE_DATA_DIR`、真实 SQLite、临时工作区和可控模型：

- 重复文本、迟到思考、重复工具回执、终态后重复更新。
- 工具回执成功但展示状态失败，Run 继续。
- 批次准入失败，工具不执行。
- 子 Run 展示失败，父 Run 继续。
- 数据库整体不可用，终态进入 `terminal_persistence`，重启只重试同步。
- 同键 Shell 失败后成功，自动结算且模型无需枚举 ID。
- 写冲突规则修订后，Run 可继续其他工作；安全 `oldText` 局部重放可自动结算，当前内容与目标整文件写入完全一致时可按可信 no-op 结算，内容不同的同目标全文件覆盖和追加在未授权时仍被阻止。

### 11.3 Windows 真机验收

按工程契约 §8.4 / §8.5：

- 原生 EXE、真实 SQLite、WAL、临时工作区、本地模拟模型。
- 注入文本重复、调用乱序、终态重试、子任务展示失败、SQLite busy、进程中断。
- 关闭诊断轨迹后重启，已提交正文和工具状态不丢失。
- 记录 EXE 哈希、Run ID、注入点、结果和未验证项。
- 不把编译通过或历史验收当作本轮通过。

### 11.4 指标

- 安全重放/可降级冲突导致的 failed Run 数应为 0。
- 新 failed Run 空 failureCode 数应为 0。
- 迁移 42 应用后的同键 UNIQUE 运行错误应为 0。
- 普通 Shell 完成所需模型手工枚举次数应显著下降。
- 自动 Shell 结算必须 100% 满足同键/同工作项/同 scope/有效回执条件。
- 写冲突规则变更后，整 Run 失败应减少，但同目标未授权重试仍必须为 0。
- 用户界面只出现五类任务状态。

## 12. 回滚与兼容

- P0 核心修复不新增数据库结构，代码回滚不涉及数据迁移。
- 类型化错误和诊断字段只影响新日志；旧日志保持原样。
- `displayState` 是 DTO 兼容新增字段，旧后端缺少时前端集中回退。
- Shell 自动结算会写现有 resolutions/supersessions 表；上线前必须先通过严格关系测试。回滚代码不会删除已提交关系，因此不得把自动结算当作可逆 UI 改动。
- 历史 Shell 补结算不在第一版自动执行，避免不可逆批量猜测。
- 写冲突规则修订必须与代码一起回滚；已保存的冲突操作和授权记录仍按历史事实保留。
- 任何阶段都不得自动重放未知副作用，不得绕过 workspace、审批、Hook 和完全访问边界。

## 13. 明确不做

- 不把所有 `ErrProgressConflict` 吞掉。
- 不新增第二套任务状态机或 OperationReview 用户流程。
- 不为每种冲突新增持久化 failureCode。
- 不把任意后续成功 Shell 当作替代。
- 不批量改写 795 条历史 Shell 失败。
- 不直接修改已应用迁移或真实数据库。
- 不为了降低中断率放宽写冲突的版本保护、结果未知、权限撤回和终态持久化边界。
- 不在本任务中覆盖当前工作区已有未提交改动。

## 14. 本轮验证边界

以下命令均在 `F:\developer\git\walle-agent` 执行，测试使用隔离 `WALLE_DATA_DIR`、临时工作区和可控模型；未读写生产 SQLite。

| 命令 | 退出码 | 实际结果 |
| --- | ---: | --- |
| `gofmt -l`（本次修改的 Go 文件） | 0 | 无输出 |
| `go build ./...` | 0 | 全部 Go 包构建通过 |
| `go vet ./...` | 0 | 静态检查通过 |
| `go test ./... -count=1` | 0 | 全部 Go 测试包通过，覆盖进度重放、写冲突继续 Run、局部重放、Shell 同键结算与幂等重试、Opaque 未启动错误、PostToolHook 非致命失败、目标文件 I/O 分类、冲突投影优先级和批次初始状态重放 |
| `pnpm --dir frontend build` | 0 | `vue-tsc --noEmit` 与 Vite 生产构建通过；保留既有大分包和无效动态导入警告 |
| `pnpm --dir frontend test` | 0 | Vitest 73 个文件、399 个测试通过；Node 追加测试 18 个通过 |
| `bash scripts/build.sh` | 0 | Windows、macOS、Linux 共 8 个 GUI/CLI 产物构建成功，含 `walle-windows-amd64.exe` |
| `git diff --check` | 0 | 无空白错误；Git 仅提示既有 LF/CRLF 转换警告 |

补充说明：

- 全仓 `gofmt -l main.go cmd internal` 仍报告若干既有未格式化文件；本次未批量改写这些无关文件，以避免覆盖工作区原有工作。本次修改的 Go 文件均已单独通过 `gofmt` 检查。
- `scripts/build.sh` 通过只证明跨平台编译和 Windows 原生 EXE 构建成功，不等于 Windows 原生运行验收。§11.3 的真实 EXE、SQLite WAL、故障注入、长任务滚动和右侧工作区交互验收仍未执行，必须另行记录 Run ID、注入点和实际结果。
- §11 中属于 P1 的 operation_key、五状态投影和失败码完整性未因 P0/P1/P2 测试通过而视为完成；Shell 结算与写冲突操作级恢复已由单元、存储和 Engine 集成回归覆盖。
- 真实 SQLite 生产库只做过带 `mode=ro` 与 `PRAGMA query_only=ON` 的只读核对；未执行 `.cache/` 写库脚本，未修改真实数据库、已应用迁移或历史 Shell 失败记录。
