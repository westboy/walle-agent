# 外部格式化漂移与写冲突误阻断修复方案

> **状态** 已实施（2026-12-25）：代码、`.rule/` 契约、测试与文档已落盘工作区并通过自动化验证；**未 commit、未 push**（`.rule` 修订建议将来单独 `docs(rule)` 提交）。真机 GUI 验收（§10.3）与跨平台打包未执行（未跑 `scripts/build.sh`）。
> **编写日期** 2026-12-25（UTC+8）
> **审计基线** 编写时为 `main@1514b27`；实施开始基线为 `main@68d6786`（实施前原工作区未提交的托盘、编辑器、Mermaid 等线已被用户/并行会话提交为 `8b8346c`..`68d6786`，跟踪树初始干净，`go.sum` 干净）。
> **关联契约** `.rule/engineering-contract.md` §5.7（第 154–168 行）、§5.8（第 182 行）、§3.4、§5.1、§6.1、§11；`.rule/contract-index.md`。
> **适用范围** 普通会话任务（`chat`/`legacy`）中的 `file_write`、写冲突自动结算、`TaskComplete` 交付证据核验、写冲突终态核对卡文案。Goal、计划任务、`document_render` 目标准入、`retry_authorized` 单次消费与版本锁不放宽。
> **生效边界** 代码修复对重新编译启动后的二进制生效；历史账本不删行、不改写审计正文、不做 SQL 迁移。

---

## 1. 问题背景与实证

### 1.1 现象

用户在第三方登录 Java Maven 项目上实测：模型完成代码编写并运行测试后，构建工具（Spotless）格式化了部分 `.java` 文件。界面出现：

- 顶部任务状态徽标为橙色「待处理」，旁边同时显示「已完成 6/6 项」；
- 助手正文已经给出完整交付总结（测试 `0 failures / 0 errors`，并明确写明「任务完成提交工具被 Spotless 后的文件指纹校验拦截，但交付文件已逐一读取核验」）；
- 正文下方挂出写冲突决策卡：描述为「运行已继续；该文件本次写入未执行……」，列表逐条显示 `修改文件`、64 位完整 SHA-256 和「仅允许显式继续后重试原操作」，每条配「接受本次失败」「允许按此版本重试一次」按钮，卡片内没有「继续」按钮。

### 1.2 只读账本复核结果（非猜测）

对本机默认库 `walle.db` 使用 `mode=ro` 只读查询核对（全程未改库、未读文件正文/命令原文，下文只用短 ID 与哈希前缀）：

| 项目 | 实测数据 |
| --- | --- |
| 对应任务 | 短 ID `ce36760c`，截图第一张冲突卡目标文件名前缀 `appserviceimpl`、冲突哈希前缀 `7ba07fd5`，与账本逐字一致 |
| 主执行 Run | `run-c515`，本地 `17:23:04` 开始，`18:13:43` 结束，终态 `status=done`、`stop_reason=''`、`failure_code=''` |
| 早期冲突对照组 | `17:44:40–18:07:11` 共 9 条 `file_write` 冲突（`failed`、`not_started=1`、`conflict_version` 非空、`work_item_id` 非空、`key_version=2`）。随后每次都有同路径 `oldText` 成功写入，**9 条全部自动 `superseded=1`** |
| 事故冲突批次 | `18:11:54–18:12:39` 共 16 个文件各落 1 条 `failed + not_started + conflict_version` 行，`key_version=2`（均带 `oldText`），此时 6 个工作项已全部 `completed`，这些行 `work_item_id` **全部为空** |
| 自动结算结果 | 其中仅 3 个文件后来出现「结果与磁盘完全一致」的可信 no-op 成功（`10:12:05`、`10:12:11`、`10:12:40`），被按 `content_already_present` 结算；**其余 14 条真实局部修改诉求无法被任何真实写入自动结算** |
| 截图时刻（`18:17:47`） | Run `run-c515` 已结束 4 分钟，界面却显示「运行已继续」与「待处理」，挂 14 条冲突裁决项 |
| 截图后用户操作 | `18:28:44–18:29:00` 账本连续记录 14 次 `retry_authorized` 裁决（`evidence="用户确认允许重试"`，间隔约 0.8–1 秒），对应用户逐条点击「允许按此版本重试一次」 |
| 后续新 Run | `18:29:04` 启动 `run-5c0b`，核查时处于 `running`，尚未产生新的工具操作记录 |

### 1.3 为什么前 9 条能自愈、后 14 条必卡死

两组冲突的唯一系统性差别是「当时是否存在唯一一个 `in_progress` 工作项」。前 9 条产生时恰好有 1 个 `in_progress` 工作项，`soleInProgressItem` 把 `WorkItemID` 填成非空，于是 `BeginOperation` 放行 `key_version=2` 局部重放、`sameRebaseTarget` 也认可工作项相等；后 14 条产生在 6/6 工作项全部完成之后，`soleInProgressItem` 返回空，既触发 `BeginOperation` 拒绝局部重放，又不满足 `sameRebaseTarget` 的非空工作项条件，形成结构性死锁。

---

## 2. 根因清单（精确到代码位置）

当前系统把「写入安全」「diff 归因」「人工裁决」三件事分散在三处事实源不同、条件互相不一致的代码里：`BeginOperation` 看 SQLite 行，`gitdiff.WriteHistory` 看 Run 内存基线，`file_write` 看刚读的磁盘文本。由此产生以下断点。

### 2.1 断点 A：`BeginOperation` 在无进行中工作项时拒绝 `oldText` 局部重放，提示却让模型继续局部重放

- `internal/tools/builtin/file_write.go:26-31`：`fileWriteInput` 只有 `path/content/append/oldText`，**没有 `workItemId` 参数**。
- `internal/tools/task_effect.go:337-344`：`invokeRecordedEffect` 调 `BeginOperation` 时不传 `WorkItemID`，只能由仓储层 `soleInProgressItem` 推断。
- `internal/storage/task_operation_repo.go:305-312`：当目标已有未决冲突行且本次 `KeyVersion == 2`（`task_effect.go:260-264` 规定仅 `oldText != nil` 时为 2）时，若 `WorkItemID == ""` 直接 `return nil, ErrTaskWriteConflict`；`input.KeyVersion` 非 2 时还要求 `conflict.workItemID == input.WorkItemID`（`:316`），否则同样 `ErrTaskWriteConflict`。
- `internal/tools/task_effect.go:376-378`：把该拒绝包装成非致命文本返回模型，文本却是「请先读取当前版本；若可局部修改，使用 oldText 提交新的局部替换，成功回执会自动结算原冲突」。
- 结果：模型按指引反复重读、`oldText` 重放，每次都在 `BeginOperation` 事务内被拒（不插新行、不执行工具），持续消耗轮次与 token，最后放弃并输出总结。

### 2.2 断点 B：`sameRebaseTarget` 把自动结算绑死在非空且相等的工作项上

- `internal/workitem/operation_settlement.go` `sameRebaseTarget` 要求 `rejected.WorkItemID == replacement.WorkItemID` 且 `(rejected.WorkItemID == "" && !replacementNoOp)` 时拒绝。
- 后果：即使局部写入执行成功（例如后来有工作项进入 `in_progress`，或工作项归属发生变化），只要原冲突行 `work_item_id == ""`，**非 no-op 的真实修改永远不能把这条冲突标记为 `superseded`**；只有「内容恰好没变」的 no-op 能结算（实证中 3 条因此消失）。
- 源码注释自称「only accepts a managed edit that proved a unique oldText match against the current file」，实现却额外卡了 `workItemID`，注释与代码背离。

### 2.3 断点 C：`gitdiff.captureWrite` 用整文件哈希漂移拦截最安全的局部替换，首次碰撞必产冲突

- `internal/gitdiff/history.go:156-166`：只要本 Run 写过该路径（`previous != nil`），后续磁盘内容哈希 `sha256(before) != previous.last`（Spotless 改格式、换行或 import 排序都会触发），**无条件返回 `ErrWriteConflict`**，不看 `oldText` 是否能在当前磁盘文本上唯一匹配。
- `file_write` 在调用 `replaceUniqueText`（`file_write.go:202`）之后才调 `CaptureManagedEdit`（`file_write.go:270`）：局部替换的内容前提（当前文本唯一匹配 + 后续打开句柄哈希核对）本来已经成立，却被 Run 内归因基线拦截。
- `BeginOperation` 又只在「已经存在冲突行」（`len(conflicts) > 0`）时才给局部重放豁免标记（`task_operation_repo.go:305, 320`）。因此每个被 Spotless 改过的文件，**第一次**重写必然落一条 `failed + conflict_version` 行——14 个文件必然产 14 条冲突卡数据。

### 2.4 断点 D：`TaskComplete`「叫模型去读，读完仍拿旧回执哈希比」，终态复核同样不读 pinned 值

- `internal/agent/task_completion.go:24-27`：`ObserveTaskFileRead` 把本 Run `file_read` 看到的哈希存入 `reads`。
- `task_completion.go:104-118`（`captureDelivery`）：只有 `op.EvidenceStale || expected == ""` 才使用 `reads`；`!op.EvidenceStale` 的普通成功写入**强制**用写入时刻的 `receipt.SHA256`（H0）比对当前磁盘（H1）。
- `EvidenceStale`（`evidence_stale=1`）唯一写入点是 Run 启动对账 `internal/storage/task_workspace_reconciliation_repo.go:102`；**同一 Run 内写完再跑 Spotless 不会置位**。
- 存储层 `internal/storage/task_completion_repo.go:218`（`validateCompletionFiles`）在非 `EvidenceStale` 时同样强制 `receipt.SHA256 == proof.SHA256`。
- **连带隐患（本次一并修）**：`task_completion.go:131-143` `finalCompletionCheck` 虽然把 `candidate.Files` 的 `SHA256` 放进 `pinned` 传给 `captureDelivery`，但 `captureDelivery` 在非 `EvidenceStale` 分支**根本不读传入 map 里的 pinned 值**，而是重新取 `receipt.SHA256`（H0）比对磁盘（H1）。因此如果只放宽 `TaskComplete` 入口而不改这里，即使 `TaskComplete` 成功写入候选，Run 终态复核也会把 `check.Invalid` 置为 `true`，拒绝确认完成。
- 此外还有 `operation_review.go:50-56` 的 `hasWriteConflict` 完成 `Blocker`：只要存在未结算冲突行就阻塞 `TaskComplete`（该阻塞本身合理，见 §4 非目标）。

