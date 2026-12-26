# 存储瞬时故障、操作证据与完成证据降噪修复方案

> 状态：草案，待评审；本轮只编写方案，未修改业务代码或 `.rule/`。
>
> 编写日期：2026-12-26。
>
> 适用基线：当前工作区 `main@254625b` 及大量未提交改动。`FinishOperation` 的 SQLite `BUSY/LOCKED` 有界重试已在工作区实现，作为本方案的前置成果保留，不重复推翻。
>
> 规则依据：[工程契约 §4](../.rule/engineering-contract.md#4-错误处理契约)、[§5.2](../.rule/engineering-contract.md#52-数据访问must)、[§5.7](../.rule/engineering-contract.md#57-会话任务单-run-推进与失败归属must)、[§5.8](../.rule/engineering-contract.md#58-对话进度与工具批次must)、[§8](../.rule/engineering-contract.md#8-测试契约)、[§9](../.rule/engineering-contract.md#9-静态检查与完成标准)。
>
> 相关设计：[Run 可靠性与任务恢复修复方案](run-reliability-repair-plan.md)、[会话任务中断降噪与无进展熔断修复方案](task-interruption-recovery-plan.md)、[文件写入与执行可靠性优化方案](file-write-reliability-optimization.md)、[对话进度与工具批次](conversation-progress-design.md)、[M7 会话任务与续作](m7-work-items.md)。

---

## 1. 结论先行

本方案解决的是两个结构性问题：

> **SQLite 瞬时写锁被关键持久化路径直接当成终态失败，导致“工具已执行、模型已返回、任务却因记账失败而停止”的噪音故障。**
>
> **完成证据把临时 staging 文件当作真实交付物，导致“Git 已提交、临时补丁已清理、任务却反复回到待完成”的完成死循环。**

修复分五层收敛：

1. **修正完成证据生命周期（Phase 0.5，P0）**：临时补丁不进入交付证据和变更卡片；完成候选提交后封口后续副作用；真实交付物缺失仍必须阻止完成。
2. **统一存储重试**：只重试幂等事务的 `SQLITE_BUSY/LOCKED`，全仓共用同一策略。
3. **修复错误归属**：次级持久化失败不得覆盖主失败码；展示失败不得杀死业务重试。
4. **恢复逐记录隔离**：单条 Run 或任务恢复失败，不得回滚整批恢复。
5. **修正副作用边界**：请求已派发、worktree 已创建后，不得再误报“未执行”。

本方案明确不做：

- 不新增 `evidence_pending` 持久状态；
- 不新增数据库表、列、索引或迁移；
- 不新增用户可见失败码；
- 不新增后台队列、运行时配置或第二套状态机；
- 不自动重放结果未知的工具副作用；
- 不自动删除登记失败的 worktree；
- 不把终态 `finalizeMessageProgress` 整体改成 best-effort；
- 不自动提交、重置或清理 Git 工作区；
- 不自动重建或删除 `.walle-stage.patch` 等临时补丁；
- 不把真实交付物缺失、哈希漂移或写冲突直接放宽为完成。

---

## 2. 已确认的代码事实

| 编号 | 事实 | 主要位置 | 影响 |
|---|---|---|---|
| F1 | `RunRepo.Finish` 与 `WorkItemRepo.FinishOperation` 已各自实现 3 次 `BUSY/LOCKED` 重试，退避 25/50ms | `internal/storage/run_finalization.go`、`task_operation_repo.go` | 当前存在两份相同策略，后续新增路径容易继续复制 |
| F2 | `retryableSQLiteBusyError` 使用 `errors.As`，而诊断层已有 `DatabaseErrorCode` / `DiagnosticErrorAs` | `internal/storage/diagnostics.go` | 锁错误位于 `DiagnosticCause` 链时可能漏识别 |
| F3 | `SaveFinalization` 无 `BUSY/LOCKED` 重试 | `internal/storage/run_finalization.go` | 终态意图可能根本未落库，Run 停在活动态却没有 `retry_finalization` 依据 |
| F4 | `RecordFinalizationFailure` 不检查 `RowsAffected`，调用方忽略错误 | `run_finalization.go`、`internal/agent/engine.go` | 暂存行不存在时仍返回成功；`failure_code` 可能为空，恢复投影看不到重试入口 |
| F5 | `persistenceFailure` 会用 `terminal_persistence` / `task_state_conflict` 覆盖原失败码 | `internal/agent/engine.go` | 原始 `operation_evidence_unconfirmed` 等关键安全语义丢失 |
| F6 | 流式 flush 失败会把原始 cause 替换成 flush 错误 | `internal/agent/run_stream.go` | 主失败原因被次级展示/持久化错误遮蔽 |
| F7 | `BeginOperation` 无 `BUSY/LOCKED` 重试；`ErrTaskPolicyRequired` 会落入通用证据失败分支 | `internal/storage/task_operation_repo.go`、`internal/tools/task_effect.go` | 工具未执行却可能停轮；策略配置错误被误归为操作证据失败 |
| F8 | `FinishOperation` 的 `operationConflictError` 会被守卫当成普通非致命文本吞掉 | `internal/tools/task_effect.go`、`guard.go` | 回执提交后的任务归属冲突可能没有按 `task_state_conflict` 停止 Run |
| F9 | `RecordCompletion` 无 `BUSY/LOCKED` 重试，但已有 `RequestID + RequestDigest` 幂等基础 | `internal/storage/task_completion_repo.go` | 瞬时锁竞争会把已完成交付变成工具失败，诱导模型重复调用 |
| F10 | Usage 的 `BeginAttempt` / `MarkAttemptDispatched` 无重试；`FinishAttempt` 外层有 2 次任意错误重试且上下文仅 5 秒 | `internal/storage/usage_attempt_repo.go`、`internal/provider/usage_wire.go` | 重试策略不一致，且容易与 SQLite 5 秒 `busy_timeout` 叠加 |
| F11 | Run 孤儿恢复和任务恢复都使用整批事务 | `internal/storage/run_repo.go`、`task_terminal_repo.go` | 单条记录冲突或持续锁竞争会阻塞全部恢复 |
| F12 | `sameFinalizationIntent` 未比较 `UsageMetrics` | `internal/storage/run_finalization.go` | 重试可能接受不同用量意图 |
| F13 | 模型重试提示 `AppendPart` 失败会返回 `RewriteError`，阻止原本可重试的模型请求 | `internal/agent/model_retry.go` | 展示写失败杀死业务重试 |
| F14 | `web_fetch` 在 `client.Do` 超时/断网后仍上报 `not_started` | `internal/tools/builtin/web_fetch.go` | 请求可能已到达服务端，审计事实不准确 |
| F15 | worktree 已由 Git 创建、DB 登记失败后，子代理统一返回 `worktree_create_failed + ErrToolNotStarted` | `internal/agent/worktree.go`、`subagent.go` | 可能产生孤儿 worktree/分支，并诱导重试创建新目录 |
| F16 | `LatestTaskWrites` 把所有成功 `file_write` / `document_render` 都视为交付候选，不区分临时 staging 文件 | `internal/storage/task_operation_repo.go:75-103` | `.walle-stage.patch` 等临时文件会进入交付证据和变更卡片 |
| F17 | `captureDelivery` 与 `validateCompletionFiles` 要求候选文件当前存在且哈希匹配 | `internal/agent/task_completion.go:118-196`、`internal/storage/task_completion_repo.go:204-230` | 临时补丁在 Git 提交后删除，会直接使完成候选失效 |
| F18 | `finalCompletionCheck` 在 Run 终态再次按候选指纹核验；失效后任务回到 `ready` | `internal/agent/task_completion.go:199-221`、`internal/workitem/terminal.go:46-48` | 用户看到 Run 已完成但任务仍是待完成，且缺少明确失效原因 |
| F19 | `TaskComplete` 只记录完成候选，不封口后续工具副作用 | `internal/tools/builtin/workitem_tools.go:159-195`、`internal/workitem/manager.go:240-249` | 模型可在候选提交后删除或修改文件，静默破坏已声明交付 |
| F20 | Git 提交只表现为 Shell 操作，没有结构化的一等完成证据 | `internal/tools/builtin/shell_exec.go:213-220`、`internal/storage/task_completion_repo.go` | 实际提交哈希、提交路径和暂存区状态无法参与终态复核 |

### 2.1 对前述建议的一处修正

此前分析曾建议把 `finalizeMessageProgress` 改为 savepoint best-effort。进一步核对契约后，本方案**不采纳整体降级**：

- 工程契约 §5.7 要求 Run、助手消息、任务、检查点和终态尾部可靠提交；
- §5.8 要求终态事务保存最终展示修订；
- `ProgressTail` 是最终正文的事实来源，不能静默丢失。

因此：

- 瞬时 `BUSY/LOCKED`：随终态事务一起有界重试；
- 确定性 `ErrProgressConflict`：仍按终态持久化失败处理；
- 只有非终态展示写继续按 §5.8 降级。

若未来确实要把终态尾部改成 best-effort，必须先修订工程契约，不能在本修复中偷偷放宽。

### 2.2 已确认的完成证据死循环

2026-12-26 的两次连续 Run 提供了完整复现：

| 项目 | 第一轮 | 第二轮 |
|---|---|---|
| 任务 | `5c13ae0e-87c6-4a8f-9513-eba40dfbceca` | 同一任务 |
| Run | `run-68c3fe93-1cbb-4374-bcbe-92412ec3d088` | `run-6b907000-4cfa-468d-a786-c0014a92aa78` |
| Run 终态 | `done` | `done` |
| 任务终态 | `ready` | `ready` |
| 完成候选文件 | 仅 `.walle-stage.patch` | 仅 `.walle-stage.patch`（重建的 43 字节假补丁） |
| 实际 Git 结果 | 提交 `254625b`，包含 7 个业务文件 | 沿用同一提交 |

两次都成功写入过 `conversation_task_completions`，但 `file_evidence_json` 只包含临时补丁；`run_files` 也只记录该补丁，因此界面显示“新增/修改 1 个文件 +1 -0”，与实际提交的 7 个文件不一致。

故障链：

```text
file_write .walle-stage.patch
→ git apply --cached
→ git commit 成功
→ 删除 .walle-stage.patch
→ TaskComplete 捕获到唯一“交付文件”已缺失
→ 候选无法提交或提交后终态复核失效
→ 任务保持 ready
→ 用户点击“整理完成”
→ 新 Run 再次进入同一循环
```

第二轮中，模型为了满足校验甚至重建了 43 字节假补丁；候选提交后再次删除，终态复核再次失效。

责任链：

1. `LatestTaskWrites` 无临时/交付分类；
2. `captureDelivery` 把临时补丁当作必须继续存在的交付物；
3. `TaskComplete` 提交候选后仍允许后续副作用；
4. `finalCompletionCheck` 只返回 `Invalid`，没有把失效原因反馈给模型或恢复投影；
5. `DecideTaskTerminal` 在候选失效时保留 `ready`，形成静默死循环。

**结论：这是完成证据模型缺陷，不是 SQLite 锁噪音，也不是“整理完成”按钮重试失效。**

---

## 3. 目标与非目标

### 3.1 目标

1. 关键幂等写遇到瞬时 SQLite 锁竞争时，在统一预算内自动恢复。
2. 重试只重新提交同一事务、同一 Attempt/Request/Receipt，不重新执行模型、工具或 Hook。
3. 主业务失败码、失败阶段和原始 cause 不被次级持久化错误覆盖。
4. 启动恢复逐条容错，单条失败不回滚整批。
5. 副作用已派发或已产生外部效果时，审计状态不得误报为“未执行”。
6. 不增加持久状态和 schema，降低长期维护成本。
7. 临时 staging 文件不得进入交付证据、完成候选或变更卡片。
8. 完成候选提交后，后续副作用必须在执行前被拒绝，不能静默破坏候选。
9. 真实交付物缺失、哈希漂移、写冲突和未决操作仍按原契约阻止完成。

### 3.2 非目标

- 不实现 `evidence_pending` 状态或持久回执队列。
- 不新增失败码、DTO 字段、StreamEvent 字段或 Wails 绑定。
- 不修改已应用迁移，不批量改写历史数据。
- 不自动重放未知副作用，不自动回滚已提交文件。
- 不自动删除登记失败的 worktree。
- 不调整同键熔断、`toolLoopGuard`、请求重试或段级重入阈值。
- 不重构整个 §5.7，只修与本方案直接相关的故障语义。
- 不自动提交、重置、清理或改写 Git 工作区。
- 不自动重建或删除 `.walle-stage.patch` 等临时补丁。
- 不把真实交付物缺失、哈希漂移或写冲突直接放宽为完成。
- 不在 Phase 0.5 引入 Git 提交证据的新表或新列；该增强单独评审。

---

## 4. 复杂度红线

| 红线 | 约束 |
|---|---|
| R1 | 全仓只保留一个 SQLite 瞬时写锁重试 helper |
| R2 | 最多 3 次尝试，退避 25/50ms；不在 helper 内再套业务重试 |
| R3 | 只重试可证明幂等的完整事务；单条 SQL 局部重试不作为默认方案 |
| R4 | `BeginOperation` 的 `AttemptID` 必须在重试循环外生成，重试复用同一身份 |
| R5 | 不用 `errors.Join` 混合主失败与次级持久化失败；使用单分类链 + `DiagnosticCause` |
| R6 | 不新增持久状态、失败码、后台队列或运行时开关 |
| R7 | 不吞确定性终态冲突，不伪造成功，不重跑副作用 |
| R8 | 保留当前工作区大量未提交改动，实施时逐文件合并，不回退、不覆盖他人工作 |
| R9 | 临时/交付路径只保留一个纯函数判定，`LatestTaskWrites`、完成核验和变更卡片不得各写一套 |
| R10 | 只排除应用保留的临时路径命名空间，不按扩展名、文件内容或模型声明猜测交付物 |
| R11 | 完成候选封口使用 Run 内单一标记，由守卫在副作用执行前统一拒绝，不在各工具内分支 |
| R12 | 不为修一次 `.walle-stage.patch` 增加自动重建、自动删除或第二套完成状态机 |

---

## 5. 目标故障矩阵

| 失败点 | 瞬时 `BUSY/LOCKED` | 重试耗尽 | 是否重跑副作用 |
|---|---|---|---|
| `BeginOperation` | 同一 `AttemptID` 重试事务 | 未执行；按规则裁决为 `operation_evidence_not_started` 或非致命结果 | 否 |
| `SaveFinalization` | 同一输入重试 upsert | `terminal_persistence`；无意图则不得投影 `retry_finalization` | 否 |
| `RunRepo.Finish` | 同一终态意图重试 | 保留 `run_finalizations`，投影 `retry_finalization` | 否 |
| `FinishOperation` | 同一回执重试 | 操作保持 `pending`，进入 `operation_evidence_unconfirmed` | 否 |
| `RecordCompletion` | 同一 `RequestID + RequestDigest` 重试 | 返回工具失败，可稍后同一请求重试 | 否 |
| Usage `BeginAttempt` | 同一 Attempt 重试 | `usage_persistence`，模型尚未派发 | 否 |
| Usage `MarkAttemptDispatched` | 同一 Attempt 重试 | `usage_persistence`，模型尚未派发 | 否 |
| Usage `FinishAttempt` | 同一 Receipt 重试 | `usage_persistence`，不重新派发模型 | 否 |
| `RecordFinalizationFailure` | 不做业务重试，避免 `attempts` 重复递增 | 记录诊断，不覆盖主结果 | 否 |
| 非终态展示写 | 按 §5.8 降级 | 继续业务 | 否 |
| 终态 `ProgressTail` 确定性冲突 | 不适用 | 终态持久化失败，停止 | 否 |
| `web_fetch` 派发后失败 | 不适用 | `unknown` / 网络失败，交模型 | 否 |
| worktree 登记失败 | 可重试 DB 登记 | 效果未知，保留现场供检查 | 否 |
| 写入保留临时路径（如 `.walle-stage.patch`） | 不适用 | 保留操作审计，但不进入交付证据和变更卡片 | 否 |
| 完成候选提交后再次调用副作用工具 | 不适用 | 执行前拒绝，候选保持封口 | 否 |
| 真实交付物在声明后被删除/修改 | 不适用 | 候选失效，继续阻止完成 | 否 |
| Git 提交任务 | 不适用 | 当前按模型显式证据收尾；一等 Git 证据为后续增强 | 否 |

---

## 6. 分阶段实施计划

### Phase 0：规则澄清与基线冻结

**目标**：避免代码修复与工程契约冲突。

#### 0.1 建议新增 §5.11「存储可靠性与重试契约」

建议规则正文至少包含：

- SQLite `BUSY/LOCKED` 属于瞬时写竞争，不得直接等同最终持久化失败；
- 只有可证明幂等的完整事务允许有界重试；
- 重试不得重新执行模型、工具、Hook 或其它外部副作用；
- 重试预算、退避、取消和错误分类由存储层统一实现；
- 业务层不得叠加任意错误重试，避免乘法放大等待时间；
- 次级持久化失败不得覆盖主业务失败码；
- 终态尾部等必要证据的确定性冲突仍须停止，不得按展示降级吞掉。

#### 0.2 建议修订 §5.7 的 `operation_evidence_not_started` 语义

当前 §5.7 规定 `operation_register` / `file_snapshot` 失败归致命 `operation_evidence_not_started`，与“可证明未执行应交模型处理”的原则存在张力。

建议改为：

> 操作登记或写前快照在瞬时存储故障重试耗尽后，如能证明工具尚未执行，应作为非致命工具结果交模型修正；只有无法证明未执行、涉及高风险边界或证据完整性受损时才停止 Run。

**执行门槛**：

- 该修订必须单独评审、单独提交，scope 用 `rule`；
- 未批准前，代码只做“减少锁噪音”的重试，不改变 `not_started` 的致命语义；
- 批准后，再修改分类器、守卫和恢复投影，并补完整回归。

#### 0.3 基线动作

- 保留当前 `FinishOperation` 重试实现和测试；
- 记录当前 `go test ./internal/storage ./internal/agent ./internal/tools ./internal/provider -count=1` 结果；
- 不在本阶段修改生产代码。

**验收**：规则修订获批或明确暂缓；基线测试结果可追溯。

---

### Phase 0.5：完成证据生命周期修复（P0）

**目标**：消除“临时补丁被当作唯一交付物 → 提交后清理 → 完成候选失效 → 任务反复回到 ready”的死循环，同时不放松真实交付校验。

本阶段独立于 SQLite 锁竞争，优先级高于 Phase 1–5。

#### 0.5.1 前置规则澄清

建议在工程契约 §5.7 增加两条不变量：

1. **保留临时路径不是交付证据**
   工作区根下的 `.walle/`、`.walle-*.patch`、`.walle-write-*.tmp`、`.walle-undo-*` 等应用保留命名空间仅用于 staging、撤销或恢复。它们可以保留操作审计，但不得进入完成候选、交付指纹核验、Run 变更卡片或撤销入口。用户交付物必须使用非保留路径。

2. **完成候选是副作用封口**
   `TaskComplete` 成功记录候选后，当前 Run 不得再执行会改变工作区或外部状态的工具。只读核对可以继续；新的副作用必须由模型先完成全部清理和验证，再提交完成候选，或显式开启新 Run。

**执行门槛**：

- 规则修订独立评审、独立提交，scope 用 `rule`；
- 未批准前只补回归测试和设计，不改变现有完成语义；
- 不得用“临时文件统一忽略”放宽真实交付物缺失、哈希漂移、写冲突或未决操作。

#### 0.5.2 最小实现：临时路径分类

新增一个纯函数，作为唯一判定来源，例如：

```go
func IsTaskInternalArtifactPath(path string) bool
```

约束：

- 只识别工作区根下的保留命名空间；
- Windows 大小写、分隔符和 `./` 前缀先规范化；
- 不按扩展名、文件内容或模型声明猜测；
- 不引入 schema、DTO 或事件字段。

复用位置：

- `LatestTaskWrites`：跳过内部临时路径，避免进入完成候选；
- `captureDelivery` / `validateCompletionFiles`：使用同一判定，防止两条路径漂移；
- `RunResultService` 的 Run 文件卡片：过滤内部临时路径；
- 撤销入口：内部临时文件不进入用户可撤销交付列表。

`file_write` 操作本身仍正常记账，不能因为“不是交付物”而丢弃审计。

#### 0.5.3 最小实现：完成候选封口

在 `tools.RunContext` 增加 Run 内单一状态：

- `completionSealed`；
- `effectfulInFlight` 计数；
- 一个互斥锁或等价单写者机制。

守卫规则：

1. 副作用工具执行前，在同一锁内检查 `completionSealed` 并增加在途计数；
2. `TaskComplete` 提交前，在同一锁内要求 `effectfulInFlight == 0`；
3. 存在在途副作用时，`TaskComplete` 不写候选，返回固定说明：“仍有工具正在执行，请等待结果收尾后再提交完成”；
4. 无在途副作用时记录候选，成功后设置 `completionSealed=true`；
5. 记录候选失败时不得设置封口标记；
6. 封口后仅允许 `EffectNone` 的只读工具；`file_write`、`document_render`、`shell_exec`、Hook、子代理等副作用入口在启动前拒绝；
7. 拒绝不能产生操作行，不能重跑工具，不能改写已有候选。

该状态只活在当前 Run 执行上下文中；崩溃恢复仍以持久完成候选和终态复核为准，不新增持久状态。

#### 0.5.4 测试先行

先添加以下失败测试，确认当前实现会复现：

1. `file_write .walle-stage.patch` → 模拟 `git apply --cached` / `git commit` → 删除补丁 → `TaskComplete` → 任务进入 `completed`。
2. 临时补丁不出现在 `completion.Files` 和 Run 文件卡片中。
3. 真实交付物 `result.txt` 在声明后被删除，任务仍不得完成。
4. `TaskComplete` 成功后调用 `file_write` / `shell_exec`，工具在实际执行前被拒绝，操作数为 0。
5. `TaskComplete` 与在途副作用并发时，不产生半封口候选；在途收尾后可重新提交。
6. 同一 `RequestID` 重复 `TaskComplete` 保持幂等，不产生第二条 completion。
7. 非 Git 工作区的临时补丁清理不影响完成。
8. Windows 大小写和 `./.walle-stage.patch` 路径规范化后仍被识别为内部临时路径。

测试必须经真实 `file_write`、Shell/任务上下文、`RecordCompletion`、`RunRepo.Finish` 公开入口，不得只手工拼接 `Facts`。

#### 0.5.5 主要文件

- `internal/storage/task_operation_repo.go`
- `internal/storage/task_completion_repo.go`
- `internal/agent/task_completion.go`
- `internal/tools/guard.go`
- `internal/tools/task_effect.go`
- `internal/tools/builtin/workitem_tools.go`
- `internal/services/run_result_service.go`
- 对应 storage / agent / tools / services 测试

#### 0.5.6 验收

- [ ] `.walle-stage.patch` 写入、提交、删除后，任务可正常完成。
- [ ] 完成候选和 Run 变更卡片不再包含临时补丁。
- [ ] 真实交付物缺失或漂移仍阻止完成。
- [ ] 完成候选提交后，副作用工具在实际执行前被拒绝。
- [ ] 并发在途副作用不会产生半封口候选。
- [ ] 未新增 schema、持久状态、失败码、DTO 或事件字段。
- [ ] 后端三项全量验证、前端 build/test、gofmt 和 diff 检查通过。

#### 0.5.7 回滚

- 关闭完成封口标记即可恢复原执行行为；
- 删除临时路径过滤即可恢复原完成证据行为；
- 不回滚数据库，因为本阶段不新增迁移；
- 不删除历史 completion 或 operation 记录；
- 不自动清理用户工作区中的临时补丁。

#### 0.5.8 后续增强：Git 提交一等证据

当前 P0 只解决临时补丁死循环，不把 Git 提交提升为新完成证据类型。若后续需要“Git 提交即交付”的强校验，单独设计：

- `shell_exec` 在命令前后读取 Git HEAD，HEAD 变化时由服务端生成结构化提交证据；
- 记录提交哈希、提交路径、暂存区清洁状态和工作区身份；
- 终态复核提交对象仍存在、相关路径未被后续修改；
- 模型填写的提交哈希不得作为可信证据；
- 持久化结构优先评估追加迁移，不与 Phase 0.5 捆绑。

---

### Phase 1：统一 SQLite 瞬时写锁重试 helper

**目标**：消除重复实现，建立唯一重试策略。

#### 1.1 新增存储层 helper

建议新增 `internal/storage/retry.go`：

```go
func retryTransientSQLiteWrite(ctx context.Context, fn func() error) error
```

约束：

- 最多 3 次尝试；
- 仅识别 SQLite 主错误码 5/6；
- 退避 25ms、50ms；
- 每次重试前检查 `ctx.Err()`；
- 取消时立即返回，不继续等待；
- 使用 `DatabaseErrorCode` / `DiagnosticErrorAs` 统一提取数值码；
- 只接收 repo 原始存储错误，不包装领域分类错误。

#### 1.2 迁移现有重复实现

- `RunRepo.finishWithRetry` 改为调用统一 helper；
- `WorkItemRepo.FinishOperation` 改为调用统一 helper；
- 删除两份重复循环；
- 保持现有 25/50ms 行为和测试断言不变。

#### 1.3 测试

新增表驱动测试：

- code 5 / 6 首次失败后成功；
- 连续 3 次失败后返回最后错误；
- 非 BUSY/LOCKED 错误只尝试 1 次；
- 退避期间取消立即返回；
- `DiagnosticCause` 中的 SQLite 码可识别；
- 同一回执重复提交不产生第二行结算。

**主要文件**：

- `internal/storage/retry.go`（新增）
- `internal/storage/retry_test.go`（新增）
- `internal/storage/diagnostics.go`
- `internal/storage/run_finalization.go`
- `internal/storage/task_operation_repo.go`
- `internal/storage/task_operation_retry_test.go`

**验收**：现有 `Finish` / `FinishOperation` 测试全绿；helper 成为唯一重试入口。

---

### Phase 2：覆盖关键幂等写路径

**目标**：把统一 helper 应用到真正需要恢复的持久化事务。

#### 2.1 `SaveFinalization`

- 将完整事务包装为 `saveFinalizationOnce`；
- 外层使用统一 helper；
- 同一 `FinishRunInput` 重试，不生成新意图；
- 补 BUSY/LOCKED 恢复和预算耗尽测试。

#### 2.2 `BeginOperation`

- 将参数校验和 `AttemptID` 生成移到重试循环外；
- 重试复用同一 `AttemptID`；
- 只重试事务内的瞬时锁错误；
- 领域拒绝、参数错误、取消不重试；
- 补“首次 BUSY 后成功只产生一条 operation/attempt”测试。

#### 2.3 `RecordCompletion`

- 将完整事务包装为 `recordCompletionOnce`；
- 使用同一 `RequestID + RequestDigest` 重试；
- 提交成功但回包丢失时，重试返回同一 completion；
- 补并发 + BUSY 组合测试。

#### 2.4 UsageAttempt

- `BeginAttempt`、`MarkAttemptDispatched`、`FinishAttempt` 在存储层使用统一 helper；
- 删除 `internal/provider/usage_wire.go` 外层“任意错误重试 2 次”的循环；
- 保留 5 秒收尾上下文，但不再与业务重试相乘；
- 补“模型请求只派发一次、计量回执可重试”的测试。

#### 2.5 终态意图一致性

- `sameFinalizationIntent` 增加 `UsageMetrics` 比较；
- 补“仅用量意图不同也返回 `ErrFinalizationConflict`”测试。

#### 2.6 `RecordFinalizationFailure`

- 检查 `RowsAffected == 1`；
- 无暂存行时返回 `ErrNotFound`；
- 调用方只记录诊断，不覆盖主失败码；
- 不增加业务重试，避免 `attempts` 重复递增。

**主要文件**：

- `internal/storage/run_finalization.go`
- `internal/storage/task_operation_repo.go`
- `internal/storage/task_completion_repo.go`
- `internal/storage/usage_attempt_repo.go`
- `internal/provider/usage_wire.go`
- 对应测试文件

**验收**：所有目标路径在 BUSY/LOCKED 后恢复；无重复 operation、completion、usage 或 finalization 行。

---

### Phase 3：修复错误归属与展示降级

**目标**：让“主失败”和“记账失败”各归其位。

#### 3.1 保留主失败码

修改 `internal/agent/engine.go` 的 `persistenceFailure`：

- 若 `result.FailureCode` 已有有效主分类，保持不变；
- 只有主分类为空时，才使用 `terminal_persistence` / `task_state_conflict`；
- 终态保存失败写入 `run_finalizations.failure_code` 和诊断字段；
- 事件、日志和 `RunResult` 继续使用主分类；
- 返回上层的错误保留主 cause，次级错误通过诊断链暴露。

#### 3.2 流式 flush 不得替换主 cause

修改 `internal/agent/run_stream.go`：

- flush 失败时保留原始 `cause`；
- 使用内部单分类包装类型暴露主错误；
- 次级 flush 错误通过 `DiagnosticCause()` 或专用诊断方法暴露；
- 不使用 `errors.Join` 让上层猜根因。

#### 3.3 模型重试展示写降级

修改 `internal/agent/model_retry.go`：

- `AppendPart` 失败只记录脱敏 Warn；
- 继续发布 `EventModelRetry` 并执行原定重试；
- 不再返回 `RewriteError`。

#### 3.4 区分 `BeginOperation` 策略错误与存储错误

修改 `internal/tools/task_effect.go`：

- `ErrTaskPolicyRequired` 使用独立领域分支；
- 返回固定、安全的模型可见说明；
- 不包装为 `OperationEvidenceError`；
- 工具执行数必须为 0。

#### 3.5 `FinishOperation` 领域冲突必须上抛

- 为 `operationConflictError` 增加内部致命标记接口或专用哨兵；
- `fatalToolError` 只对该标记返回致命；
- 普通执行前 `ErrTaskConflict` 仍按 §5.7 作为非致命未执行结果；
- 补“回执提交冲突停止 Run 并落 `task_state_conflict`”测试。

#### 3.6 终态进度边界

- 不把 `finalizeMessageProgress` 整体改成 best-effort；
- BUSY/LOCKED 由 `Finish` 统一重试；
- 确定性 `ErrProgressConflict` 仍返回终态持久化失败；
- 非终态展示写继续按 §5.8 降级。

**主要文件**：

- `internal/agent/engine.go`
- `internal/agent/run_stream.go`
- `internal/agent/model_retry.go`
- `internal/tools/task_effect.go`
- `internal/tools/guard.go`
- 对应测试文件

**验收**：

- 次级持久化失败不再覆盖主失败码；
- 事件、日志、数据库分类一致；
- 模型重试不因展示写失败中止；
- 执行前领域拒绝仍非致命，回执提交领域冲突仍致命。

---

### Phase 4：启动恢复逐记录隔离

**目标**：满足工程契约 §5.7“单项失败不得中断其余记录”。

#### 4.1 Run 恢复

将 `RunRepo.RecoverInterrupted` 拆为：

1. 读取待重放 finalization 和孤儿 Run 列表；
2. 每条 finalization 独立重放；
3. 每个孤儿 Run 使用独立事务完成：
   - Run 状态更新；
   - 消息状态更新；
   - 进度封口；
   - 任务收尾；
   - 删除无法兑现的 finalization；
4. 单条失败记录诊断后继续；
5. 全局 usage/full-access 恢复放在独立事务。

#### 4.2 任务恢复

将 `ConversationTaskRepo.RecoverInterrupted` 拆为：

- 每个任务独立事务调用 `finishTaskAttempt`；
- 单条 `ErrNotFound` / `ErrTaskConflict` 回滚该任务后继续；
- `reconcileAutomaticSupersessions`、`expireConflictRetries` 作为独立全局步骤；
- 收集首个错误作为诊断返回，但不撤销已成功恢复记录。

#### 4.3 测试

- 注入一个孤儿 Run 的进度冲突，其他 Run 仍落 `interrupted`；
- 注入一个任务恢复冲突，其他任务仍完成恢复；
- 失败记录不得留下部分提交；
- 持续锁竞争不得阻塞后续记录。

**主要文件**：

- `internal/storage/run_repo.go`
- `internal/storage/task_terminal_repo.go`
- 对应恢复测试

**验收**：单条失败不影响整批；无部分提交；恢复结果可重复执行。

---

### Phase 5：修正副作用边界

**目标**：避免“外部效果已发生，审计却显示未执行”。

#### 5.1 `web_fetch`

- `ReportToolNotStarted` 只用于 URL 校验、请求构造失败；
- `client.Do` 已调用后的超时、断网、TLS/DNS 失败：
  - 上报 `TaskOperationUnknown` 或明确网络失败；
  - 返回非致命模型可见结果；
  - 不再声称“请求未发起”。

#### 5.2 worktree 登记失败

当前最小修复：

- 为 DB 登记失败增加内部类型化错误，例如 `worktreeRegistrationUnknown`；
- 子代理不得返回 `ErrToolNotStarted`；
- 返回“worktree 可能已创建，需检查现场”的中性说明；
- 保留路径/分支供诊断，但不得进入前端摘要或未脱敏日志；
- 不自动删除目录或分支。

完整 intent/adopt 设计暂缓：

> 先持久化 worktree intent → 执行 `git worktree add` → 标记 active；恢复时按确定路径/分支 adopt 或清理。

该设计需要独立评审，不在本轮 schema 范围内。

**主要文件**：

- `internal/tools/builtin/web_fetch.go`
- `internal/agent/worktree.go`
- `internal/agent/subagent.go`
- 对应测试

**验收**：不再出现“请求已派发/worktree 已创建却标记未执行”的审计误报；不引入自动删除风险。

---

### Phase 6：完整验证与交付

#### 6.1 分层验证

```bash
# 存储层
go test ./internal/storage -count=1

# Agent 与工具集成
go test ./internal/agent ./internal/tools/... -count=1

# Provider 计量
go test ./internal/provider -count=1

# 全量后端
go build ./...
go vet ./...
go test ./...

# 前端
pnpm --dir frontend build
pnpm --dir frontend test

# 格式与差异
gofmt -l <本轮修改的 Go 文件>
git diff --check
```

#### 6.2 故障注入要求

测试必须覆盖真实事务边界：

- `BeginTx` 返回 BUSY/LOCKED；
- `ExecContext` 返回 BUSY/LOCKED；
- `Commit` 返回 BUSY/LOCKED；
- 已提交但回包丢失后的幂等重放；
- 取消发生在退避期间；
- 非锁错误不重试。

禁止只用 mock 在业务方法外层返回错误，导致测试无法证明事务重试安全。

#### 6.3 建议提交拆分

1. `docs(rule): 明确存储瞬时故障重试与失败归属`（规则获批后）
2. `docs(rule): 明确临时交付边界与完成候选封口`（规则获批后）
3. `fix(workitem): 修复临时补丁完成证据死循环`
4. `refactor(storage): 统一 SQLite 瞬时写锁重试`
5. `fix(storage): 重试关键幂等持久化事务`
6. `fix(agent): 保留主失败码并隔离展示持久化错误`
7. `fix(storage): 启动恢复逐记录隔离`
8. `fix(tools): 修正网络抓取与 worktree 副作用边界`

默认不自动提交或推送，最终由用户决定。

---

## 7. 测试矩阵

| 测试主题 | 层级 | 关键断言 |
|---|---|---|
| BUSY/LOCKED 后恢复 | storage unit/integration | 第 2 次成功，只产生一条记录 |
| 重试预算耗尽 | storage | 恰好 3 次，状态保持 pending，错误码保留 |
| 非锁错误 | storage | 只尝试 1 次 |
| 取消 | storage | 退避期间立即返回，不继续重试 |
| DiagnosticCause 锁错误 | storage | 能识别 SQLite 5/6 |
| BeginOperation 身份稳定 | storage | 重试复用同一 AttemptID，无重复 operation |
| SaveFinalization 意图稳定 | storage | 重试后只有一条 finalization，输入不变 |
| RecordCompletion 幂等 | storage | 同一 RequestID/Digest 返回同一 completion |
| Usage 不重复派发 | provider/storage | 模型请求一次，计量回执可重试 |
| 主失败码保留 | agent | 次级终态失败不覆盖 operation_evidence 等主码 |
| flush 不替换 cause | agent | 主 cause 可被 errors.Is，次级错误可诊断 |
| 模型重试展示降级 | agent | AppendPart 失败仍执行模型重试 |
| 回执领域冲突 | tools/agent | 停止 Run 并落 task_state_conflict |
| 恢复逐记录隔离 | storage | 单条失败，其余记录继续，无部分提交 |
| web_fetch 派发失败 | tools | 状态为 unknown/网络失败，不是 not_started |
| worktree 登记失败 | agent | 不返回 not_started，不自动删除现场 |
| 临时补丁清理 | agent/storage | 临时路径不进入 completion.Files，任务正常完成 |
| 临时路径显示 | services | Run 文件卡片不显示 .walle-stage.patch |
| 真实交付物删除 | agent/storage | 声明后删除真实文件仍阻止完成 |
| 完成候选封口 | tools/agent | 后续副作用执行前拒绝，操作数为 0 |
| 封口并发边界 | tools/agent | 在途副作用存在时不写半封口候选 |
| TaskComplete 幂等 | storage | 同一 RequestID 只产生一条 completion |

---

## 8. 风险与缓解

| 风险 | 缓解 |
|---|---|
| 重试叠加导致长时间卡住 | 只保留 storage helper；删除 provider 外层任意错误重试；不在业务层再套 BUSY 重试 |
| 重试产生重复副作用 | 只重试事务，不重跑模型/工具/Hook；复用 AttemptID、RequestID、Receipt |
| 主失败码被覆盖 | 单分类链包装主错误，次级错误走 DiagnosticCause |
| 恢复部分提交 | 每 Run/每 Task 独立事务，失败整体回滚该记录 |
| 终态正文丢失 | 不整体降级 finalizeMessageProgress；确定性冲突仍停止 |
| worktree 清理误删 | 不自动删除；intent/adopt 设计独立评审 |
| 临时路径过度排除 | 只排除保留命名空间；真实交付物仍逐路径核验 |
| 完成封口误伤只读核对 | 仅封口副作用工具，`EffectNone` 只读工具继续允许 |
| 完成封口并发竞态 | 在途计数与封口状态在同一锁内转换；存在在途副作用时不写候选 |
| 规则冲突 | 规则修订独立审批、独立提交；未批准前不改变语义 |
| 污染现有未提交工作 | 只新增本方案文档；实施时逐文件合并，不回退工作区 |

---

## 9. 验收清单

- [ ] 临时 staging 文件不进入完成候选、交付指纹和 Run 变更卡片。
- [ ] 临时补丁在 Git 提交后删除，任务仍能正常完成。
- [ ] 完成候选提交后，后续副作用工具在执行前被拒绝。
- [ ] 真实交付物缺失、漂移或写冲突仍阻止完成。
- [ ] 全仓只有一个 SQLite BUSY/LOCKED 重试 helper。
- [ ] `Finish`、`FinishOperation`、`SaveFinalization`、`BeginOperation`、`RecordCompletion`、UsageAttempt 使用统一策略。
- [ ] 重试不重复执行模型、工具或 Hook。
- [ ] 重试不产生重复 operation、completion、usage、finalization 记录。
- [ ] 次级持久化失败不覆盖主失败码和主 cause。
- [ ] 模型重试不因展示写失败中止。
- [ ] `BeginOperation` 策略错误不再误归操作证据失败。
- [ ] `FinishOperation` 回执领域冲突按 `task_state_conflict` 处理。
- [ ] 启动恢复单条失败不阻塞其余记录，且无部分提交。
- [ ] `web_fetch` 派发后失败不再误报未执行。
- [ ] worktree 登记失败不再误报未启动，不自动删除现场。
- [ ] 未新增 schema、持久状态、失败码、DTO 或事件字段。
- [ ] 后端三项全量验证、前端 build/test、gofmt 和 diff 检查通过。

---

## 10. 暂缓事项

1. `evidence_pending` 持久状态：当前 `pending/unknown + failure_code/stage` 已能表达，新增状态收益不足以覆盖迁移和恢复复杂度。
2. worktree intent/adopt：需要独立 schema 与崩溃恢复设计。
3. 失败码机器可读目录：可作为规则治理优化，不与本次修复捆绑。
4. §5.7 拆分与规则稳定 ID：属于文档治理重构，另行实施。
5. 终态尾部 best-effort：与当前契约冲突，需先修订规则并证明不会丢失最终正文。
6. Git 提交一等完成证据：需要结构化捕获提交哈希、路径和暂存区状态，单独评审持久化结构。
7. 完成候选失效原因的完整 UI 投影：Phase 0.5 先通过封口避免模型主动破坏候选；外部漂移仍按现有契约阻止完成，详细原因投影另行设计。
