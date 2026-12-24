# 文件写入与执行可靠性优化方案（审计收紧版）

> 状态：Phase 1 已实施；Phase 2 代码已在工作区实现，但 Windows 原生验收及硬链接/ACL 决策尚未完成，当前不作为发布启用；Phase 3–4 待实施。本文同时记录设计边界与当前落地进度。
>
> 代码基线：`53f74535bc7a5a02fecb6126b11e87750167ec6f`。审计工作区另有未提交改动，因此本文以函数名、错误链和测试行为为锚点，不把行号当作契约。
>
> 复核：2026-12-20。本轮重点审查“方案自身是否增加复杂度或引入新的 Run 中断点”，已收紧失败码、平台适配、新文件创建、追加和语义无进展范围。
>
> 进度边界补充：2026-12-21。P0 对话进度可靠性已按[Run 修复方案](run-reliability-repair-plan.md)实施；本文 Phase 2 的提交组件已接入工作区代码，但仍需完成 Windows 原生验收和发布决策，不因 P0/P1/P2 测试通过而视为可发布。
>
> 规则依据：[工程契约 §4](../.rule/engineering-contract.md#4-错误处理契约)、[§5.7](../.rule/engineering-contract.md#57-会话任务单-run-推进与失败归属must)、[§5.8](../.rule/engineering-contract.md#58-对话进度与工具批次must)、[§8](../.rule/engineering-contract.md#8-测试契约)、[§9](../.rule/engineering-contract.md#9-静态检查与完成标准)、[§10](../.rule/engineering-contract.md#10-安全红线契约)。
>
> 相关设计：[M7 会话任务与单 Run 推进](m7-work-items.md)、[对话进度与工具批次](conversation-progress-design.md)、[工作区设计](workspace-design.md)。

## 0. 审计结论与复杂度红线

### 0.1 结论

原方案方向正确，但直接实施会引入不必要的状态机、平台 syscall、失败码兼容和自动中断风险。本版保留四项最小修复：

1. 已有普通文件覆盖写改为“完整暂存后替换”，避免 `O_TRUNC` 留下半文件；`retryVersion` 已存在目标的冲突重试分支暂不接入，保留其同句柄校验语义。
2. `WriteHistory` 增加可证明未执行时的释放入口，修复 pending 泄漏。
3. 文件写入在暂存失败时持久化真实的 `failed + not_started`，而不是默认 `unknown`。
4. 进度错误复用现有失败码和恢复投影，避免公开码、持久化码和旧版本恢复行为不一致。

本版**不实施**语义无进展守卫、新失败码、自定义 Windows 重命名、新文件原子发布和追加原子化。

### 0.2 本轮发现的关键缺口

| 优先级 | 发现 | 本版处理 |
| --- | --- | --- |
| P0 | `invokeRecordedEffect` 的 `notStarted` 还受 `callErr` 类型门控；普通 I/O error 即使带有可信未启动回执，也可能被持久化为“可能已有副作用” | 新增内部哨兵 `ErrToolNotStarted`，仅用于可信的“已准入但未产生目标副作用”失败；纳入现有门控，但不作为致命错误 |
| P0 | `file_write` 在打开文件前就报告 `unknown`，随后暂存、权限或打开失败会继承未知结果 | 将 `unknown` 上报推迟到替换、追加或直接写目标即将开始之前 |
| P1 | 原方案让 `WriteHistory` 与方法操作日志分别维护多阶段状态机，存在双重事实来源 | 只保留内存中的预留对象与 `Commit/Abort`；操作状态继续由现有操作日志独占 |
| P1 | 原方案新增 `conversation_progress` 持久化失败码，旧版本会默认提供继续入口 | 复用 `operation_evidence` / `tool_batch_failed`；公开错误码仍可细分，不新增持久化枚举 |
| P1 | 语义无进展直接复用 `TaskSegmentFacts` 会把新操作成功、同哈希写入等当作硬进展，也可能误停正常读取和构建 | 本轮不改行为；只记录为后续独立课题 |
| P1 | 自定义 Windows 重命名 syscall 与 `os.Root` 根约束、文件占用和系统版本组合复杂 | 本轮只评估标准库 `os.Root.Rename`；不新增平台 syscall |
| P1 | 为新文件增加 no-replace 原子发布会扩大平台与崩溃恢复范围 | 新文件创建保持现有 `O_EXCL` / 直接写语义，不并入覆盖写改造 |
| P2 | 临时文件全局排除、启动自动清理、目录 fsync 会显著扩大改动面 | 本轮只保证成功/失败路径清理；崩溃残留保留并记录，不自动推断归属 |

### 0.3 复杂度预算（MUST）

本轮实施必须遵守以下上限：

- 不新增数据库表、字段或迁移。
- 不新增顶层包、第三方依赖、StreamEvent 字段、Wails Service 签名或生成绑定。
- 不新增持久化写入阶段枚举；`preflight/reserve/stage/commit/receipt` 只能是函数内控制流。
- 不新增第二套操作结果状态机；`storage.TaskOperation` 与 `run_finalizations` 继续分别承担操作结果和终态重试。
- 不新增运行时配置、功能开关、后台队列或启动扫描器。
- 不新增全局“语义无进展”自动停止规则。
- 不自动回滚已经替换成功的文件，不自动重放结果未知的操作。
- 不把普通已知 I/O 失败升级为 `internal`；只有结果未知、权限/范围失效、证据持久化失败等既有安全边界才停止 Run。

### 0.4 对“不中断 Run”的准确保证

本方案保证的是：

- **可证明目标未变化的失败**返回模型可见结果，释放预留，允许模型修正后继续。`oldText` 读取时的文件锁、共享冲突和瞬时 I/O 失败记录为 `failed + not_started`，不再升级为 `scope_changed`；只有路径逃逸、主根身份变化或授权失效才保留范围停止。
- **取消、撤权、结果未知、证据保存失败**仍按工程契约停止或进入既有恢复边界，不能为了“不中断”而放宽安全约束。写冲突只阻塞受影响目标：安全的 `oldText` 局部编辑可读回当前版本后重放并由系统自动结算；若当前文件 SHA-256 与目标整文件写入完全一致，可按可信 no-op 成功结算，即使没有工作项也不要求用户接受失败。内容不同、追加或版本不可核验时不自动重写，跳过该目标并继续其他工作。
- 不新增上述边界之外的停止条件。

因此，验收不能要求“任何故障都不停止 Run”，而应要求“停止原因准确、可证明，且不存在新的泛化 `internal` 或伪未知结果”。

## 1. 目标与非目标

### 1.1 目标

1. 已有普通文件覆盖失败时，目标不会被提前截断。
2. 暂存失败、替换前失败可证明未执行时，操作记录为 `failed + not_started`，模型可继续纠正。
3. 替换结果无法判定时，保持 `unknown` 并禁止自动重放。
4. 文件已替换但回执保存失败时，保留实际文件结果，不自动回滚。
5. 必需进度持久化失败使用现有保守恢复投影，不再落入 `internal` 的默认继续分支；可证明重复更新和允许降级的展示失败不得升级为 Run 中断。

### 1.2 非目标

- 不改变 `oldText` 唯一匹配、CRLF/LF 保留、快照和撤销契约。
- 不引入 patch 语言、模糊匹配、正则改写或二次模型修复。
- 不承诺 Windows、网络文件系统和断电场景的严格原子替换。
- 不保证新文件直接写在崩溃时不存在半文件；该问题需要单独的 no-replace 发布设计。
- 不把追加改为“读全文 + 临时文件替换”，避免改变 `O_APPEND` 并发语义。
- 不为普通任务增加总时长、总 Token 或总 Run 预算。
- 不在本轮调整 `MaxSegments`、`defaultMaxIterations`、同键熔断或完全相同批次阈值。

## 2. 已核实的代码事实

| 事实 | 影响 |
| --- | --- |
| `file_write.go` 对普通覆盖使用 `O_TRUNC`；冲突重试和完全访问分支也会 `Truncate(0)` | 写中断可能留下半文件 |
| `file_tool_path.go` 的 `closeFileToolHandle` 忽略 `Close` 错误 | 写入可能未可靠落盘但被记录成功 |
| `file_write.go` 在真正写入前调用 `ReportToolEffect(Unknown)` | 后续打开、暂存失败可能被记录为未知效果 |
| `task_effect.go` 的 `notStarted` 计算额外要求 `callErr` 属于少数类型 | 仅调用 `ReportToolNotStarted` 不足以让普通 I/O 失败成为可重试未执行 |
| `gitdiff/history.go` 首次写入前登记 `pending`，返回后没有释放入口 | 打开、写入、取消或晚期版本复核失败会阻塞同路径后续写入 |
| `classifyTaskFailure` 未识别 `ErrConversationProgress` / `ErrProgressCallUnavailable` | 进度错误可能持久化为 `internal` 或泛化批次失败 |
| `ProjectRecovery` 已把 `operation_evidence`、`tool_batch_failed` 归为 `inspect_failure` | 可复用现有失败码，避免新增枚举和旧版本回滚风险 |
| `toolLoopGuard` 只在普通 chat/goal、非计划且非完全访问 Run 装配；第 4 个相同批次触发 | 不应把语义无进展改造与本次文件可靠性修复捆绑 |
| `TaskSegmentFacts.Advanced` 把新成功操作、工作项状态变化视为进展，不比较文件哈希 | 不能直接复用于“语义无进展”判定 |
| `MaxSegments=1000` 与 `defaultMaxIterations=1000` 由共享 `runIterationGuard` 约束 | 有效模型生成上限不是相乘；本轮无需重构配置来源 |

## 3. 最小目标设计

### 3.1 单一事实来源

- 文件系统实际结果由提交组件返回。
- 任务操作结果由现有 `OperationJournal` 持久化。
- Run 终态由现有 `SaveFinalization` / `Finish` 持久化。
- `WriteHistory` 只保存本轮文件基线与 diff，不承担任务操作状态。

禁止把上述四种状态复制成新的持久化枚举。

### 3.2 内存提交结果

提交组件只返回三态结果：

```go
type fileCommitOutcome uint8

const (
    fileCommitNotCommitted fileCommitOutcome = iota
    fileCommitCommitted
    fileCommitUnknown
)
```

该结果不落库、不进入事件、不构成新的恢复状态机。调用方据此释放预留、报告操作结果或返回既有 `ErrOperationOutcome`。

### 3.3 已有文件覆盖与 `oldText` 局部替换

适用于普通工作区和已授权完全访问中的**主工作区已有普通文件**。完全访问的宿主外部路径不进入任务快照、撤销或跨调用冲突历史，但每次写入前仍计算版本并在直接写前复核，安全文本文件支持 `oldText`。完全访问下主工作区相对路径仍须写入操作回执，用于冲突结算和交付证据；只有宿主绝对路径不持久化。

> 例外：`retryVersion != ""` 且目标已存在的冲突重试分支本轮不接入临时文件替换。该分支当前用同一个打开句柄完成身份/哈希校验和写入；改为 `Rename` 会退化为“检查后替换”，扩大外部修改竞争窗口。本轮保留原路径，并明确记录其既有半文件残余风险，待单独的句柄级或可证明 no-replace 提交设计完成后再改造。

1. **预检**
   - 沿用现有路径、工作区、授权、目录身份和版本校验。
   - 完成 `oldText` 唯一匹配与最终内容计算。
   - 如启用历史记录，创建写入预留。
   - 验证目标可写且父目录满足替换前提；失败时目标未变化。
2. **暂存**
   - 在目标同目录创建独占临时文件，使用应用保留前缀，例如 `.walle-write-<random>.tmp`。
   - 以 `0600` 创建，写入完整内容，检查短写，执行 `Sync`，检查 `Close`。
   - 已有文件尽量恢复原权限位，包括 Unix setuid/setgid/sticky；不承诺保留 POSIX owner、ACL、xattr、Windows ACL/压缩/加密属性。
   - 大文件、二进制、`.env/.pem/.key` 等无法载入正文快照的已有目标，使用流式 SHA-256 指纹并在直接写前复核；不得退化为无版本保护的 `O_TRUNC`。
   - 暂存失败时删除临时文件、调用预留 `Abort`，返回 `ErrToolNotStarted`。
3. **提交**
   - 再次核对目标身份与版本，缩小外部修改竞争窗口。
   - 只有在提交开始前才上报 `unknown`。
   - 使用已验证根内的 `os.Root.Rename` 替换目标。
   - 替换 API 成功：视为已提交。
   - 替换 API 失败：仅在能证明目标仍为旧身份/旧哈希且临时文件仍存在时视为未提交；此时删除临时文件、调用预留 `Abort`、上报 `not_started` 并返回 `ErrToolNotStarted`，否则视为未知。
4. **回执**
   - 已提交时调用预留 `Commit`，上报成功，再保存 `RunFile`。
   - `RunFile` 保存失败返回既有 `ErrOperationEvidence`，不撤销文件、不自动重试。
   - 操作结果 `FinishOperation` 失败沿用既有 `ErrOperationOutcome`。

临时文件清理规则：

- 成功、明确未提交和可证明未提交的失败路径均删除本次临时文件。
- 结果未知时不按名称盲目删除，避免误删其他进程新建的文件。
- 进程崩溃可能留下临时文件；本轮不启动自动回收，不把残留文件推断为目标成功或失败。

### 3.4 新文件创建

保持现有语义，不接入临时文件替换：

- 普通新建和冲突重试的新文件均使用 `O_EXCL`，避免并发创建时后写者截断先写者内容。
- `OpenFile` 成功后立即上报 `unknown`，再检查写入字节数、`Sync` 和 `Close`；打开失败且可证明未创建时保持 `not_started`。
- 写入失败按实际结果记录；崩溃可能留下部分新文件，作为已知残余风险记录。
- 不引入 `renameat2`、`Root.Link` 或平台 no-replace 适配。

若产品要求“新文件崩溃时只能不存在或完整存在”，应作为独立项目设计，不与本次覆盖写修复捆绑。

### 3.5 追加模式

保持 `O_APPEND`：

- `OpenFile` 成功后立即上报 `unknown`，再执行写入。
- 检查短写、`Sync` 和 `Close`。
- 成功追加必须取得结果文件 SHA-256；无法计算回执哈希时按证据失败停止，不提交空 hash 的交付证据。
- 部分追加、同步失败或关闭失败按未知/部分效果处理，禁止模型原样重放。
- 不读取全文后替换，避免丢失外部追加。

### 3.6 取消与完全访问撤权

- 替换前取消：删除临时文件、`Abort` 预留、记录未启动；返回同时包含 `ErrToolNotStarted` 与 `context.Canceled/DeadlineExceeded` 的错误，既有取消边界继续生效。
- 替换后取消：先提交预留并尽力保存回执，再返回取消；不得推定文件已撤销。
- 完全访问撤回导致句柄关闭时，先重新核对授权/范围；权限失效返回既有 `ErrOperationScope`，不得降级为普通可重试 I/O 失败。
- 写入路径的最终 `Close` 必须检查错误；读取路径可继续沿用现有忽略策略。

## 4. `WriteHistory` 预留生命周期

### 4.1 最小接口

```go
type WriteReservation struct {
    // 内部保存路径代次、首次基线、快照预算和提交闭包。
}

func (r *WriteReservation) Commit() FilePatch
func (r *WriteReservation) Abort()
```

约束：

- `Commit` 与 `Abort` 幂等。
- `Abort` 只释放仍属于本预留的 `pending` 与快照预算；已提交时不做任何事。
- 预留保存代次或所有者标识，过期 `Abort` 不得删除后续调用新建的同路径预留。
- 不增加 `MarkUnknown`。结果未知时调用方直接不调用 `Abort`，预留保持 pending；由于未知结果会停止 Run，同一 Run 不会继续自动重放。
- 不返回新的运行时错误，避免 `Abort` 失败制造第二条致命路径；状态破坏由测试和断言捕获。
- 已有成功基线的后续失败不得清除历史；只有首次预留可以释放预算。

### 4.2 调用顺序

```text
可证明未执行：Abort -> ReportToolNotStarted -> 返回 ErrToolNotStarted
提交成功：    Commit -> ReportToolEffect(Succeeded) -> 保存 RunFile
结果未知：    不 Abort -> ReportToolEffect(Unknown) -> 返回 ErrOperationOutcome
```

禁止在 `defer` 中无条件 `Abort`。`defer` 只能清理临时文件，不能推断目标是否已替换。

## 5. 工具错误边界

### 5.1 新增内部哨兵

在 `internal/tools/task_effect.go` 增加：

```go
var ErrToolNotStarted = errors.New("工具调用未启动")
```

用途：

- 表示工具已通过准入，但有可信回执证明目标副作用尚未开始。
- 保留底层错误链：`fmt.Errorf("%w: %w", ErrToolNotStarted, cause)`。
- `invokeRecordedEffect` 将 `ErrToolNotStarted` 纳入 `notStarted` 的允许错误类型。
- `fatalToolError` 不包含该哨兵，`GuardedTool` 将其转换为模型可见结果，Run 继续。
- 不复用 `ErrToolRejected`：后者带有写前拒绝、纠正关联和接受失败的结算语义，不适合普通暂存 I/O 失败。

### 5.2 失败矩阵

| 失败位置 | 目标状态 | 预留 | 操作结果 | 返回边界 | Run 行为 |
| --- | --- | --- | --- | --- | --- |
| 参数、`oldText`、路径拒绝 | 未变化 | 无或已释放 | `failed + not_started` | `ErrToolRejected` | 模型可修正，沿用现有拒绝结算 |
| 快照/证据准备失败 | 未变化 | 已释放 | 未启动 | `ErrOperationEvidence` | 既有证据故障边界，停止 |
| 临时文件创建、写入、`Sync`、`Close` | 未变化 | `Abort` | `failed + not_started` | `ErrToolNotStarted` | 模型可见，继续 |
| 提交前版本/身份冲突 | 未变化 | `Abort` | `failed + not_started + conflict` | `ErrToolRejected + ErrWriteConflict` | 返回模型；读回后安全局部重放，否则跳过并统一汇总 |
| 替换失败且可证明未替换 | 未变化 | `Abort` | `failed + not_started` | `ErrToolNotStarted` | 模型可见，继续 |
| 替换结果无法判定 | 可能已变化 | 保持 pending | `unknown` | `ErrOperationOutcome` | 停止，禁止自动重放 |
| 替换成功、`RunFile` 保存失败 | 已变化 | `Commit` | 操作成功，证据失败 | `ErrOperationEvidence` | 停止，不回滚 |
| 操作结果保存失败 | 已变化或未知 | 已提交则 `Commit` | 未知/待同步 | `ErrOperationOutcome` | 停止，沿用终态恢复 |
| 追加短写或同步失败 | 可能部分追加 | 不推定未执行 | `unknown` | `ErrOperationOutcome` 或现有部分效果边界 | 停止并核验 |
| 替换前取消 | 未变化 | `Abort` | `failed + not_started` | `ErrToolNotStarted + context` 错误 | 取消收尾 |
| 替换后取消 | 已变化 | `Commit` | 按实际回执 | `context` 错误 | 取消收尾，不撤销文件 |
| 完全访问撤回/范围失效 | 未变化或已变化 | 按实际结果 | 按实际结果 | `ErrOperationScope` / 取消错误 | 既有权限边界 |

### 5.3 `unknown` 上报时机

`file_write` 不得在函数入口或暂存开始前上报 `unknown`：

- 已有文件暂存期间：保持 `not_started`。
- 普通覆盖调用 `Rename` 前：上报 `unknown`。
- `retryVersion` 已存在目标：在同句柄身份/哈希复核完成后、`Truncate(0)` 前上报 `unknown`；打开和复核失败保持 `not_started`。
- 追加或新文件：`OpenFile` 成功时可能已经创建文件或取得追加入口，随后立即上报 `unknown`，再执行写入；打开失败且可证明未创建时保持 `not_started`。
- 成功替换后：立即上报 `succeeded`，再保存 `RunFile`。

## 6. 进度错误分类：复用现有失败码

本节分类只适用于仍须停止 Run 的必需进度失败，不表示所有进度写入失败都停止 Run。2026-12-21 起，可写阶段精确重复的文本、思考、批次，以及终态后精确重复的调用与终态尾部按幂等重放处理，不增加修订；实时正文/思考的非结构性存储失败、以及业务结果已知后的延迟调用展示失败按展示降级处理，不得改写业务结果或跳过 PostToolHook。批次准入、`BindCall`、运行前状态、身份/偏移/内容/长度冲突、操作证据、取消/撤权、未知效果、终态保存失败仍是致命边界。完整规则见[对话进度设计 §4.3](conversation-progress-design.md#43-重放展示降级与终态顺序)。

### 6.1 分类

| 错误 | 公开 `code` | 持久化 `failureCode` | `stopReason` | `Retryable` |
| --- | --- | --- | --- | --- |
| `ErrConversationProgress` | `conversation_progress` | `operation_evidence` | `temporary_failure` | `false` |
| `ErrProgressCallUnavailable` | `progress_call_unavailable` | `tool_batch_failed` | `temporary_failure` | `false` |

要求：

- 分类先于通用 `errToolBatchFailed`，并覆盖 `fmt.Errorf("%w")`、`errors.Join` 包装。
- `engine.fail` 必须先完成通用的 `failureCode` 覆盖，再在最后的错误哨兵分支中派生两种进度错误的公开 `code`、提示和 `Retryable=false`；否则 `ErrProgressCallUnavailable` 会被 `RunFailureToolBatchFailed` 的通用分支覆盖成 `tool_batch_error`。
- 写冲突、范围失效、未知效果等领域停因保持更高优先级。
- `engine.fail` 的公开码、提示、`Retryable` 和持久化码从同一分类结果派生。
- `run_logging.go` 增加两种 `cause_kind`，避免终态日志仍显示 `unknown`。
- 不新增 `RunFailureConversationProgress` 常量，不修改恢复枚举，不增加前端持久化失败码分支。

### 6.2 恢复与兼容

- `ProjectRecovery` 已把上述两个现有码归为 `inspect_failure`，只提供查看诊断和适用的补充入口，不自动继续。
- Run 错误事件使用具体公开提示；任务卡沿用现有“操作证据/工具批次失败”文案。若产品要求任务卡也显示进度专用文案，应作为独立 UX 改动，不在本可靠性修复中扩展状态枚举。
- 旧版本已经认识这两个持久化码，因此回滚不会把进度故障误判为默认 `continue_work`。

### 6.3 终态持久化

- 复用现有 `SaveFinalization` / `Finish` / `RetryTaskFinalization`，不增加新的重试队列。
- 终态正文尾部先通过 `ProgressTail` 写入 finalization 意图，再由 `Finish` 在 Run、消息、任务、进度、检查点与用量的同一事务内提交；不得在意图存在前单独封闭正文。
- 相同意图和尾部精确重放；尾部变化视为意图冲突。旧空尾部意图保持兼容，不猜测补写。终态调用分类保留可信回执的 `not_started`，不会因展示更新丢失改写成普通失败。
- 验收必须区分：
  - 实时展示失败但必需的批次、段或终态边界仍可保存：完成 Run，只记录降级诊断，不伪造展示成功状态。
  - 必需进度写入失败、终态仍可保存：持久化上述分类与 `inspect_failure`。
  - 数据库整体不可用：沿用 `terminal_persistence` 或启动恢复，不承诺一定能保存 `run_finalizations` 意图。
- 所有终态重试只同步已保存结果，不得再次调用模型、工具或 Hook。

## 7. 无进展与迭代预算：本轮不改行为

### 7.1 暂缓语义无进展

不在本轮新增“连续无硬进展批次”守卫，原因：

- `TaskSegmentFacts` 不包含文件哈希，无法证明真实交付推进。
- 新成功操作、工作项状态变化可能是假进展，也可能遗漏外部系统推进。
- 全局四批次阈值可能误停正常读取、构建、测试、等待审批和分阶段交付。
- 当前 `toolLoopGuard` 的装配范围本身不包括完全访问和计划模式，扩大覆盖会改变更多 Run 的行为。

本轮只保留现有完全相同批次守卫、同键三次失败熔断和共享迭代上限。

### 7.2 后续独立课题

若未来继续研究，应先做离线/shadow 统计，不产生用户可见停止：

1. 采集批次序号、工具名、受控操作 ID、文件哈希变化、任务状态变化和验证状态变化。
2. 证明能覆盖参数变化但无进展，且不误停读取、构建和长阶段任务。
3. 再决定是否采用“同目标 + 同结果类别”的窄规则，而不是全局硬进展窗口。
4. 规则阈值、装配范围与文档口径必须同步修订。

### 7.3 阈值与配置

- `MaxSegments=1000` 与 `defaultMaxIterations=1000` 本轮保持不变。
- 代码第 4 个相同批次触发、同键三次熔断，以及文档“三个完整批次”的差异，作为独立规则/文档一致性事项处理，不在本方案中顺手调整。
- 不把两个 1000 描述为相乘，也不新增普通任务总时长/总 Token 预算。

## 8. 平台与库选型

### 8.1 标准库优先

覆盖写提交器只使用：

- `os.Root.OpenFile` / `os.Root.Lstat` / `os.Root.Stat`；
- `os.File.Write` / `Sync` / `Close`；
- `os.Root.Rename`。

不新增以下实现：

- `MoveFileExW`、`ReplaceFileW`、`SetFileInformationByHandle` 等自定义 Windows syscall；
- Linux `renameat2(RENAME_NOREPLACE)`；
- `os.Root.Link` no-replace 变通；
- 新的文件锁协议。

`os.Root.Rename` 保持根约束，避免路径字符串拼接带来的 TOCTOU。Windows 不承诺严格原子；是否满足“完整暂存、失败不截断”必须由原生验收决定。

### 8.2 库结论

| 方案 | 结论 |
| --- | --- |
| Go 标准库 | 首选；已覆盖根约束、暂存、同步和替换 |
| `renameio` | 仅 Unix 候选；不解决 Windows，且不能替代快照/回执协议，本轮不引入 |
| `afero` | 只增加抽象层，不解决原子性，本轮不引入 |
| diff/patch 库 | 会改变 `oldText` 契约，本轮不引入 |
| `lockedfile` | 不阻止普通编辑器修改，不提供原子写，本轮不引入 |

### 8.3 平台策略与限制

| 场景 | 策略 |
| --- | --- |
| Unix 已有普通文件覆盖 | 临时文件 + `Sync/Close` + 同目录 `Root.Rename` |
| Windows 已有普通文件覆盖 | 同一标准库流程；不宣称严格原子，必须原生验收“不出现半文件” |
| 网络共享、NFS、ReFS | 以实测为准，不因使用 `Rename` 宣称原子或断电安全 |
| 新文件 | 保持直接创建语义，不承诺崩溃原子性 |
| 追加 | 保持 `O_APPEND`，部分效果按未知处理 |
| 只读文件、ACL、父目录不可写、文件占用 | 写前或提交阶段明确失败；不得借替换绕过原文件保护 |
| 硬链接 | 临时文件替换会改变 inode 语义；发布前必须决定默认拒绝或明确接受，不能静默改变 |
| 符号链接、Junction、特殊文件 | 维持现有拒绝和目录身份校验，不扩大可写范围 |
| 临时文件可见性 | 暂存期可能被扫描器或 Git 看到；本轮不增加全局排除规则，成功/失败路径必须清理 |
| 崩溃残留 | 保留，不自动推断归属；不新增启动清理任务 |
| 目录 fsync | 本轮不实现；不承诺断电后 rename 必然持久化 |

## 9. 实施拆分

### Phase 0：特征测试与基线

- 为 pending 泄漏、过早 `unknown`、`notStarted` 门控和进度错误分类补特征测试。
- 记录当前 Windows 写入延迟、占用/只读/父目录权限行为。
- 本阶段不改变生产行为。

### Phase 1：预留与错误边界

1. 增加 `ErrToolNotStarted` 并纳入 `invokeRecordedEffect`。
2. `WriteHistory` 引入幂等 `Commit/Abort`。
3. `file_write` 将 `unknown` 上报推迟到实际提交开始前。
4. 写前失败释放预留并返回模型可见结果；暂存失败在 Phase 2 接入提交器后覆盖。
5. 进度错误复用现有失败码，统一公开提示、`Retryable=false` 和日志分类。
6. 本阶段可独立提交，不改变文件替换语义。

实施记录：

- 已增加 `ErrToolNotStarted`，仅纳入可信未启动回执，不进入致命错误集合。
- `WriteHistory.CaptureWrite/CaptureManagedEdit` 现返回 `*WriteReservation`，`Commit/Abort` 幂等；过期 `Abort` 不会释放后续预留。
- `file_write` 在目录创建、打开、冲突重试句柄复核失败时释放预留并返回 `ErrToolNotStarted`；`unknown` 只在打开可能创建/截断目标、或重试句柄复核即将截断前上报。
- `ErrConversationProgress` 持久化为 `operation_evidence`，`ErrProgressCallUnavailable` 持久化为 `tool_batch_failed`；公开码、`Retryable=false` 与日志 `cause_kind` 已对齐。
- 回归测试覆盖：打开失败未启动、失败后同路径修正重试、预留幂等与过期释放、进度错误包装分类、进度错误诊断分类。
- 本阶段未引入数据库迁移、第三方依赖、StreamEvent 字段、平台 syscall、运行时配置或原子替换组件。

### Phase 2：已有文件覆盖提交

1. 增加小型提交组件与测试注入接口。
2. 接入普通覆盖和 `oldText` 局部替换；`retryVersion` 已存在目标分支按 §3.3 保留原路径。
3. 完成版本复核、权限位保留、临时文件清理和结果三态判定。
4. 通过 Unix 故障注入与 Windows 原生验收后才合并启用。

### Phase 3：追加与完全访问收尾

1. 追加检查短写、`Sync/Close`，部分追加按未知处理。
2. 完全访问已有文件覆盖接入同一提交器，保持根约束和撤权边界。
3. 验证只读、ACL、文件占用、硬链接、符号链接和 Junction。

### Phase 4：文档与发布验收

- 同步相关设计文档的平台限制和残余风险。
- 记录 Windows 原生 EXE 的 Run ID、故障注入点和结果。
- 不把语义无进展、新文件原子发布或新失败码混入本阶段。

## 10. 预计改动文件

| 文件 | 预计改动 |
| --- | --- |
| `internal/gitdiff/history.go`、测试 | 预留对象、代次校验、幂等 `Commit/Abort` |
| `internal/tools/task_effect.go`、测试 | `ErrToolNotStarted` 与 `notStarted` 门控 |
| `internal/tools/builtin/file_write.go` | 推迟 `unknown`、接入提交器、准确失败回执 |
| 新增 `internal/tools/builtin/file_write_commit.go`、测试 | 临时文件、`Sync/Close`、`Root.Rename`、三态结果与故障注入 |
| `internal/tools/file_tool_path.go` | 写入最终 `Close` 错误检查；读取策略不变 |
| `internal/agent/conversation_task.go`、测试 | 进度错误复用现有失败码 |
| `internal/agent/engine.go` | 公开码、提示、`Retryable` 与持久化码一致 |
| `internal/agent/run_logging.go`、测试 | 进度错误 `cause_kind` |
| `docs/` | 同步设计决策、平台限制和验收记录 |

预期不需要修改 `internal/events/stream_event.go`、Wails Service 签名、生成绑定、数据库迁移或前端持久化失败码映射。

## 11. 验收方案

### 11.1 单元与组件测试

- 预留重复 `Commit`、重复 `Abort`、过期 `Abort`、未知后不释放。
- 首次写失败后修正重试成功，不被误判为写冲突。
- 已有成功基线的后续失败不清除历史。
- 暂存期间目标始终保持旧内容；暂存失败清理临时文件。
- 临时文件创建、短写、`Sync`、`Close`、`Rename` 各阶段故障注入。
- 替换明确失败且目标未变时返回 `ErrToolNotStarted`，操作记录 `failed + not_started`，Run 继续。
- 替换结果未知时返回 `ErrOperationOutcome`，操作记录 `unknown`，Run 停止且不重放。
- 替换成功、`RunFile` 保存失败时文件保持新内容，返回 `ErrOperationEvidence`，不回滚。
- 追加短写和部分追加不记录成功。
- `oldText`、CRLF/LF、混合换行、无末尾换行和多字节字符回归不变。
- 新文件 `O_EXCL` 重试语义与追加并发语义不退化。
- `ErrToolNotStarted` 包装底层 I/O 错误后仍保留错误链，且不成为致命错误。
- 进度错误被 `errToolBatchFailed` 和 `errors.Join` 包装后仍映射到现有失败码。

### 11.2 SQLite 与 Engine 集成

使用隔离 `WALLE_DATA_DIR`、临时工作区、真实 SQLite 和本地可控模型：

- 暂存失败 → 模型看到失败 → 修正参数 → 同路径成功 → 正常结算。
- 首次打开失败 → 预留释放 → 新 Attempt 成功。
- 晚期版本冲突 → 目标未变 → 返回模型；读回后安全局部重放，否则跳过并在终态统一汇总。
- 替换未知 → Run 停止 → 重启不重复写入。
- 替换成功 → `RunFile` 保存失败 → Run 明确失败，文件保持实际结果。
- 允许降级的实时正文/思考或延迟调用展示失败 → Run 继续，业务结果与 PostToolHook 不变；必需进度边界失败 → `failureCode=operation_evidence` → `inspect_failure` → 不再调用模型/工具。
- 数据库整体失败 → 沿用 `terminal_persistence`/启动恢复，不伪造成功。
- 关闭诊断轨迹后，已提交进度、操作结果和失败码仍可查询。

### 11.3 Windows 真机验收

| 场景 | 通过标准 |
| --- | --- |
| 文件被编辑器或进程占用 | 写前或替换阶段明确失败，目标不被截断 |
| 只读属性、ACL、父目录不可写 | 返回可判定错误，不因替换 API 绕过原文件保护 |
| 写入过程中强制结束进程 | 不出现半文件；记录 Windows 实际中间态，不宣称严格原子 |
| 替换后、回执前强制结束进程 | 重启识别实际结果，不自动重放 |
| 完全访问宿主文件 | 路径和授权边界不扩大，临时文件不泄漏宿主路径到日志 |
| 硬链接、符号链接、Junction | 按明确策略拒绝或保留原语义，不透明跟随 |
| 暂存失败后模型重试 | 同一路径可继续，不出现伪写冲突 |
| 允许降级的进度展示失败 | Run 正常完成，精确边界重试成功，业务结果与 PostToolHook 不变 |
| 必需进度持久化失败 | 公开码具体、持久码为现有保守分类、`Retryable=false`、恢复为 `inspect_failure` |

Windows 若无法满足“完整暂存、失败不截断、不出现半文件”，不得仅凭编译通过启用覆盖写改造；应保留平台限制并重新评审，而不是静默回退到新的半文件路径。

### 11.4 工程门槛

实施提交前至少执行：

```bash
gofmt -l main.go cmd internal
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
scripts/build.sh
```

当前基线因 CRLF 工作区文件可能使 `gofmt -l` 产生既有输出。实施前必须确认换行策略，不得把既有格式问题误记为本轮回归，也不得在本轮顺手重排整个仓库。

## 12. 发布与回滚

- 按 Phase 独立提交，先特征测试，再改行为。
- 不设置运行时开关，不新增后台恢复任务。
- 代码回滚不涉及数据库结构。
- 致命进度错误使用旧版本已认识的失败码，回滚后仍进入 `inspect_failure`；展示降级不新增持久化状态，回滚代码不改变已提交的业务结果。
- 文件已替换但回执失败时，回滚代码不能推定文件未变化；必须保留实际结果并停止自动重放。
- 若平台验收失败，缩小启用范围并明确提示，不以“编译通过”代替真机通过。
- 观察指标只从现有 `run_logs`、操作记录和诊断轨迹读取，不新增计数器、数据库字段或事件：暂存失败数、半文件事故数、pending 泄漏数、伪未知结果数、进度失败码准确性、写入 P95 延迟。

## 13. 发布前待决策

1. Windows 原生验收是否接受“不承诺严格原子，但必须不出现半文件”的口径。
2. 多硬链接文件默认拒绝覆盖，还是明确接受 inode 替换带来的语义变化；若默认拒绝，需要跨平台链接数检查，必须单独批准这项平台辅助代码，不能同时要求“零平台适配”。
3. POSIX owner/ACL/xattr 与 Windows ACL/压缩/加密属性允许丢失，还是必须保留；若必须保留，应作为独立平台项目。
4. 崩溃残留临时文件采用手动清理，还是后续设计带归属证明的回收机制。
5. 新文件崩溃原子发布是否单独立项；本轮不实现。

在上述决策确认前，实施默认值必须是：**不扩大权限、不自动重放、不回滚已提交文件、不新增自动停止规则、不为平台能力不足宣称原子性。**

第 1～4 项是相应覆盖写路径的启用门槛；未确认时不得启用依赖该行为的路径，不能以“待定”作为静默默认值。