### 2.5 契约自相矛盾：§5.7 第 155 行禁掉第 158 行承诺的能力

- `.rule/engineering-contract.md:158` 承诺：「模型可读取当前版本后进行安全的局部重放……未自动解决的冲突在终态统一投影为核对入口，不逐个要求用户中断裁决。」
- `.rule/engineering-contract.md:155` 却规定：自动替代必须核对非空工作项，「唯一例外是无工作项的写冲突，仅允许以‘当前文件 SHA-256 与目标写入完全一致’的可信 no-op 成功结算，不得据此执行实际覆盖」。
- 第 155 行把无工作项写冲突的真实局部重放明文禁掉，使第 158 行的承诺无法实现。155 行「禁止以双方 `work_item_id` 均为空做空值相等匹配推定归属」的本意是防止跨工作项张冠李戴，但被扩大应用到了「同一目标路径上的内容冲突重放」。

### 2.6 前端展示与文案放大用户困惑

- `frontend/src/composables/taskPresentation.ts:101`：`review_operations` 且 `reasonCode === 'write_conflict'` 时硬编码「运行已继续；该文件本次写入未执行。可让智能体读取当前版本并局部重放，或最后统一处理仍未解决的冲突。」由于 `ProjectRecoveryWithReview` 的 `active` 分支在写冲突分支**之前**返回（`internal/workitem/recovery.go`），走到 `review_operations` 时任务当前必然没有正在运行的自动段，「运行已继续」**恒为假**，且单数「该文件」与多条目列表不匹配。
- `taskPresentation.ts:39-46` 与 `TaskStatusBadge.vue`：`review_operations` 统一显示黄色「待处理」，与「已完成 6/6 项」及上方交付总结并列，用户无法理解还差什么。
- `frontend/src/components/TaskDecisionCard.vue:26`：`review_operations` 隐藏顶部动作区；`taskPresentation.ts:195-196` 对该情境只保留 `review`，而模板不渲染 `review` 按钮，导致卡片顶部没有「继续」入口。
- `TaskDecisionCard.vue:116-120` `conflictLabel` 直接拼接 64 位十六进制 SHA-256，并写「仅允许显式继续后重试原操作」——正文提到不存在的「继续」按钮，普通用户也无法理解哈希。
- `TaskDecisionCard.vue:65` 按钮文案「允许按此版本重试一次」让用户以为只是「把刚才的写入再跑一次」，但 `file_write` 的 `operationKey` 把 `oldText` 和 `content` 原文纳入哈希（`task_effect.go:583-605`），授权绑定要求 `operation_key` 匹配（`task_operation_repo.go:233, 302`），对 `oldText` 冲突实际要求一字不差重放旧参数；同时该按钮藏在长列表里需逐条点击。前端这两处文案虽然要改，但在本方案 P0 生效后，用户只会看到真正无法自动消解的残留项（很少见）。

---

## 3. 设计原则与核心取舍

一句话原则：**能不能写只看当前磁盘内容自洽（局部替换唯一匹配 + 写前版本复核）；外部格式化只改 diff 归因不改写入资格；冲突结算绑定目标文件路径而非工作项状态；交付核验承认写后真实读取过的当前版本。**

取舍说明：

1. **准入收敛到工具自证，不再让 `BeginOperation` 替 `file_write` 猜版本与重放方式。** 数据库里的冲突行不是文件字节的事实源；`BeginOperation` 保留幂等去重、在途 `pending` 拦截、`retry_authorized` 绑定消费与版本锁即可。
2. **局部替换（`oldText`）从机制上不再因基线漂移制造冲突记录。** 它能证明「在当前磁盘文本上唯一匹配并替换」，天然保留 Spotless 格式；`WriteHistory` 只需把归因标为 `rebased` / `excluded`，不把外部格式化算进本 Run 净 diff。
3. **全量覆盖/追加冲突仍拒绝并落冲突行；未解决冲突仍阻止 `TaskComplete`。** 不放宽契约第 161、168 行的完成阻塞规则和 `review_operations` 恢复投影优先级。理由：残留真冲突意味着「模型有一次想做的修改没落盘」，阻止静默完成是最后一道防丢改动的闸；本方案修好的是「假冲突不产、真冲突模型一次局部写入就能消掉」。
4. **不新增批量裁决后端接口、不改数据库 schema。** P0 落地后格式化场景不再产生批量卡片；保留既有单条裁决能力作为极端兜底即可，避免扩大改动面与迁移风险。

---

## 4. 安全不变量（必须全部保持）

1. 局部替换在写前必须完成 `replaceUniqueText(version.Text, oldText, content)` 唯一匹配；写前句柄哈希必须仍等于刚读取版本哈希，防「读后写前」并发变化。文件不可读、二进制、超大或类型不安全时仍拒绝，绝不退化为盲写。
2. 全量覆盖/追加遇到本 Run 基线外部漂移（`sha256(before) != previous.last`）仍返回 `ErrWriteConflict`，落 `failed + not_started + conflict_version` 审计行，**不写磁盘**。唯一例外：已有同路径冲突行且目标整文件内容与期望完全一致时，按可信 no-op `Succeeded` 结算，不执行覆盖。
3. 自动替代只接受被拒冲突之后的合格成功回执；禁止跨路径、跨 `scope`、跨工作区身份结算；`CommittedRevision` 停在成功回执修订。
4. `retry_authorized` 单次原子消费、`retryVersion` 写入前后双重版本锁、重启后未消费授权退回 `failed` 的规则（契约第 167 行）完全不变。
5. `TaskComplete` 交付核验的放宽**仅限**「该路径最后一次成功写入之后，模型通过 `file_read` 实际观察到与当前磁盘一致的指纹」；未读、读的是写前版本、或读后又发生该路径成功写入，一律拒绝。终态复核仍以 pinned 哈希对当前磁盘再校验一次。
6. 所有已发生的 `failed` 操作行保留审计，仅通过既有 `superseded=1` 与 `conversation_task_operation_resolutions` 记录结算关系；不写数据迁移、不改写历史回执。
7. 日志、`EffectEvidence.Summary`、`Reason` 不新增文件正文、原始参数或完整宿主路径；前端默认不展示完整 SHA-256。

---

## 5. 详细修改设计（按模块）

### 5.1 `internal/gitdiff/history.go`：新增局部替换专用预留 `CaptureLocalEdit`

**目标**：局部替换（已在外部完成 `oldText` 唯一匹配并展开为全文 `content`）遇到本 Run 基线漂移时走 rebase 归因预留直接执行；非漂移时保持现有 `strict` 快照语义不变。

**改动点**：

1. 抽取私有构造函数 `newRebaseReservation(path, content string) *WriteReservation`，封装现有 `CaptureManagedRebase`（`history.go:137-151`）的闭包逻辑（`commit` 时写入 `&baseline{unavailable: "rebased", rebased: true, last: sha256(content), displayPath: displayPath}` 并返回 `FilePatch{State: "excluded"}`，`abort` 为空操作）。`CaptureManagedRebase` 改为直接 `return newRebaseReservation(path, content)`，保持其导出签名不变（`history_test.go:144` 继续可用）。
2. 未导出方法 `captureWrite` 增加参数 `localEdit bool`（或新增内部实现函数，保持 `CaptureWrite` 与 `CaptureManagedEdit` 既有签名不变）：
   - `CaptureWrite(...)` → `captureWrite(..., false, false)`
   - `CaptureManagedEdit(...)` → `captureWrite(..., true, false)`（既有 `history_managed_edit_test.go` 全部原样通过）
   - 新增导出方法：
     ```go
     // CaptureLocalEdit 用于已完成当前文本唯一匹配的局部替换：外部格式化导致的基线漂移只切换为
     // rebase 归因（不把外部改动算进本 Run diff），不阻止局部写入；在途写入或快照不可保存仍拒绝。
     func (h *WriteHistory) CaptureLocalEdit(path string, version FileVersion, content string, save func(string) (string, error)) (*WriteReservation, error)
     ```
3. `captureWrite` 在持有 `h.mu` 期间按以下顺序判定（`previous := h.files[normalizeWritePath(path)]`）：
   - `previous != nil && previous.unavailable == "pending"` → `return nil, ErrWriteConflict`（并发在途保护不变）。
   - `strict && previous != nil && previous.unavailable != "" && !previous.rebased`（例如基线因超限标 `too_large`）→ `return nil, ErrSnapshotLimit`（保持现有拒绝语义；上层转非阻塞写前拒绝，不产冲突卡）。该判断放在漂移分支**之前**，确保旧的基线限制测试语义不变。
   - `previous != nil && (previous.unavailable == "" || previous.rebased)` 且发生漂移（`version.Missing || version.Unavailable != "" || sha256.Sum256([]byte(before)) != previous.last`）：
     - 若 `localEdit` 为 `true`：`h.mu.Unlock()` 后 `return newRebaseReservation(displayPath, content), nil`（**不占 `pending`、不调用 `save`、不返回 `ErrWriteConflict`**；与既有 `ManagedRebase` 路径一致）。
     - 若 `localEdit` 为 `false`：`h.mu.Unlock()` 后 `return nil, ErrWriteConflict`（全量覆盖/追加保护不变）。
   - 其余路径走现有 `captureWrite` 后续 strict / non-strict 逻辑，一字不改。

**为什么 `receipt.SHA256` 依然准确**：rebase 预留返回 `FilePatch{State: "excluded"}`，`patch.AfterHash` 为空，`file_write.go:464-476` 已有兜底 `receipt.SHA256 = sha256(in.Content)`。这里的 `in.Content` 在 `file_write.go:213` 已被 `replaceUniqueText` 展开为**局部替换后的完整文件内容**，与实际写入磁盘字节完全一致。因此回执哈希、交付核验和后续基线比对均准确。

### 5.2 `internal/tools/builtin/file_write.go`：局部替换改走 `CaptureLocalEdit`，补写后观察回调

1. **预留选择处**（`file_write.go:265-272`）改为：
   ```go
   if tracked {
       switch {
       case in.OldText != nil:
           reservation, err = rc.Writes.CaptureLocalEdit(target.Relative, version, in.Content, saveOriginal)
       default:
           reservation, err = rc.Writes.CaptureWrite(target.Relative, version, in.Content, in.Append, saveOriginal)
       }
       // 既有 err 分支保持不动：ErrWriteConflict → rejectWriteConflict；ErrSnapshotLimit → rejectFileWrite(snapshot_limit)；其他 → file_snapshot
   ```
   删除 `case tools.ManagedRebase(ctx):` 分支。`retryVersion != ""` 的重试路径仍保留其后的句柄/版本哈希复核（`:290-302`、`:367-385`）与 `retryVersion` 二次核对；新 Run 中 `previous == nil` 时 `CaptureLocalEdit` 走正常 strict 路径，行为与旧授权重试一致。
2. **保留** `file_write.go:217-228` 的 `if tools.WriteConflict(ctx) && in.OldText == nil` 整段不变。它继续承接 `BeginOperation` 对「目标已有未决冲突行时的全量覆盖」发出的信号（no-op 直接成功 / 不同内容拒绝），保证既有的 no-op 自动结算测试原样通过。
3. `rejectWriteConflict`（`:92`）保持 `ReportWriteConflict` + `ErrToolRejected` 错误链不变。
4. **写后观察回调**：在非 no-op 的真实写入成功分支，`tools.ReportToolEffect(ctx, storage.TaskOperationSucceeded, receipt)`（`:480`）紧后追加：
   ```go
   if rc != nil && rc.ObserveTaskFileWrite != nil {
       rc.ObserveTaskFileWrite(target.Relative)
   }
   ```
   no-op 分支（`:226`）不调用：因为 `receipt.SHA256` 已与当前磁盘内容一致，交付核验直接按 `receipt.SHA256` 通过，不需要 bump 写序号。
5. **第二轮复审附带修复（非原子句柄复核拒绝清理预留，2026-12-25 经用户确认顺手修）**：非原子分支 `actualHash != expectedHash`（句柄复核不一致）原先直接返回 `ErrToolRejected`/`ErrWriteConflict`，既漏调 `reservation.Abort()`（首次写入时会在 `WriteHistory` 残留 `pending` 占位，令本 Run 后续该路径写入全被误判为冲突），又把已过期的 `expectedHash` 作为 `conflict_version` 上报。修复为先 `reservation.Abort()`，非宿主路径改走 `rejectWriteConflict(ctx, rejectionPath, gitdiff.ReadVersion(target.Root, target.Relative))`（重读当前盘面版本，与其他冲突拒绝点一致），宿主路径保持原返回。回归测试 `TestFileWriteDirectVersionConflictReleasesPendingReservation`（已做去掉 `Abort()` 必失败的负面对照验证，且未改动白名单文件数）。

### 5.3 `internal/storage/task_operation_repo.go`：`BeginOperation` 局部重放放行与工作项解绑

**精确替换位置**：`else if input.RetryOf == "" && len(conflicts) > 0` 分支（当前 `:305-323`）。

替换为：

```go
} else if input.RetryOf == "" && len(conflicts) > 0 {
    // file_write 的 oldText 局部替换由工具基于当前磁盘文本唯一匹配与句柄复核自证安全，
    // 不再因工作项为空或归属变化在登记层拒绝普通 failed 冲突的局部重放；同路径全量覆盖仅设置标记交工具证明 no-op 或拒绝。
    // 但已被用户授权为 retry_authorized 的未消费授权不得被改参绕过（必须按原键绑定消费，见契约 167）；
    // 非 file_write 或缺少安全相对路径的目标无法自证局部重放，同样保持领域准入拒绝。
    if input.ToolName != "file_write" || input.TargetPath == "" {
        return nil, ErrTaskWriteConflict
    }
    hasPathConflict := false
    for _, conflict := range conflicts {
        if conflict.path != input.TargetPath {
            continue
        }
        if conflict.status != string(TaskOperationFailed) {
            return nil, ErrTaskWriteConflict
        }
        hasPathConflict = true
    }
    if hasPathConflict {
        writeConflict = input.KeyVersion != 2
    }
}
```

> 实施核实补充（测试驱动修正）：分支 2 初版仅对 `KeyVersion != 2` 设置 `writeConflict`，在 `TestConflictAuthorizationHasSingleConsumer` 中暴露了一个真安全绕过——当目标已有**未消费 `retry_authorized`** 行时，模型改用新 `operation_key`（`RetryOf == ""`）发起全量写入会插入新行绕过授权绑定。已补充 `conflict.status != failed`（即未消费 `retry_authorized`）返回 `ErrTaskWriteConflict` 的拒绝条件（该哨兵包装 `ErrTaskNeedsReview`，与原测试 `errors.Is(err, ErrTaskNeedsReview)` 断言一致），且 `sameRebaseTarget` 要求 `rejected.Status == failed`，自动结算同样不会把 `retry_authorized` 行误置 `superseded`。对应非 `document_render` 的 `ErrTaskWriteConflict` 提示文本也收敛为对「存在待消费授权或路径未核验」均准确的表述，不再无条件下指令让模型改提 `oldText`。

**边界等价性核对**：

- `input.ToolName != "file_write"` 进入该分支时仍返回 `ErrTaskWriteConflict`，与旧行为完全一致。
- `file_write` 但 `input.TargetPath == ""`（完全访问下无法解析安全相对路径）：旧代码在该循环里必然因 `conflict.path == "" || conflict.path != input.TargetPath` 返回 `ErrTaskWriteConflict`；新代码显式返回，**行为 100% 等价**。
- 随后的 `else if input.TargetPath == ""` 分支（`:334-343`，含 `conflictTargetPaths` 的 `document_render` 目标核对）**完全不动**。由于新分支 2 对非 `file_write` 已返回、对 `TargetPath == ""` 的 `file_write` 已返回，`document_render` 原有准入路径与 `document_render_operation_test.go` 断言完全不受影响。
- `input.RetryOf != "" && !input.ReviewRequired` 分支（`:277-304`，含 `keyMatches`、`retryVersion`、`writeConflictRetry`、`ErrTaskRetryInvalid` 校验）与 `:229-241` 自动绑定 `retry_authorized` 逻辑**完全不动**。
- `priorID`/`retryRejected`/`soleInProgressItem` 通用填充段（`:355-400`）不动：新插入行仍在 `:395` 按需填充 `soleInProgressItem` 作为审计归属，但不再影响能否重放或能否结算。

**结构体清理**：

- `TaskOperation`（`:57-72`）删除纯内存字段 `AutomaticRebase`（`:66`）；保留 `WriteConflict`（`:67`）。
- `BeginOperation` 删除局部变量 `automaticRebase := false`（`:245`）及构造 `TaskOperation` 处的 `AutomaticRebase: automaticRebase`（`:449`），删除 `writeConflict := false` 上方多余变量声明（按实际保留 `writeConflict`）。
- 已核对 `taskOperationColumns`（`:137`）与 `INSERT INTO conversation_task_operations`（`:452`）均不含 `automatic_rebase` 列：**该字段纯内存态，删除无需数据库迁移**。

### 5.4 `internal/tools/task_effect.go` 与 `internal/tools/guard.go`：清理无用上下文标记与提示对齐

**`task_effect.go`**：

1. 删除 `type managedRebaseKey struct{}`（`:154`）；`detachedToolScopeContext.Value`（`:162`）的 key 列表移除 `managedRebaseKey`，保留 `effectReceiptKey, writeConflictKey, ...`。
2. 删除导出函数 `ManagedRebase`（`:178-183`）。**保留** `WriteConflict` 与 `writeConflictKey`，并把 `WriteConflict` 上方英文注释改为符合 §3.4 的中文「为什么」注释，例如：
   `// WriteConflict 标记本次全量写入是在目标已有未决冲突的前提下被准入，工具必须证明内容一致（no-op）或在写前拒绝，不得直接覆盖。`
3. `invokeRecordedEffect` 中删除 `if operation.AutomaticRebase { callCtx = context.WithValue(callCtx, managedRebaseKey{}, true) }`（`:401-403`）；保留 `if operation.WriteConflict { ... }`（`:404-406`）。
4. 提示文本对齐：
   - `ErrTaskWriteConflict` 非 `document_render` 分支（`:378`）现在服务「无安全相对路径的 `file_write` / 同目标存在未消费 `retry_authorized` 非局部放行场景 / 同键特殊冲突兜底」，实施收敛为对上述情况均准确且不误导重试的指引：
     `"[工具调用已拒绝] 目标文件存在未解决的写冲突（可能已有待用户授权消费的重试项，或目标路径版本未核验），本次写入未执行且未修改目标。请查看任务中的写冲突项：若已有用户授权的重试，须按授权的原操作发起以消费授权；否则先读取目标文件核对当前内容，或跳过该目标继续其他不受影响的工作。"`
     （同步检查 `internal/tools/task_effect_test.go:545` 的断言 `want: "目标文件在本轮写入后已变化"`，将其 `want` 更新为新文本共同子串 `"目标文件存在未解决的写冲突"`。）
   - 工具内 `gitdiff.ErrWriteConflict` 分支（`:484`）保留「读取后用 oldText 局部重放可自动结算」语义（修改后该承诺已真实成立），措辞收敛为：
     `fmt.Sprintf("[工具调用已拒绝] %s: %v。本次写入未启动，未修改目标。请读取当前版本后用 oldText 提交局部修改（将基于当前文本唯一匹配执行并保留外部改动，成功后自动结算同路径冲突）。不要用旧内容全量覆盖或追加；确需全量覆盖须用户明确授权，或跳过该文件并在最终说明中列出。", entry.Name, callErr)`

**`guard.go`**：

- `RunContext` 在 `ObserveTaskFileRead func(string, []byte)`（`:62`）下方新增字段（中文注释写为什么）：
  ```go
  // ObserveTaskFileWrite 记录本 Run 一次真实文件写入完成的路径，用于给写后读取核验提供单调写序号；
  // 只保存在 Run 内存，不落库，不参与工具准入判定。
  ObserveTaskFileWrite func(string)
  ```

### 5.5 `internal/workitem/operation_settlement.go`：`sameRebaseTarget` 按目标文件结算

替换 `sameRebaseTarget` 为（保留函数签名与 `firstQualifiedRebaseSuccess` 不变）：

```go
// sameRebaseTarget 只接受对已漂移目标完成唯一 oldText 局部替换的成功回执（或内容已一致的可信 no-op）。
// 写冲突重放证明的是同一文件目标的当前内容缺口已被处理，因此按同任务、同规范化目标路径与同 scope 配对，
// 不要求 work_item_id 非空或相等，避免跨工作项或工作项完成后无法结算；仍禁止全量覆盖和追加清除冲突。
func sameRebaseTarget(rejected, replacement storage.TaskOperation) bool {
	replacementNoOp := operationEvidenceNoOp(replacement)
	if rejected.ToolName != "file_write" || replacement.ToolName != "file_write" ||
		rejected.Status != storage.TaskOperationFailed || !rejected.NotStarted || rejected.AcceptedFailure || rejected.Superseded ||
		rejected.ConflictVersion == "" || rejected.ConflictVersion == "unverified" || rejected.EvidenceStale ||
		replacement.Status != storage.TaskOperationSucceeded || (replacement.KeyVersion != 2 && !replacementNoOp) || replacement.EvidenceStale ||
		rejected.Scope == "" || rejected.Scope != replacement.Scope ||
		!localSettlementPath(rejected.TargetPath) || !localSettlementPath(replacement.TargetPath) {
		return false
	}
	return normalizeSettlementPath(rejected.TargetPath) == normalizeSettlementPath(replacement.TargetPath)
}
```

**改动要点与影响**：

- 仅删除 `rejected.WorkItemID != replacement.WorkItemID || (rejected.WorkItemID == "" && !replacementNoOp)` 这一行条件，其余（`Status`、`NotStarted`、`ConflictVersion != "" && != "unverified"`、`EvidenceStale`、`KeyVersion == 2 || NoOp`、`Scope` 非空且相等、路径本地性、`firstQualifiedRebaseSuccess` 的 `ResultRevision > after` 与 `resolution.TaskRevision == ResultRevision` 与 `validSettlementAttempt`）**全部保留**。
- `normalizeSettlementPath` 平台契约：`filepath.ToSlash(filepath.Clean(filepath.FromSlash(path)))` 后仅 `runtime.GOOS == "windows"` 转小写；macOS/Linux 保留大小写，因为文件系统大小写敏感，`A.txt` 与 `a.txt` 可能是不同文件，全平台 `ToLower` 会造成跨文件误结算。测试断言须按平台区分：点段规范化（如 `a.txt` 与 `./a.txt`）在所有平台返回同一目标；仅大小写不同（如 `a.txt` 与 `./A.txt`）只在 Windows 返回同一目标，在 macOS/Linux 返回 false。同理，`effectTargetPath` 做分隔符归一化时也须先显式替换 `\` 为 `/`，不能依赖在 Linux 为空操作的 `filepath.ToSlash`。
- `settleAutomaticSupersessions`（`task_completion_repo.go:461-525`）无需改动：它的候选预检 SQL 本来就不筛 `work_item_id`（只筛 `tool_name IN ('file_write','shell_exec') AND status='failed' AND accepted_failure=0 AND superseded=0`），现在能把无工作项或跨工作项变动的同路径冲突行一并纳入配对。
- 原因码沿用既有 `same_path_rebase` 与 `content_already_present`（`:498-502`），**不新增原因码**。
- `Settled` / `hasWriteConflict` 判定（`operation_review.go:26, 40-56`）本身跳过 `Superseded` 行：冲突行被 `superseded=1` 后自动不再触发 `Blocker` 与 `review_operations`，无需改 `operation_review.go`。

### 5.6 `TaskComplete` 交付核验：承认写后读取，修复终态 pinned 复核

**涉及文件**：`internal/agent/task_completion.go`、`internal/storage/task_completion_repo.go`。

#### 5.6.1 按路径写入序号（Run 内存态，防陈旧读取）

在 `configureCompletionChecks`（`task_completion.go:24`）内：

- 用 `var writeMu sync.Mutex` + `writeSeq := map[string]uint64{}` 维护主工作区路径写入序号；路径键统一使用 `taskEvidencePathKey(filepath.ToSlash(path))`（与现有 `reads` 键一致，`file_read.go:64` 传 `target.Relative`）。
- `rc.ObserveTaskFileWrite = func(path string) { key := taskEvidencePathKey(filepath.ToSlash(path)); writeMu.Lock(); writeSeq[key]++; writeMu.Unlock() }`。
- `reads` 存储值类型从 `string` 改为结构体 `observedTaskRead{ sha256 string; writeSeq uint64 }`：`ObserveTaskFileRead` 在 `writeMu` 保护下读取当前 `s := writeSeq[key]` 后写入 `reads.Store(key, observedTaskRead{sha256: fmt.Sprintf("%x", sha256.Sum256(data)), writeSeq: s})`。

**并发安全性论证**：`ObserveTaskFileWrite` 在 `file_write` 写完并 `Sync` 之后调用。若并发读取与写入交错导致 `file_read` 记录了写后序号 `s`，但其字节是在写前读到，`inspectTaskFile` 会把 `seen.sha256` 与**核验时刻的真实磁盘内容**比对，写前旧哈希必然不等于写后磁盘哈希而拒绝；反向（读后又有写入）则 `seen.writeSeq < currentSeq` 被拒绝。序号与磁盘哈希双重条件闭合，无跨进程时钟依赖。新 Run 内 `reads` 与 `writeSeq` 同为空、同生命周期，重启后必须重新读取，天然安全。

#### 5.6.2 `TaskFileEvidence` 增加服务端派生标记（无 schema 变更）

在 `internal/storage/task_completion_repo.go:27` `TaskFileEvidence` 中增加字段：

```go
// ReadVerified 表示该交付指纹是在最后一次写入之后经 file_read 观察并与磁盘核实所得，
// 仅由服务端 captureDelivery 写入并持久化在 files JSON 中，模型参数无法指定。
ReadVerified bool
```

兼容性说明：

- `Files` 在 `task_completion_repo.go:106` 以 `json.Marshal(input.Files)` 存进既有列，`:614` 反序列化回 `completion.Files`。**JSON 列内新增布尔字段，不需要新表/新列/迁移（符合 §5.1）**。
- 历史已持久化 JSON 没有该字段，反序列化得到 `false`，且历史行满足 `receipt.SHA256 == proof.SHA256`，校验行为不变。
- `taskCompletionRequestDigest`（`:229`）对 `input.Files` 做 `json.Marshal`，同版本内自洽；模型不能传 `Files`（`TaskFileEvidence` 注释明确「模型不能直接填入」，由 `VerifyTaskCompletion` 内部生成后赋给 `input.Files`），因此模型无法伪造 `ReadVerified=true`。
- 第 112 行既有格式校验（`OperationID` 非空、`ResultRevision > 0`、`Path` 本地、`SHA256` 为 64 位 hex）保持不变。

#### 5.6.3 `captureDelivery` 与 `finalCompletionCheck` 同步改造

调整 `captureDelivery` 签名为：

```go
func captureDelivery(ctx context.Context, opts RunOptions, facts *storage.TaskResumeFacts,
    reads *sync.Map, currentSeq func(string) uint64,
    pinned map[string]storage.TaskFileEvidence) ([]storage.TaskFileEvidence, error)
```

`VerifyTaskCompletion` 调用时传 `&reads, currentSeq, nil`；`finalCompletionCheck` 由 `candidate.Files` 构造 `map[string]storage.TaskFileEvidence`（以 `Path` 规范化键索引）作为 `pinned`，传 `nil, nil, pinnedMap`。

单路径循环逻辑：

1. `pinned != nil`（终态复核分支）：
   - 取 `pin, ok := pinned[taskEvidencePathKey(path)]`，若 `!ok` 返回 `errDeliveryChanged`。
   - `expected = pin.SHA256`，`readVerified = pin.ReadVerified`。
   - 直接执行第 3 步 `inspectTaskFile` 对当前磁盘复核 `expected`。**修复了旧代码在非 stale 分支忽略 pinned 值的缺陷**。
2. 非 `pinned`（`TaskComplete` 分支）：
   - `readVerified := false`；`expected := receipt.SHA256`。
   - 若 `op.EvidenceStale || expected == ""`：要求 `reads` 有记录 `seen` 且 `currentSeq != nil && seen.writeSeq == currentSeq(pathKey)`（顺带加固了旧 stale 分支只比哈希不看读后是否又写过的小缺口），令 `expected = seen.sha256`、`readVerified = true`。
   - 若 `!op.EvidenceStale && expected != ""`：先按 `receipt.SHA256` 调 `inspectTaskFile` 试比；若 `matches` 则直接采用（绝大多数无漂移路径零额外开销）。若不匹配（磁盘已被 Spotless 改动），尝试写后读取回退：查 `reads` 中 `seen`，要求存在且 `seen.writeSeq == currentSeq(pathKey)`，再 `inspectTaskFile(ctx, root, path, seen.sha256)`；匹配则令 `expected = seen.sha256`、`readVerified = true`，否则返回 `fmt.Errorf("%w: %s", errDeliveryChanged, path)`。
3. 组装 `storage.TaskFileEvidence{OperationID: op.ID, ResultRevision: op.ResultRevision, Path: path, SHA256: expected, ConfirmedTarget: declaredTarget(facts, op), ReadVerified: readVerified}`。

`finalCompletionCheck` 末尾原有 `if file != candidate.Files[i]` 结构体逐项比较**保持不变**：因为 `pinned` 分支把 `pin.SHA256` 与 `pin.ReadVerified` 原样带回，其余字段同源计算，只有磁盘哈希仍等于 `pin.SHA256`（交付版本未再被改动）时才全部相等并返回 `check.Invalid = false`。

#### 5.6.4 存储层 `validateCompletionFiles` 同步条件

`internal/storage/task_completion_repo.go:217-219` 条件修改为：

```go
if !ok || proof.Path != path || proof.ResultRevision != op.ResultRevision ||
    (!op.EvidenceStale && receipt.SHA256 != "" && receipt.SHA256 != proof.SHA256 && !proof.ReadVerified) {
    return ErrTaskConflict
}
```

其余约束（`LatestTaskWrites` 逐路径最新成功写入映射、`proof` 以 `OperationID` 为键、`matched == len(proofs)`、`CreateTaskCompletion` 中的 `taskCompletionBlocker` / `TaskOperationReview` 阻塞检查、终态 `finalCompletionCheck` 复核）**一概不动**。`ReadVerified=true` 唯一放宽的是「`proof.SHA256` 必须等于写入回执旧 `SHA256`」这一条，且它只可能由服务端在完成前已实时比对过当前磁盘字节后写入。

### 5.7 前端文案与展示收敛

涉及文件：`frontend/src/composables/taskPresentation.ts`、`frontend/src/components/TaskDecisionCard.vue` 及对应测试。

1. **`taskPresentation.ts:101` 写冲突描述**：
   将 `review_operations` 且 `reasonCode === 'write_conflict'` 的硬编码描述改为：
   `任务当前未在自动执行；以下文件在写入后被外部修改，后续写入未执行。可让智能体读取当前版本后局部修改，或在确认不影响交付时处理这些未执行项。`
   依据：`review_operations` 分支只在非活动 Run 时投影（`active` 分支优先），因此无需判断运行态，直接给出如实描述；去掉「运行已继续」与单数「该文件」。
2. **`TaskDecisionCard.vue` `conflictLabel`（`:116-120`）**：
   - `version === 'missing'`：保留「冲突时文件不存在，重试前将再次检查。」
   - `version === 'unverified'`：保留「无法核验冲突时的版本，请先检查目标文件。」
   - 其余有效哈希：改为 `文件当前版本已变化，写入未执行；重试前会再次核对文件版本。` **不再拼接 64 位 SHA-256**，删除「仅允许显式继续后重试原操作」。完整版本指纹仍保留在数据库与既有执行详情中，不在决策卡正文展示。
3. **按钮文案（`TaskDecisionCard.vue:65`）**：
   `decision === 'retry_authorized' && operation.conflictVersion ? '允许智能体重试一次' : decisionLabels[decision]`
   替换原「允许按此版本重试一次」（避免让用户以为系统会自动回放旧参数；实际仍是授权后由智能体发起一次重试并核对版本）。同步核对 `decisionLabels.retry_authorized` 其他分支不受影响。
4. 不改动 `taskDisplayStatus`（残留真冲突仍显示「待处理」合理）、不改动 `TaskDecisionCard.vue:26` 顶部动作区条件、不新增批量裁决按钮。

---

## 6. `.rule/` 契约修订（先于实现落地）

> 原则：先消除契约内部矛盾，再改代码（与项目既往 P2 写冲突规则「先修订契约再实现」的顺序一致）。未来经用户明确要求提交时，`.rule` 文件**独立成 `docs(rule)` 提交**，不与代码混提。

### 6.1 `.rule/engineering-contract.md` 第 155 行

将：

> 自动替代、同路径替代与跨路径纠正必须核对同一任务、非空工作项、已验证主根、非空规范化路径或规范化 Shell 操作键、尝试时归属、结果修订和决策类型；唯一例外是无工作项的写冲突，仅允许以“当前文件 SHA-256 与目标写入完全一致”的可信 no-op 成功结算，不得据此执行实际覆盖。禁止以「双方 `work_item_id` 均为空」做空值相等匹配来自动配对或跨行推定归属，也不得用行号替代结果顺序；

修改为：

> 普通非冲突自动替代、同路径替代与跨路径纠正必须核对同一任务、非空工作项、已验证主根、非空规范化路径或规范化 Shell 操作键、尝试时归属、结果修订和决策类型；**写冲突的同路径自动替代属于目标文件内容级重放结算，不以 `work_item_id` 非空或相等为前提**，允许被同任务、同规范化目标路径、同非空且相等 `scope`、同已验证主根与工作区身份下、拒绝之后首个满足条件且回执哈希与结果修订一致的 `file_write` 成功替代，其中成功回执必须是经 `key_version=2` 唯一局部替换的真实成功（原因码 `same_path_rebase`）或当前文件 SHA-256 与目标写入完全一致的可信 no-op 成功（原因码 `content_already_present`，不执行实际覆盖），全量覆盖、追加、过期回执与 `conflict_version` 为 `unverified` 的行不得据此自动结算。禁止以「双方 `work_item_id` 均为空」做空值相等匹配来自动配对普通失败或跨行推定工作项归属（写冲突同路径局部重放依据规范化目标路径与局部替换回执证明目标一致，不属于以工作项空值推定归属），也不得用行号替代结果顺序；

第 155 行其余部分（跨路径显式纠正、`CommittedRevision`、Shell 规则、证据过期规则）原样保留。

### 6.2 `.rule/engineering-contract.md` 第 158 行（写冲突局部重放规则补充）

在第 158 行末尾「模型可读取当前版本后进行安全的局部重放，未自动解决的冲突在终态统一投影为核对入口，不逐个要求用户中断裁决。」之后追加：

> 同一 Run 内 `file_write` 写入后文件被外部进程（如格式化器、构建插件）修改导致写入基线漂移时，后续在工具内基于当前磁盘文本完成唯一 `oldText` 匹配的局部替换应在写前版本复核通过后直接执行，并将该路径后续差异按 rebase 排除出本 Run 净 diff 归因，不得仅因基线哈希漂移登记为写冲突失败；仅全量覆盖、追加及无法证明当前文本匹配的安全局部写入可判写冲突。写冲突的模型侧局部重放准入与自动结算均不得要求存在 `in_progress` 工作项，也不得向模型返回要求 `oldText` 局部重放却在准入层因无工作项拒绝它的矛盾指引。

### 6.3 `.rule/engineering-contract.md` 第 158 行后新增一条独立 bullet（写后读取交付核验）

> 外部漂移后的交付指纹核验：声明完成与终态复核均按同一任务逐路径核验最新成功文件写入对应的当前磁盘内容。当当前磁盘指纹与写入回执 `SHA256` 不一致（含 `evidence_stale` 或非过期回执）时，仅当本 Run 的 `file_read` 在该路径最后一次真实写入完成之后观察到了与当前磁盘一致的指纹（按路径写入序号证明写后顺序）才接受当前版本作为交付证明，并在服务端交付证明中记录不可由模型参数指定的读取核验来源；非过期回执直接匹配回执 `SHA256` 时无需额外标记。写入回执原 `SHA256` 保留审计不回写。模型未在写后读取、读取后该路径再次发生成功写入、或终态复核时磁盘已偏离声明指纹的，均必须拒绝确认完成。

### 6.4 `.rule/contract-index.md`

第 35 行末尾追加关键词：`/ 外部格式化基线漂移 / 同路径局部重放免工作项 / 写后读取交付核验`。

---

## 7. 文档同步清单（满足工程契约「涉及设计决策时更新 `docs/` 对应章节」）

实施阶段同步修改以下既有文档（不篡改历史审计事实，涉及历史结论处用「修订注记」或更新当前规则段落）：

| 文件与位置 | 同步内容 |
| --- | --- |
| `docs/run-reliability-repair-plan.md` §9.1（`:442-446`）、§9.2（`:451-458`）及验收列表 | 更新为「同路径局部重放不再要求 `work_item_id`；外部格式化漂移下的唯一 `oldText` 局部替换直接执行并 rebase 归因，不落冲突行；全量覆盖 no-op 与冲突阻塞保持」；补 2026-12-25 修订说明 |
| `docs/m7-work-items.md` 第 123 行与第 155 行 W10 口径 | 将「安全 `oldText` 局部重放……同工作项 / 无工作项仅 no-op」更新为按同路径局部重放自动结算；补充外部格式化漂移与写后读取交付核验口径 |
| `docs/workspace-design.md` 第 175 行 | 在「写冲突只阻塞受影响目标并由模型读回后局部重放」处补充「格式化等外部漂移不拦截局部重放；未决冲突只针对同目标文件核对」 |
| `docs/ui-design-spec.md` 第 197 行 | 补充写冲突终态核对卡「不展示完整哈希、不称运行已继续、按钮说明为智能体重试」的展示约束 |
| `docs/ui-copywriting.md`（第 150 行附近核对卡段落） | 记录写冲突核对卡新描述文案与按钮文案「允许智能体重试一次」 |
| `docs/task-interruption-recovery-plan.md` 写冲突相关注记处（顶部状态注记） | 加一行交叉引用注记：无工作项局部重放与写后读取核验已于本方案修订，指向 `write-conflict-drift-fix-plan.md`，历史实证记录保留 |

---

## 8. 测试方案

### 8.1 需要调整的既有测试（6 处：前 5 处为方案预估，第 6 处为 Step 2 实施核实补充，均因旧契约/旧准入行为被明确废止）

| 文件与测试函数 | 当前断言 | 修改后断言 |
| --- | --- | --- |
| `internal/tools/builtin/write_tools_test.go` `TestWriteConflictStopsInsteadOfRereadRetry`（`:318`）（实施补充） | 外部漂移后带当前 `oldText` 的局部写入返回 `ErrToolRejected` + `ErrWriteConflict` | 改名 `TestExternalDriftAllowsCurrentOldTextButRejectsStaleOldText`：基于不存在的过期 `oldText` 仍写前拒绝且不覆盖外部内容；`file_read` 后基于当前 `oldText` 的局部写入成功并落盘（其余 `commit_bytes`/`file_write_commit` 句柄复核 `ErrWriteConflict` 与 `:124` 全量覆盖漂移断言均保持不动且通过） |
| `internal/storage/file_write_operation_test.go` `TestWriteConflictAllowsManagedRebaseButBlocksOverwrite`（`:330`） | `overwriteOperation.WriteConflict == true`；`replacement.AutomaticRebase == true` | 保留 `overwriteOperation.WriteConflict == true`；`replacement` 改为断言 `err == nil && !replacement.WriteConflict && replacement.RetryVersion == ""`，并在 `FinishOperation` 成功（带 `KeyVersion=2` 由 `BeginOperation` 写入）后补查原 `conflict` 已 `Superseded`（`same_path_rebase`） |
| `internal/storage/file_write_operation_test.go` `TestUnverifiedWriteConflictCannotRebase`（`:375`） | 冲突行 `conflict_version='unverified'` 时 `KeyVersion=2` 的 `BeginOperation` 返回 `ErrTaskWriteConflict` | 改为断言 `BeginOperation` 对同路径 `KeyVersion=2` **放行**（返回操作、`err == nil`）；并在 `internal/tools/builtin` 工具层测试补足「目标当前不可读/类型不安全时 `oldText` 仍被写前拒绝且不覆盖」的保护性断言（见 8.3 新测试 U-02） |
| `internal/storage/file_write_operation_test.go` `TestWriteConflictRebaseRequiresMatchingWorkItem`（`:405`） | 无 `work_item_id` 时 `BeginOperation` 返回 `ErrTaskWriteConflict` | 改名 `TestWriteConflictRebaseWithoutWorkItemIsAdmitted`，断言无 `work_item_id` 时 `BeginOperation` 成功且 `WriteConflict == false`；补 `FinishOperation` 成功后原无工作项冲突被自动 `superseded` |
| `internal/tools/task_effect_test.go` 写冲突准入提示用例（`:545`，表驱动 `{name: "write conflict", beginErr: storage.ErrTaskWriteConflict, ...}`） | `want: "目标文件在本轮写入后已变化"` | 更新为新提示文本子串 `want: "目标文件存在未解决的写冲突"`；同用例断言非致命、`executed=false` 的性质不变 |
| `frontend/src/components/TaskDecisionCard.test.ts` 与 `frontend/src/composables/taskPresentation.test.ts`（及 `.client.test.ts` 中涉及断言处） | 断言旧 SHA-256 拼接文案 / 「运行已继续……」/「允许按此版本重试一次」 | 更新为新描述文案、`conflictLabel` 新文案与「允许智能体重试一次」；补「页面渲染结果不包含完整 64 位哈希字符串」断言 |

### 8.2 必须零改动保持全绿的守护测试（用来证明没有矫枉过正）

- `internal/agent/task_completion_test.go`：`TestWriteConflictAlreadyAppliedSettlesWithoutUserDecision`、`TestWriteConflictAlreadyAppliedWithoutWorkItemSettles`、`TestTaskWriteConflictAndCompletionEvidence`。
  - 前两者依赖 `file_write.go:218` 的 `WriteConflict(ctx)` no-op 分支与 `sameRebaseTarget` 的 `replacementNoOp` 通道——本方案完整保留这两条路径，因此无需改测试即可通过。
- `internal/storage/task_write_conflict_retry_test.go` 全部 5 个测试（`TestWriteConflictRetryWithoutReviewRequiredConsumesOnce`、`ConcurrentConsumersSingleWinner`、`RejectsTamperedOrIneligibleInput`、`VersionDriftLeavesRecoverableConflict`、`UnconsumedConflictRetryExpiresToFailedAndCanBeAccepted`）：证明 `retry_authorized` 消费与版本锁零松动。
- `internal/storage/document_render_operation_test.go` 中两处 `ErrTaskWriteConflict` 断言（`:62`、`:101`）：证明 `document_render` 冲突准入未放宽。
- `internal/workitem/operation_review_test.go`：`TestWriteConflictBlocksCompletionButNotDispatch`、`TestWriteConflictAndRetryAuthorizedSemanticsPreservedAlongsideCircuit`。
- `internal/gitdiff/history_managed_edit_test.go` 全部 5 个测试与 `history_test.go`：`CaptureManagedEdit` 签名与 strict 行为未变。
- `internal/tools/builtin/file_write_evidence_test.go`：快照失败仍归 `file_snapshot` 等证据分类不受影响。

### 8.3 新增自动化测试清单

#### A. `internal/gitdiff`（建议新增 `history_local_edit_test.go`）

- `TestCaptureLocalEditDriftUsesRebaseAndUpdatesBaseline`：先 `CaptureWrite` 写 `"a"`，外部改为 `"fmt(a)"`（模拟格式化），`CaptureLocalEdit` 对 `version`（内容为 `"fmt(a)"`）写入 `"fmt(a)+edit"` → 无 `ErrWriteConflict`，`Commit().State == "excluded"`，`WrittenHashes()` 中该路径哈希等于 `sha256("fmt(a)+edit")`。
- `TestCaptureLocalEditNoDriftPreservesSnapshotBackup`：无外部漂移时 `CaptureLocalEdit` 调用 `save` 备份原文并产生正常归因 diff（`State != "excluded"`）。
- `TestCaptureLocalEditRejectsPendingAndSnapshotLimit`：`previous.unavailable == "pending"` 返回 `ErrWriteConflict`；基线超限不可用时返回 `ErrSnapshotLimit`。
- `TestCaptureWriteStillConflictsOnExternalDrift`：同样的基线漂移下 `CaptureWrite`（全量/追加）仍返回 `ErrWriteConflict` 且不修改 `WriteHistory` 基线。

#### B. `internal/tools/builtin`（新增 `file_write_drift_test.go`）

- `TestFileWriteLocalEditAfterExternalFormatSucceedsWithoutConflict`：`file_write` 写文件 → 外部写入格式化后的内容 → `file_write` 带 `oldText` 局部修改 → 返回 `succeeded`，`receipt.conflictVersion == ""`，磁盘同时包含格式化内容与新修改，`rc.Writes.WrittenHashes()` 正确。
- `TestFileWriteLocalEditMissingOldTextIsOrdinaryNotStarted`：漂移后 `oldText` 匹配不到当前内容 → 返回 `old_text_not_found` 写前拒绝，`not_started=true`、`conflict_version=""`、磁盘不变。
- `TestFileWriteUnreadableTargetLocalEditRejected`（对应 U-02）：构造 `version.Unavailable != ""` 的目标（或经测试注入的 `ReadVersion` 不可读场景），验证 `oldText` 在写前被拒，绝不进入覆盖分支。
- `TestFileWriteObservesWriteSeqOnRealWriteOnly`：注入 `rc.ObserveTaskFileWrite` 计数，验证真实写入调用 1 次，no-op 分支不增加序号。

#### C. `internal/workitem` 与 `internal/storage` 结算与准入（新增 `operation_settlement_rebase_scope_test.go` 等）

- `TestSameRebaseTargetSettlesWithoutWorkItemMatch`：`work_item_id` 分别覆盖「原空现空」「原空现非空」「原非空现空」「原 A 现 B」四种组合，同路径同 scope 的 `KeyVersion=2` 成功写入均允许自动替代。
- `TestSameRebaseTargetRejectsCrossPathCrossScopeAndOverwrite`：跨路径、跨 `scope`、替代行 `KeyVersion=0` 且非 no-op、替代行 `EvidenceStale=true`、原行 `conflict_version="unverified"` 均不允许自动替代。
- `TestSameRebaseTargetPicksFirstQualifiedSuccess`：拒绝之后有多次成功写入时只选首个合格成功（`ResultRevision` 最小），后续更晚成功不重复改写结算关系（验证 `firstQualifiedRebaseSuccess` 语义）。
- 存储集成测试：`FinishOperation` 写入成功回执后同事务把同路径多条未决冲突行（含 `work_item_id` 不同的）全部置 `superseded=1` 并写入对应 resolution，`TaskRevision` 只按成功修订推进。

#### D. `TaskComplete` 写后读取核验（扩展 `internal/agent/task_completion_test.go` 或新增 `task_completion_drift_test.go`）

- `TestTaskCompleteAcceptsReadAfterFormatWithoutNewWrite`：`file_write` 写文件 → 外部模拟 Spotless 格式化 → 模型 `file_read` 该文件 → `TaskComplete` 成功，`task.State == completed`，`proof.ReadVerified == true` 且 `proof.SHA256` 等于格式化后哈希，原写入回执 `SHA256` 未变。终态 `finalCompletionCheck` 复核 `Invalid == false`（直接验证 §5.6.3 pinned 修复）。
- `TestTaskCompleteRejectsFormatDriftWithoutRead`：格式化后**未** `file_read` 直接 `TaskComplete` → 拒绝并返回 `errDeliveryChanged`。
- `TestTaskCompleteRejectsReadBeforeLastWrite`：先 `file_read` 再发生一次同路径 `file_write` 成功写入（或先读后被外部改写且又写了一次），随后 `TaskComplete` → 因 `writeSeq` 不匹配拒绝。
- `TestTaskCompleteRejectsDiskChangedAfterRead`：`file_read` 之后外部进程再次修改该文件（不再经过 `file_write`）→ `inspectTaskFile` 当前磁盘比对失败，拒绝完成。
- `TestTaskCompleteRejectsForgedReadVerified`：绕过 `captureDelivery` 直接构造 `TaskCompletionInput{Files: ...}` 调用 `RecordCompletion`（带 `ReadVerified=true` 但 `ResultRevision` 错误、`OperationID` 非最新写入、`Path` 不一致三种变体）→ 存储层均返回 `ErrTaskConflict`。

#### E. Engine 端到端复刻测试（建议新增 `internal/agent/write_conflict_drift_e2e_test.go`，复用 `autoTaskHarness`）

- `TestSpotlessDriftWithCompletedWorkItemsDoesNotBlockDelivery`（**核心回归**，精确复刻截图事故）：
  1. 模型 `TaskCreate` 建立 2 个工作项，均 `TaskUpdate` 为 `in_progress` 后 `completed`（保证 **6/6 等价的 2/2 全部完成、无 `in_progress`**）；
  2. `file_write` 写 `A.java` 与 `B.java` 成功（记录 H0）；
  3. 在脚本中模拟外部构建工具格式化：用 `os.WriteFile` 把 `A.java`、`B.java` 改成不同排版/空格但语义相同的 `H1`；
  4. 模型对 `A.java` 做 `file_write`（带基于 H1 的 `oldText` 局部修改）→ **一次成功、无冲突记录**；
  5. 模型只对 `B.java` 做 `file_read` 核验（不再修改）；
  6. 模型 `TaskComplete` → **一次通过**，任务进入 `completed`，`view.Operations` 中 `conflict_version != ""` 的操作数为 **0**，恢复投影 `Kind != review_operations`。
- `TestFullOverwriteDriftConflictSettlesByLocalEditWithCompletedWorkItems`：
  工作项全部 `completed` → 写 H0 → 外部改 H1 → 模型全量覆盖 H0' 被拦成 1 条冲突行（`work_item_id == ""`）→ 模型 `file_read` 后 `oldText` 局部修改成功 → 原冲突自动 `superseded=1`（`same_path_rebase`）→ `TaskComplete` 成功，全程任务 `review_operations` 仅在被消掉前短暂存在、最终无阻塞。

#### F. 前端 vitest（更新/新增断言）

- `taskPresentation.test.ts`：`review_operations + write_conflict` 描述不含「运行已继续」「该文件」单数措辞。
- `TaskDecisionCard.test.ts`：有效哈希版本的冲突项渲染文本不含 64 位哈希、不含「仅允许显式继续后重试原操作」；`retry_authorized` 按钮文本为「允许智能体重试一次」；`missing` / `unverified` 分支文案保留。

---

## 9. 完整改动文件清单（预估）

实施时以本表为白名单边界；实施开始基线 `main@68d6786` 跟踪树初始干净，未跟踪杂物、`go.sum` 与 `frontend/bindings/` **一律不碰**。

| 序号 | 路径 | 类型 | 说明 |
| --- | --- | --- | --- |
| 1 | `.rule/engineering-contract.md` | 修改 | §5.7 第 155、158 行修订 + 新增交付核验 bullet |
| 2 | `.rule/contract-index.md` | 修改 | 第 35 行关键词补充 |
| 3 | `internal/gitdiff/history.go` | 修改 | `CaptureLocalEdit`、`newRebaseReservation`、`captureWrite` 局部重放分支 |
| 4 | `internal/gitdiff/history_local_edit_test.go` | 新增 | `CaptureLocalEdit` 单测 |
| 5 | `internal/tools/guard.go` | 修改 | `RunContext.ObserveTaskFileWrite` 字段 |
| 6 | `internal/tools/task_effect.go` | 修改 | 清理 `ManagedRebase` 上下文链、对齐两处提示文本、`WriteConflict` 中文注释 |
| 7 | `internal/tools/task_effect_test.go` | 修改 | 更新 `ErrTaskWriteConflict` 提示子串断言（`:545`） |
| 8 | `internal/tools/builtin/file_write.go` | 修改 | 局部替换走 `CaptureLocalEdit`、写后 `ObserveTaskFileWrite` 回调 |
| 9 | `internal/tools/builtin/file_write_drift_test.go` | 新增 | `file_write` 漂移工具层单测 |
| 10 | `internal/storage/task_operation_repo.go` | 修改 | `BeginOperation` 分支 2 放行局部重放，删 `AutomaticRebase` |
| 11 | `internal/storage/file_write_operation_test.go` | 修改 | 3 个旧准入断言更新（见 8.1） |
| 12 | `internal/workitem/operation_settlement.go` | 修改 | `sameRebaseTarget` 去掉 `WorkItemID` 条件 |
| 13 | `internal/workitem/operation_settlement_rebase_scope_test.go` | 新增 | 同路径结算配对单测 |
| 14 | `internal/workitem/operation_settlement_rebase_integration_test.go`（原预估放 `internal/storage`，实施时因 `internal/storage` 包测试不能反向 import `workitem.DecideTaskSettlement` 而落在具备真实策略的 `internal/workitem`） | 新增 | `FinishOperation` 同事务自动 supersede 多冲突（跨 work_item_id、无 work_item_id）集成测试 |
| 15 | `internal/agent/task_completion.go` | 修改 | `writeSeq`/`observedTaskRead`、`captureDelivery` 与 `finalCompletionCheck` 签名与回退逻辑 |
| 16 | `internal/storage/task_completion_repo.go` | 修改 | `TaskFileEvidence.ReadVerified` 字段与 `validateCompletionFiles` 条件 |
| 17 | `internal/agent/task_completion_drift_test.go`（或并入 `task_completion_test.go`） | 新增 | 写后读取正反向与防伪测试 |
| 18 | `internal/agent/write_conflict_drift_e2e_test.go` | 新增 | 事故全流程 E2E 复刻与全量覆盖冲突自愈 E2E |
| 19 | `frontend/src/composables/taskPresentation.ts` 及 `.test.ts` | 修改 | `taskDescription` 写冲突文案与测试 |
| 20 | `frontend/src/components/TaskDecisionCard.vue` 及 `.test.ts`（含 `.client.test.ts` 若命中） | 修改 | `conflictLabel`、重试按钮文案与测试 |
| 21 | `docs/run-reliability-repair-plan.md`、`docs/m7-work-items.md`、`docs/workspace-design.md`、`docs/ui-design-spec.md`、`docs/ui-copywriting.md`、`docs/task-interruption-recovery-plan.md` | 修改 | 按 §7 清单同步设计文档（`task-interruption-recovery-plan.md` 仅加修订注记；各文件注意不回退工作区已有的其他未提交编辑） |
| 22 | `docs/write-conflict-drift-fix-plan.md` | 新增（本文） | 详细修复方案 |
| 23 | `internal/tools/builtin/write_tools_test.go` | 修改（实施核实补充） | 原 `TestWriteConflictStopsInsteadOfRereadRetry` 废止局部漂移必冲突断言，改为 `TestExternalDriftAllowsCurrentOldTextButRejectsStaleOldText` |

**明确不改的文件**：`internal/workitem/recovery.go`（恢复投影顺序与 `review_operations` 动作保持契约原状）、`internal/workitem/operation_review.go`（写冲突完成阻塞保持）、`internal/agent/task_workspace_reconcile.go`、`internal/storage/migrations/`（零迁移）、前端 `bindings/`（未改 Go 绑定结构，`StreamEvent` 未动，无需重新生成）。

> 实施核实说明：上述 6 份文档在基线 `68d6786` 初始跟踪树中均为干净状态，实施时已用 `Read` 重读最新内容后只做局部精确替换，未整文件覆盖。

---

## 10. 实施步骤与验证计划

### 10.1 实施顺序（每步完成即跑对应包测试）

1. **Step 1 契约先行**：修改 `.rule/engineering-contract.md` 与 `.rule/contract-index.md`（§6 内容）。
2. **Step 2 写入与准入链路**：改 `history.go`（+`history_local_edit_test.go`）、`file_write.go` 预留分支、`task_operation_repo.go`、`task_effect.go`、`task_effect_test.go`、`file_write_operation_test.go`。
   验证：`go test ./internal/gitdiff ./internal/storage -run 'Conflict|Rebase|Settlement|ManagedEdit|FileWrite' -count=1` 及 `go test ./internal/tools/... -count=1`。
3. **Step 3 结算链路**：改 `operation_settlement.go`（+新增结算测试），跑 `go test ./internal/workitem ./internal/storage -count=1`（验证 `TestWriteConflictAlreadyApplied*` 之外的结算守护测试）。
4. **Step 4 完成核验链路**：改 `guard.go`、`file_write.go` 回调、`task_completion.go`、`task_completion_repo.go`，补写后读取与终态复核测试。
5. **Step 5 E2E 与前端**：补两个 Engine E2E 测试并跑通；改 `taskPresentation.ts`、`TaskDecisionCard.vue` 及前端测试，跑 vitest。
6. **Step 6 文档同步与全量验证**：按 §7 局部更新 6 份既有文档；执行 §10.2 全量验证；在 `docs/write-conflict-drift-fix-plan.md` 头部把状态更新为实际完成情况与验证证据摘要（未跑项如实标未验证）。

### 10.2 自动化验证命令与通过标准

后端（主仓库根目录执行）：

```powershell
go build ./...
go test ./internal/gitdiff ./internal/tools ./internal/tools/builtin ./internal/storage ./internal/workitem -count=1
go test ./internal/agent -run 'WriteConflict|TaskComplete|Delivery|SpotlessDrift|FormatDrift' -count=1
go test ./... -count=1
```

- 通过标准：全部退出码 0。
- 已知非本次引入的并发/时序敏感测试（如实记录，不隐瞒）：`internal/app` 的 `TestLoggingDoesNotBlockAppOrReopenAfterClose/enabled`（高负载并发时偶发）与 `internal/tools` 的 `TestApprovalRememberScopeRun`（订阅在异步发布之后的竞态，本次不改该测试文件）。若全量并发压测命中，先单独无负载 `-count=5` 复跑确认，再汇报实际结果；**不得**为了通过去改无关断言或加 `--no-verify` 类绕过。

前端（`frontend/` 下执行）：

```powershell
pnpm exec vue-tsc --noEmit
pnpm exec vitest run src/composables/taskPresentation.test.ts src/components/TaskDecisionCard.test.ts src/components/TaskDecisionCard.client.test.ts src/components/MessageList.test.ts
pnpm exec vitest run
```

- 通过标准：类型检查与测试均 0 退出码。

约束遵守：

**2026-12-25 实际执行结果回填（全部通过，退出码均为 0）**：

- `go build ./...`：通过。
- `go test ./... -count=1`：**28 个测试包全部 `ok`、0 失败**（含 `internal/agent` 107.8s、`internal/storage` 88.0s、`internal/services` 88.7s、`internal/app` 23.5s）。方案中列明的两个已知时序偶发测试（`TestLoggingDoesNotBlockAppOrReopenAfterClose/enabled`、`TestApprovalRememberScopeRun`）本次全量运行均直接通过，未触发复跑。
- 新增测试全部落地并通过（除 §8.3 清单外，另按实施核实补充了 `TestExternalDriftAllowsCurrentOldTextButRejectsStaleOldText`、`TestValidateCompletionFilesReadVerifiedScope`、`TestLocalReplaySupersedesWorkItemLessAndForeignItemConflicts`）。
- 前端 `pnpm exec vue-tsc --noEmit`：通过（0 错误）；`pnpm exec vitest run` 全量：**93 个测试文件 / 585 条用例全部通过**。
- Windows 原生可执行文件编译验证：`go build` 输出 Windows amd64 EXE（约 93 MB，内嵌 `frontend/dist`）成功（临时文件验证后已删除，未在仓库留下二进制）。
- **未执行项（如实标记未验证）**：未运行 `scripts/build.sh`（跨平台打包/签名/DMG/MSI 未验证）；真机 Windows GUI 复测（§10.3 的 5 步）未在本会话执行（不擅自启动/停止用户桌面进程），待用户构建并重启原生应用后人工验收；`go test -race` 未运行（本机无 C 编译器，cgo 未开启，无法启用 `-race`）。

**第二轮复审后小修验证回填（2026-12-25，全部退出码 0）**：

- 仅改动已列入白名单的 `internal/tools/builtin/file_write.go` 与 `internal/tools/builtin/file_write_drift_test.go`（`gofmt` 无差异）。
- 新增回归测试 `TestFileWriteDirectVersionConflictReleasesPendingReservation` 连跑 `-count=50` 全过；负面对照（临时去掉 `reservation.Abort()`）在尝试 2 次内即稳定失败，恢复修复后全过。
- `go build ./...` 通过；`go test -count=1` 跑 `internal/tools/builtin`（5.1s）、`internal/tools`（2.5s）、`internal/gitdiff`（4.5s）、`internal/agent`（59.5s）、`internal/workitem`（1.8s）5 个包全部 `ok`。

- **不运行 `scripts/build.sh`**（用户既有豁免项）；跨平台打包项在汇报中标「未验证」。
- 真机验收所需的 Windows 原生可执行文件如需生成，直接用 `go build` 输出到系统临时目录（不污染仓库根），或使用用户自己的 GoLand 构建流程；不擅自停止/重启用户正在运行的桌面进程。

### 10.3 §5.7 真机验收要求与用户验收步骤

契约 `.rule/engineering-contract.md:273` 要求涉及 §5.7 的改动使用 **Windows 原生 EXE 逐项验证并保存可追溯结果**。因此除自动化测试外，还需做原生程序验证：

- **自动化原生 EXE 验证**：用 `go build` 产出 Windows amd64 EXE 后，确认其内嵌前端资源可用（主仓库已有 `frontend/dist` 时 `go build` 可嵌入）；若需运行 GUI 点验，由用户在本机执行（不擅自启动抢占桌面会话的应用窗口，除非用户授权）。
- **给用户的 GUI 复测清单（重启 GoLand 运行新二进制后执行）**：
  1. **事故原场景回归**：在含 Spotless 的 Maven 项目上重新跑第三方登录模块修改 + `mvn test`，确认模型写入后再遇格式化时，`oldText` 局部修改直接成功、不再出现批量 `修改文件` 冲突卡；模型正常调用 `TaskComplete` 后任务进入「已完成」。
  2. **只格式化不再修改的文件**：故意让某文件只被格式化、后续不做局部改写，观察模型 `file_read` 核验后 `TaskComplete` 能通过（不卡旧哈希）。
  3. **真全量覆盖冲突兜底**：要求模型「不要读取直接按旧内容整文件覆盖某已被格式化的文件」，确认仍被拒绝且不覆盖外部格式；随后模型读取并改用局部修改，冲突卡消失且任务可完成。
  4. **历史遗留任务自愈**：打开本次任务 `ce36760c`，重启新版后那 14 条 `retry_authorized` 按既有规则退回 `failed` 冲突；在输入框发「读取相关文件核对当前内容，处理未完成的修改并完成交付」，确认模型局部处理或确认一致后冲突自动结算、卡片消失、任务完成。**全程不需要手工点 14 次按钮或改数据库**。
  5. **决策卡文案核对**：若仍遇到残留真冲突卡，确认描述为「任务当前未在自动执行……」，不再出现「运行已继续」、64 位 SHA-256、「仅允许显式继续后重试原操作」与「允许按此版本重试一次」。

---

## 11. 风险、兼容与回滚

| 风险 | 影响分析 | 对策 |
| --- | --- | --- |
| `CaptureLocalEdit` 走 rebase 导致该文件 diff 在变更面板显示 `excluded` | 外部格式化后的二次局部修改不再把外部格式变化算进本 Run 净 diff，面板对该次写入 diff 归因显示排除（与旧 `ManagedRebase` 一致） | 这是设计本意：不把 Spotless 的改动伪装成模型 diff；文件回执 `SHA256` 仍准确，run_files 记录按既有 `excluded` 路径展示。需验证变更面板不因 `excluded` 报错（复用既有 `ManagedRebase` 已走过的 `recordFile` 路径） |
| `operation_key` 含 `oldText`/`content` 导致模型不同写法产生多条成功行 | 原有行为，无新增副作用；自动结算只取拒绝后**首个**合格成功，后续成功不重复改写关系 | `firstQualifiedRebaseSuccess` 保持原逻辑，单测覆盖 |
| 重启后内存 `writeSeq` 归零 | `reads` 同为 Run 内存随 Run 结束失效，新 Run `reads` 为空 | 不会跨 Run 误判；跨 Run 的外部改动仍走 Run 启动 `inspectTaskWorkspace` → `EvidenceStale` 既有对账链路 |
| `TaskFileEvidence` JSON 新字段影响幂等 `RequestDigest` | 同一候选重复提交在 `VerifyTaskCompletion` 第 37-40 行直接回读 `prior.Files` 与 `prior.ExpectedRevision`，不重算 `Files` | 既有幂等短路逻辑已规避重算不一致；`task_completion_concurrency_test.go` 全量跑验证 |
| 局部重放放开后误结算另一个工作项的写冲突 | 冲突行的语义就是「某个目标路径的写入未执行」，同一路径后来基于当前磁盘文本成功完成局部替换，即证明该目标文件已被处理 | 严格限制同 `task_id`（`loadTaskSettlementFacts` 仅载本任务）、同规范化 `target_path`、同 `scope`、同工作区身份、`KeyVersion=2` 或 no-op，跨路径/跨工作区仍拒绝（8.3-C 测试覆盖） |
| 回滚方式 | 改动集中在写入预留、准入分支、结算配对与交付证明校验，无数据库结构变更 | 代码与契约、文档按方案原子提交边界整体回滚即可；已持久化的 `superseded=1` 关系与 `ReadVerified` JSON 字段在旧代码下可正常反序列化（旧 `validateCompletionFiles` 忽略未知 JSON 字段，`superseded=1` 本就是旧字段） |

---

## 12. 提交边界建议（仅建议，未经用户明确要求不执行 commit）

若实施后用户明确要求原子提交，按以下顺序拆分（不在本次实施中擅自执行）：

1. `docs(rule): 修订写冲突局部重放与交付核验契约` —— 仅 `.rule/engineering-contract.md`、`.rule/contract-index.md`。
2. `fix(workspace): 局部替换按当前内容放行并修复写冲突结算` —— `gitdiff`、`file_write` 预留部分、`task_operation_repo.go`、`task_effect.go` 及对应测试、`operation_settlement.go` 及对应测试。（若单提交偏大，可拆为 `gitdiff`+`file_write` 一个提交、`storage`+`workitem` 结算一个提交，各自独立编译测试通过后再提交。）
3. `fix(agent): 支持写后读取核验交付版本并修复终态复核` —— `guard.go`、`file_write.go` 回调行、`task_completion.go`、`task_completion_repo.go` 及测试、`write_conflict_drift_e2e_test.go`。
4. `fix(frontend): 修正写冲突核对卡误导文案与哈希展示` —— 前端 4 个代码/测试文件 + `docs/ui-copywriting.md` 相关行。
5. `docs: 同步写冲突与格式化漂移修复设计说明` —— `docs/run-reliability-repair-plan.md`、`docs/m7-work-items.md`、`docs/workspace-design.md`、`docs/ui-design-spec.md`、`docs/task-interruption-recovery-plan.md`、本文。

所有提交严禁混入未跟踪杂物（`'2026-12-24`、`'2026-12-25`、`.tmp_verify_check/`、`tmp_key_probe_walle.txt`、两个 `.pptx`），不使用 `--no-verify`，不 push。（注：原提示中的系统托盘线、编辑器右键菜单线、`go.sum` 冗余哈希已在 `8b8346c`..`68d6786` 入库或随基线清理，不再是本工作区未提交内容。）
