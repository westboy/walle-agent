# 对话队列与立即插话｜审计修复计划

> 修订日期：2026-12-31 · 代码基线：`275360525eb2` · 状态：R0–R7 已实施，自动化门禁通过；原生 Windows 验收待执行
>
> 依据：[审计复核报告](chat-input-queue-audit-2026-12-31.md)｜[工程契约](../.rule/engineering-contract.md) §4、§5.1–5.2、§5.7、§5.12、§6.2、§8–11。
>
> 本版修正附件归属、派发与取消时序、超时计时和后台对账，扩充为 A1–A26。下文接口、阈值和验收标准是拟议变更，不表示已实现或已通过测试。

---

## 1. 修复目标

把队列功能从“主路径可用”推进到“附件、续作、异常和并发边界均可验收”，保留以下不变量：

1. 一条用户指令最多物化一个 Run；队列项在物化前不是消息，不执行模型、工具或附件交付。
2. Run、用户消息、助手占位、任务认领、附件认领和队列项绑定仍在同一准备事务内提交。
3. 已绑定 Run 的失败不能退回待执行队列重放；结果未知的副作用不得自动重放。
4. 插话必须先完成可判定的准入预检，再取消目标 Run；不能先停旧任务，再因已知限制阻塞新输入。
5. 新草稿附件保持排他归属；历史显式附件和自动继承附件按历史消息归属校验。
6. 编辑队列项只改变用户明确修改的字段，不得静默丢失审批档位、推理强度或附件。
7. 队列等待必须有可见上限和可恢复出口，不能无限期占用 `interrupting` 状态。
8. 后台会话的运行状态不能依赖用户切回该会话才能收敛；事件缓存必须有时间和内存上限。
9. 重复暂停不得无意义递增队列修订号，避免前端 CAS 冲突。
10. 权限、任务核验、Plan/Goal 准入和完全访问规则不放宽。

**优先不新增数据库迁移。** 先复用 [0056](../internal/storage/migrations/0056_chat_input_queue.sql) 的队项、租约和 Run 绑定；进程内计时不跨重启。若无法从现有持久事实安全恢复，先评审新增字段与回退路径，再按 §5.1 追加迁移，禁止修改已应用的 `0056`。

---

## 2. 审计结论校正

修复计划采用复核后的结论，不直接沿用原始审计中的所有推断。

| 项目 | 复核结论 | 修复计划采用的口径 |
|---|---|---|
| Q1 历史附件 | 条件成立 | 只有实际进入本轮认领流程的历史附件才会触发；修复来源分流，不删除全部归属校验 |
| Q2 带附件续作 | 成立 | 允许普通 `chat/legacy` 任务续作携带附件，并在取消目标前预检；Plan/Goal/后台仍排除 |
| Q3 插话等待 | 成立 | 增加等待上限，超时后阻塞并允许删除/编辑；不强占仍在执行的前台槽位 |
| Q4 物化后失败 | 租约失效成立 | 按“是否已绑定 Run”分流处理；有后续才新增失败暂停，终态不明先停止派发，禁止重放 |
| Q5 编辑档位 | 成立 | 详情返回原参数，编辑回填；未提交字段保留，区分“未设置”和“主动清空” |
| Q6 后台对账/缓存 | 成立 | 后台按 Run 身份对账；缓存增加 TTL、全局字节上限和单事件上限 |
| Q7a 重复暂停 | 成立 | 同状态同原因不增版；返回“是否仍有等待项”而不是“是否本次写入” |
| Q7b 特殊模式绕过 | 不成立 | 不改业务代码，只补回归测试，固定 `queueEnabled=false` 时不得调用普通队列入口 |
| 编辑后重算请求摘要 | 不应直接实施 | 保留原始 `request_digest`；原请求重试返回编辑后的同一队项，变更载荷复用原 ID 才冲突 |

---

## 3. 工作包总览

| 工作包 | 对应问题 | 优先级 | 依赖 | 主要交付 |
|---|---|---:|---|---|
| R0 | 基线与复现 | P0 | 无 | 固定基线，构造可控并发、时钟和失败注入夹具 |
| R1 | Q5 编辑保留执行参数 | P0 | R0 | 旧客户端兼容、双修订校验、原始请求幂等；A1、A2、A26 |
| R2 | Q1 历史附件归属 | P0 | R0 | 按来源读写，草稿精确归属；A3–A5、A17 |
| R3 | Q4 物化后失败与回放 | P0 | R0 | 派发结果确认、终态核验、授权回放；A8、A9、A21–A23 |
| R4 | Q2 带附件续作与插话 | P0 | R2、R3 | 两类入口、只读预检与原子认领；A6、A7、A15、A19、A20 |
| R5 | Q3 插话等待与撤回 | P1 | R4 | 按租约独立计时，超时后可编辑/删除；A10、A18 |
| R6 | Q6 后台对账与缓存 | P1 | R0 | 会话切换、长任务、过期回收；A11、A12、A24、A25 |
| R7 | Q7a 暂停幂等、Q7b 特殊模式回归 | P2 | R3、R4 | 统一自动及手动暂停；特殊模式只补测试；A13、A14 |
| R8 | 全量门禁与桌面验收 | 发布前必做 | R1–R7 | 复核 A1–A26，含 A16 重启恢复，附自动化与真机证据 |

建议顺序：**R0 → R1 / R2 → R3 → R4 → R5 → R6 → R7 → R8**。R1 与 R2 可独立验证；涉及同一仓储或测试夹具的修改串行合并。

---

## 4. R0：基线与回归测试固化

### 目标

在修改业务代码前，把审计问题变成可重复失败的测试，避免修复后仍靠推断判断。

### 工作内容

1. 记录 HEAD、工作树、实际命令和命中清单。按 §14.1 先复跑基线；零命中或只覆盖非队列入口不能记为队列验收通过。
2. `TestStartPreparedDeliveryFailureFinalizesRunAndMessage`（`internal/agent/attachment_review_fixes_test.go`）覆盖附件交付/工作区验证失败后的 Run 和助手消息收尾，**不含队项认领与后续派发**。扩展时携带 `ChatQueueRunClaim`，真实执行准备事务，并准备另一条等待消息。
3. R3：用临时 SQLite 和可控 Dispatcher；在“事务已提交”“前台已释放、派发结果未返回”“终态写入失败”处设置同步屏障。并发触发 `TryStart` 与 worker，记录后续模型、工具调用次数，不用固定休眠猜测顺序。
4. R4/R5：预检可挂起，取消次数可观察，目标可选择不释放槽位；注入可推进的单调时钟，交错暂停、编辑、重排和旧定时回调。R6：用假计时器、乱序或丢失的事件模拟切换、窗口隐藏、长任务和缓存回收。
5. R1/R2/R7：使用真实迁移、独立数据目录和合成附件，覆盖旧客户端请求、归属反例、过期修订、重复暂停和特殊模式入口。

### 验收

- 缺陷反例先记录修复前失败与原因；未复现的风险标“待证”。Q7b 等保护性用例在基线上就应通过，不要求人为制造失败。
- 测试不依赖用户数据库、网络模型或 Windows GUI。
- 现有队列主路径测试保持通过。

---

## 5. R1：编辑保留执行参数（Q5）

### 5.1 根因

- `ChatQueueItemDTO` 未返回 `reasoningEffort` 和 `approvalMode`。
- `ChatQueueBar.beginEdit()` 将两个字段初始化为空串。
- `UpdateChatQueueItem()` 原样写入空串，覆盖原值。
- 编辑后不应重算原始 `request_digest`；原请求重试应继续命中同一队项，且不能覆盖编辑内容。

### 5.2 兼容编辑与并发保护

1. **读详情**：`ChatQueueItemDTO` 和 `toChatQueueItemDTO()` 增补 `reasoningEffort`、`approvalMode`。`ChatQueueBar.beginEdit()` 固定同一快照内的会话 ID、队项 ID、队列修订、队项修订、原参数和有序附件。保存时不得用刷新后的列表修订替换编辑开始时的版本。
2. **只更新明确修改的档位**：保留原字符串字段，增加 `ReasoningEffortSet` / `ApprovalModeSet`（JSON 为 `reasoningEffortSet` / `approvalModeSet`）。仅修改正文时不声明设置档位；单靠指针不能区分旧客户端发送的空串与用户主动清空。

| 输入（每个档位独立判定） | 保存行为 |
|---|---|
| 无设置标记或为 false，包括旧客户端传空串 | 保留库中原值；不把 DTO 默认值当用户意图 |
| 标记为 true，传入有效非空值 | 按既有配置与权限规则校验后，只更新该字段 |
| 标记为 true，传入空串 | 仅在明确选择恢复默认且字段允许清空时接受；否则拒绝，禁止隐式降权 |

3. **同事务合并**：Service 校验并传递修改意图；`UpdateItem` 在事务中读取原行并检查 `ExpectedQueueRevision` 和 `ExpectedItemRevision`、会话归属及可编辑状态，然后合并未改字段。不得用事务外旧详情整行回写。版本过期返回冲突，保留编辑草稿供重新核对，不自动套用新版本强写。只改正文时模型、预设、显式授权标识和附件顺序不变，冲突不得释放附件。
4. **幂等**：保留初次提交的 `request_digest`。同 ID 同原载荷重试只读回同一项的当前内容；同 ID 改载荷返回 Service 错误码 `request_conflict`（`internal/services/chat_queue_service.go:647`），不是编辑操作。按 §12 重新生成绑定。

### 5.3 测试

- `strict / high` 队项仅改正文，分别用新版和旧版空串载荷，核对详情、实际派发配置和有序附件；只改一个档位不动另一个。覆盖允许/禁止显式清空。
- 两个编辑者同时打开详情，第一人保存后第二人基于旧修订保存必须失败。模拟列表自动刷新、编辑期间认领及切会话，禁止覆盖新内容或清错草稿。
- 同原载荷重试不重复派发、不回滚编辑；复用 ID 改载荷被拒。

### 5.4 涉及文件

- `internal/services/chat_queue_service.go`
- `internal/storage/chat_queue_repo.go` 及 `internal/storage/chat_queue_models.go`（事务内合并，不改入队摘要）
- `frontend/src/components/ChatQueueBar.vue`
- `frontend/src/stores/chatQueue.ts`
- `frontend/bindings/`（工具生成）
- 对应后端、前端测试

---

## 6. R2：历史附件归属校验（Q1）

### 6.1 根因

`internal/storage/attachment_repo.go` 在判断 `new / explicit / inherited` 之前统一比较：

```go
if ownerQueueID != queueItemID {
    return ErrNotFound
}
```

历史附件已经属于某条用户消息，`queue_item_id` 为空；队列物化时 `queueItemID` 非空，因此历史显式引用和自动继承附件被误判为不属于当前队项。

### 6.2 最小修复

先按附件 ID 和会话查询，沿用缺省来源推断，再分流。**只有新附件检查 `ownerQueueID == queueItemID`，且检查与条件更新必须一致。** 队列标识取自服务端已核验的认领，不采信前端自报的所有者。

| 来源 | 必须满足的归属 | 允许的写入 |
|---|---|---|
| 普通发送的新附件 | 同会话、`message_id IS NULL`、`queue_item_id IS NULL` | 认领到新消息 |
| 队列项的新附件 | 同会话、`message_id IS NULL`、当前队项 ID 非空且 `queue_item_id` 精确等于该 ID | 认领到新消息并清除该队项占用 |
| 历史显式引用 `explicit` | 当前会话内已发送、原消息存在，保留显式引用的既有校验 | 只新增本 Run 引用，不改原归属 |
| 自动继承 `inherited` | 同会话已发送；原端点哈希非空且相同、最近两个有效用户回合内，并通过模型能力及预算筛选 | 只新增本 Run 引用，不改原归属 |

`AttachmentRefNew` 的 UPDATE 按普通发送和队列发送分别绑定精确条件，不允许队列项同时匹配未绑定的普通草稿。受影响行数必须为 1，否则整笔准备事务回滚。不得通过伪造历史来源认领草稿；保留原消息、原附件及有序的 `run_attachment_refs`。

### 6.3 测试

- 第一项发送图片后，下一条纯文本队项在满足继承条件时实际自动继承成功。
- 队列项显式引用历史附件成功。
- 不同端点自动继承跳过，不阻塞纯文本队列。
- 跨会话引用附件失败。
- 普通发送或其他队项抢用已绑定新草稿失败；队列项抢用未绑定的普通草稿也必须失败（A17）。伪造历史来源不能绕过，失败后无新增消息/Run、附件原归属不变。
- `run_attachment_refs.source / ordinal` 正确，历史附件仍归属原消息。

### 6.4 涉及文件

- `internal/storage/attachment_repo.go`
- `internal/storage/chat_queue_repo_test.go`
- `internal/services/chat_queue_service_test.go`
- 如现有附件测试覆盖不足，补 `internal/storage/attachment_repo_test.go`

---

## 7. R3：物化后启动失败收敛（Q4）

### 7.1 先判断事务边界，不按函数名猜测

`RunRepo.Prepare` 提交时，`bindChatQueueRun` 原子写入 `started + run_id` 并清空租约。**started 表示已绑定执行记录，不保证模型已被调用。** 旧租约此后不能再用于 `ReleaseClaim`。已证实的是租约失效；后续是否实际越过失败项仍须 A21 注入故障验证。

| 路径 | 可能失败的位置 | 分流依据 |
|---|---|---|
| 普通桌面队列 `Engine.run` | `prepareTaskDirectory`（engine.go:701）在 `prepareRun`（:772）之前 | 确认无绑定且仍持有该租约，才能按准备前失败处理 |
| 已准备入口 `RunPrepared` | 接收已有记录，工作区校验和目录准备在其后（:1008–1018） | 单独核验此入口；不把它当成所有普通发送的必经路径 |
| 共用 `startPrepared` | 带附件时复核工作区、交付附件（:1101–1123） | 可能已绑定；验证 `failUnstartedPreparedRun` 的实际持久化结果 |

### 7.2 防止下一条越过未确认结果

1. 同步 `TryStart` 和后台 worker 从同一个按会话的派发入口进入。读取队头前以短锁登记唯一推进代次；并发入口只登记待唤醒并返回，**不持锁跨预检、Dispatch、取消 RPC 或存储 I/O**，用户暂停/停止不等待慢操作。不同会话独立。
2. 在释放推进权前完成结果登记。正常启动先登记托管 Run；准备失败先核实绑定并完成下表动作。Engine 的前台释放通知只能唤醒，不能越过本次结果核对。旧代次不能清除新代次；合并唤醒后重新读取快照，避免丢掉最后一次通知。
3. 若无法判定，登记“待核对”的会话、队项、Run（如已知）和代次，只允许重新查证/同步终态，不能再次调用模型。该标记是调度约束，不是新 Run 状态。退出前停止认领；重启依据持久绑定、Run 恢复与重启暂停重新核验，不依赖进程内标记或直接放行。

| 持久事实 | Manager 处理（优先于忙碌或可重试错误分类） |
|---|---|
| 未绑定，队项和租约仍匹配 | 才可 `ReleaseClaim`；临时占用退回等待，确定性准入拒绝保留阻塞项和原因。租约已变则重新读，不写他人的认领 |
| 已绑定，启动前失败且终态已持久化 | 保留 `started`、Run、消息、任务证据与附件。建议 `PauseAfterStartedFailure` 在事务内复核会话、队项、Run 及失败终态，按现有 §5.12 只暂停剩余等待项；无剩余不新增暂停，不弹空托盘 |
| 已绑定但终态写入失败、查询失败或绑定矛盾 | 不释放旧租约、不伪造成功/失败、不推进后续。按 §4.2 区分 `terminal_persistence` 和原始启动失败，保留脱敏诊断及既有同步恢复入口；恢复确认后才处理后续。空队列也不制造虚假失败暂停 |

附件交付失败且收尾成功的验收值：`Run.Status=failed`、`FailureCode=run_prepare_failed`、`FailurePhase=prepare`、助手消息 `error`、队项 `started` 且绑定原 Run。不能把错误码写成状态，也不能把终态写入失败当作上述成功收尾。

### 7.3 幂等回放和前台状态

- **复用已有字段**：`internal/storage/chat_queue_models.go:118–124` 已定义 `ChatQueueDispatchResult.Existing`。以此显式表示“返回既有 Run”，不再新增同义的 `Replayed`。区分 `ChatQueueSubmitResult.Existing`（重复入队请求），后者不能证明发生了 Run 回放。
- **信号来源**：普通路径从 `PreparedRun.replayed` 经 Engine、桌面 Runner 的内部返回传递。完全访问路径包括 `sendWithFullAccessSessionInternal` 加会话锁前后两处缓存命中（full_access_service.go:731、777）和 `startFullAccessSessionRunWithControl` 下游回放。保留公开 Wails 方法签名；内部采用带回放标志的结果，均传至 Dispatcher。不得在 Dispatcher 猜测 `done`，也不得竞争消费授权监视器的通道。
- **核实归属**：命中回放后检查会话、请求身份/摘要、队项及 Run 绑定。`RunRepo.Prepare` 的续作回放可在事务中绑定；完全访问缓存命中可能根本没进准备事务。未证明绑定就不能报已启动、不能直接把旧 Run 写给新项；确认未绑定时仅对本次有效认领返回冲突并阻塞，归属不明走待核对。
- **不制造活跃状态**：终态回放不登记新的 `lastQueueRunID`，不重新签发 grant、不伪造活跃通知。仍在运行的回放以实际前台和持久快照为准，最多一次跟踪。同步提交回执也只按通过修订校验的快照接管，防止历史 ID 再次点亮侧栏。

### 7.4 验证与文件

- A8/A21：在已提交、已释放前台但错误未交还 Manager 的窗口启动另一推进者；目标仅一条 Run 和一对消息，错误可查，后续模型/工具调用为 0。覆盖有、无后续等待项及重启。对照准备事务回滚时仍可按有效租约处理。
- A22：注入终态写入失败、查库失败、暂停写失败；故障消失后只核对原记录，不重放，原操作证据不丢。
- A9/A23：普通回放、授权两处缓存和下游回放分别验证活动/终态、匹配/未绑定，断言实际模型、grant 及前台通知次数。
- 存储：`internal/storage/chat_queue_models.go`、`chat_queue_repo.go`、`run_repo.go` 和仓储测试；引擎：`internal/agent/engine.go`、`desktop_chat_runner.go`、`attachment_delivery.go`、`chat_queue_manager.go`、`attachment_review_fixes_test.go`、`internal/agent/chat_queue_manager_test.go`（拟新增）。
- 服务：`internal/services/chat_queue_dispatcher.go`、`full_access_service.go`、`chat_queue_service.go` 及对应测试；前端验证 `frontend/src/stores/conversation.test.ts` 中回放与乱序回执。

---

## 8. R4：带附件插话与取消前预检（Q2）

### 8.1 范围与入口

拟同时覆盖**桌面普通聊天的队列插话**和**普通任务卡片的继续/补充**。只开放原本可续作的 `chat/legacy` 来源和各入口已有动作，不给历史入口新增动作。仍排除 Plan、Goal、后台、调度和对比等特殊模式。插话及补充仍需正文，不把纯附件悄悄改写为“继续”。

| 入口 | 当前缺口 | 计划改动 |
|---|---|---|
| 队列 `SubmitChatInput` | Dispatcher 已传附件，Engine 的 `ordinaryAttachmentRun` 排除任务续作 | 仅为合规桌面续作打开附件准备；保留 `prepareAttachmentTurn`、端点、模型能力、附件快照与 `PinModel` |
| 卡片 `ContinueTask` / `ContinueLegacyTask` | `Composer.fileMode` 排除任务；`sendTask`、store、请求 DTO 和 `RunOptions` 未贯通 | 放开合规任务的文件选择与粘贴；两个请求增加有序 `attachmentIds`，从草稿快照传至准备事务，失败保留草稿，成功仅消费对应快照 |
| 完全访问 | 卡片、队列及授权入口可能走不同分支 | 逐路径核对附件顺序与授权摘要；已激活会话逐 Run 复核并独立签发 grant，首次确认仍走原生前台流程，禁止后台弹窗、沿用旧 grant 或降级 |

续作幂等与 R1 的入队摘要分开处理。`task_continuation_repo.go:25–33` 当前的 `taskRequestDigest` 不含附件。扩展带附件请求时纳入**用户明确提交的有序附件 ID**，不纳入动态继承结果；无附件保持旧摘要兼容。同步更新回放查找、准备事务比对及记录写入；重复请求更换或调换附件须拒绝，不能返回无关旧 Run。

### 8.2 预检、认领、取消的顺序

**提交入口先保护用户暂停。** 现有 `chat_queue_service.go:281–285` 对暂停快照调用 `SetPaused(Force: true)`。若保留主动插话的恢复语义，必须限定为用户新提交的明确意图，以入队时的修订做条件恢复，不能由重复请求或旧快照覆盖刚发生的暂停/停止。暂停与认领的先后以数据库事务为准。

1. **读快照**：记录会话、队列修订、有效队头 ID 和修订、目标 Run、批次与有序附件。生产 Dispatcher 必须提供只读 `ValidateSteer` 或等价能力；缺失时禁止取消，测试替身显式实现。预检不写消息、不交付附件、不创建 grant、不调用模型或工具。
2. **验证确定性限制**：核实目标归属和入口，校验任务来源、核验/熔断限制、附件归属和预算、工作区与模型能力、授权范围、Plan/Goal。区分“当前任务因目标仍运行暂不能认领”和真正硬阻塞；需收尾后才确定的条件留到最终准备事务。明确拒绝时仅在快照仍有效时标记原因，未接收的草稿或已接收的队项附件分别保留，不调用取消。
3. **事务认领**：`ClaimItem` 补充预期队列修订。检查未暂停、活动项无冲突、按真实调度顺序仍为有效队头、队列和队项修订匹配、状态为 `queued`，再写入独占租约与活动指针。失败或冲突丢弃旧预检结果并重读，不能按旧快照取消或阻塞已更新项。普通 `starting` 认领同样检查暂停和队头；`PromoteClaim`、物化前再查有效租约和暂停，失败释放自己的预留。
4. **精确取消**：认领后，以会话级短临界区协调暂停、用户停止与取消意图提交。再次核对租约、队头、未暂停及 Engine 当前目标 ID；检查通过才提交一次针对该 ID 的取消意图。暂停/停止先提交则原流程不得发起取消，已发出的取消不能撤销；不持数据库事务或短锁等待慢 RPC。目标已自然结束则无需取消；同批前序 Run 只等待，不误停；无关 Run 按目标改变处理。
5. **最终复核**：等待目标实际释放，重新核对任务修订、允许动作、工作区、附件与权限，再由 `RunRepo.Prepare` 原子绑定。已知硬阻塞不能退为新任务绕过；自动关联确无可用任务或用户明确选择新任务时，按原规则处理。预检通过后发生漂移仍须拒绝并解释，不能承诺预检后永远不会失败。

### 8.3 验证与文件

- A6、A7、A15：正文加截图、卡片继续/补充、legacy 原有入口、无任务回退、重复请求、附件换序、任务阻塞、会话授权有效/撤回/漂移及特殊模式拒绝。区分授权撤回自身的停止和插话发起的取消。
- A19、A20：分别在预检、认领及取消意图提交前设置屏障，穿插暂停、编辑、删除或重排。旧结果不产生取消；编辑后按新版本重检。另测同目标连续插话及取消已提交后再暂停。
- 引擎及存储：`internal/agent/engine.go`、`desktop_chat_runner.go`、`chat_queue_manager.go`，`internal/storage/chat_queue_repo.go`、`task_continuation_repo.go`、`run_repo.go`。
- 服务及前端：`internal/services/chat_queue_dispatcher.go`、`chat_queue_service.go`、`conversation_task_service.go`、`full_access_service.go`；`frontend/src/components/Composer.vue`、`ChatQueueBar.vue`、`frontend/src/stores/conversation.ts`，同步 Wails 绑定及对应测试。

---

## 9. R5：插话等待超时与撤回（Q3）

### 9.1 根因

`interrupting` 状态等待目标 Run 释放前台时没有独立期限。8 秒超时只作用于 `CancelTarget` 调用，不保证目标 Run 已退出。用户无法编辑、移动或删除 `interrupting` 队项。

### 9.2 以认领为单位计时

`writeChatQueueOrder`（`internal/storage/chat_queue_repo.go:969–976`）会写回所有等待项的 `updated_at`。**不得用该字段或入队时间推算本次插话等待时长。**

1. 在 `interrupting` 认领成功时，按 `conversationID + itemID + leaseToken` 登记一次独立的单调时钟起点和截止时间（建议 15 秒）。取消 RPC 的 8 秒超时计入总等待时间，不另行续期。追加、重排、重复唤醒、编辑其他项及取消回执不能重置时间。
2. 截止时主动唤醒并重读前台身份和队项；目标已释放按 R4 继续，不误报超时。若仅剩同批前序 Run，结束本次目标计时，转回按批次等待，不将新 Run 当成取消目标。仅原目标仍占位且同一认领有效时执行超时处理。
3. 建议 `BlockInterruptingClaim` 在同一事务检查会话、活动指针、`interrupting`、租约、目标和未绑定 Run。原子转为 `blocked`，写 `steer_target_timeout`，清空本项租约与活动指针。按 §5.12 保护仍存在的等待项；本条仍保留为可见阻塞项，不制造空队列暂停。暂停或释放已生效则旧回调无操作。
4. 升级为 `starting`、释放、暂停、阻塞、删除、会话销毁或停机时清理本次计时；新租约重新起算。重启依靠现有无 Run 认领回退和重启暂停，不续用旧计时器。无法核实租约时禁止发起第二次取消或抢占槽位。

### 9.3 用户出口

建议提示：“等待当前运行停止超时。可删除本条插话，或编辑后继续队列。”仍在交接时可先暂停让未物化租约释放；超时转为阻塞后允许编辑或删除。编辑后回到 `queued`，不自行取消仍在运行的目标，不隐式恢复已暂停队列。删除不撤销已经发出的停止请求，也不回滚工具副作用。不得强杀进程或强制清空 Engine 占用。

### 9.4 测试与文件

- A10、A18：假目标忽略取消。第 0 秒认领，第 5、10、14 秒追加/重排，再推进到第 15 秒；断言一次取消、原认领超时阻塞、后续零调用。覆盖截止前释放、暂停后重领、旧定时器迟到、超时后编辑/删除和重启恢复。
- `internal/agent/chat_queue_manager.go`、`internal/agent/chat_queue_manager_test.go`（拟新增，与 R3 共用）、`internal/storage/chat_queue_repo.go` 及其测试、`internal/services/chat_queue_service.go`、`frontend/src/stores/chatQueue.ts`、`frontend/src/components/ChatQueueBar.vue`。

---

## 10. R6：后台对账与事件缓存回收（Q6）

### 10.1 三处失效条件

`frontend/src/stores/conversation.ts` 的 `isRunReconcileActive` 要求会话正在查看（:1639–1644），`selectConversation` 又会取消上一会话回查（:1332）。即使放宽前一条件，已取消的任务也不会恢复。`frontend/src/composables/runReconciler.ts` 的常规回查最多 8 次（:21–22、122–125），长任务还可能在次数耗尽后才漏收终态。

### 10.2 将身份维护与视图缓存分开

| 情况 | 计划行为 |
|---|---|
| 从 A 切到 B，或在后台接管 A | 不再无条件 `cancel(previousId)`。有有效 Run 时保留/转交轻量回查，只释放 A 的详细渲染缓存。是否正在查看只决定渲染，不决定身份有效性 |
| 等待响应或前台换轮 | 以 `conversationId + runId + messageId + reconcileToken` 匹配；每次异步返回重新验证。新 Run 替换旧回查，每会话最多一个在途查询；迟到结果不得清理新 Run |
| 常规 8 次退避耗尽 | 经 `onExhausted` 转低频对账（建议可见时每 60 秒一次），保留手动重查；合并唤醒、限制并发，不无限高频重试或直接放弃。窗口隐藏暂停定时，恢复可见时立即核对仍有效的身份 |
| 服务端空闲或活跃身份变化 | `IsGenerating` 只表示会话忙闲，不是指定 Run 的终态。结合新鲜队列快照及原助手消息状态核对；必要时只读 `ListMessages`，不向当前 B 写入 A 的历史。仅凭查不到或接口失败不能宣告完成 |
| 收到终态、会话删除或 store 销毁 | 对匹配身份调用既有 `finishMessage` 与指标收尾，清理本轮标记、定时器和临时缓存。删除/销毁直接取消相关资源并使旧回包失效。后台失败静默退避，不写全局错误横幅 |

### 10.3 未认领事件的预算

- `unclaimedQueueEvents` 继续限制 256 桶、每桶 160 条；按 `MEMORY_BUDGETS.earlyEvents.maxBytes` 设置全局估算字节预算（基线 1 MiB），单事件超限在建桶前拒绝。按最旧桶淘汰，明确这是缓存估算值而非进程内存上界。
- 每桶首次入缓存后建议 60 秒过期，不靠持续追加无限延长。插入、读取与低频清扫均处理过期；回放、淘汰、终态、删除、销毁都扣减对应字节，空缓存停止定时。`onScopeDispose` 清除残留计时与订阅。
- 过期或被截断的增量不能当作完整消息；接管时用服务端消息/进度快照补齐。仍保留本轮正常早到事件的有序回放和终态去重。

### 10.4 测试与文件

- A11、A12、A24、A25：覆盖后台直接接管、A→B 切换后 A 漏收终态、超过 8 次后才结束、隐藏再显示、旧回包碰上新 Run、超大单事件及全局淘汰。使用假时钟验证最长等待和清理后计时器数量，不要求切回 A。
- `frontend/src/stores/conversation.ts`、`frontend/src/composables/runReconciler.ts`、`frontend/src/composables/memoryBudget.ts` 及各自的 `.test.ts`。

---

## 11. R7：暂停幂等与特殊模式回归（Q7）

### 11.1 区分“仍有等待项”和“本次实际改变”

- 同一事务先校验调用方携带的修订，再按真实状态判断是否写入。`SetPaused`、`PauseIfWaiting`、`PauseForFailure` 覆盖手动、用户停止、运行失败三条路径。相同状态和原因且无其他变化时，不更新 `updated_at` 或 `revision`，也不发布虚假变更；有效状态/原因变更才增版。失败收尾不得覆盖已生效的用户停止决定。
- `SetPaused(false)` 还需检查是否真实重置了 `blocked` 项；恢复带来队项变更时正常增版，不能因暂停布尔值相同而短路。旧版本写入仍应返回冲突，不用幂等判断跳过 CAS。
- 两个自动暂停入口只在有非终态等待项时设置暂停。`PauseForFailure` 已返回 `(bool, error)`，维持签名；事务内独立查询等待项，布尔值表示 `hasWaiting`，不能把 `RowsAffected()==0` 等同于无等待项。用快照修订区分是否需通知，Manager 不得因已暂停未写入而继续派发。
- A13：逐一验证同原因重复、原因变化、无等待、已暂停但有等待、旧修订冲突，以及恢复确实修改阻塞项时的版号和通知次数。
- A16：将“同一请求重试”与“用户主动发新消息”分开。基线 `chat_queue_repo.go:141–163` 先清 `restart` 再查重复请求；拟将幂等判定前置，同载荷重试仅回读，不清暂停、不触发隐式派发。真正新提交才按既有规则处理重启暂停。

### 11.2 特殊模式只补回归

Q7b 原先的绕过结论不成立：`Composer.submitQueue` 另有 `queueEnabled` 守卫。A14 对 Plan 细化、Goal 活跃、对比等实际禁用组合，分别模拟忙时 Enter、Ctrl/Cmd+Enter 和按钮操作，断言普通 `SubmitChatInput` 调用为 0；既有专用入口、提示和禁用行为保持不变。不因此放宽后端准入。

### 11.3 涉及文件

- `internal/storage/chat_queue_repo.go`、`internal/storage/chat_queue_repo_test.go`、`internal/services/chat_queue_service_test.go`、`internal/agent/chat_queue_manager.go`、`internal/agent/chat_queue_manager_test.go`（拟新增，与 R3 共用）。
- `frontend/src/components/Composer.queue.test.ts`、`frontend/src/components/Composer.test.ts` 或对应模式测试。

---

## 12. 接口与契约变更清单

下表为计划，不是新增工程规则。字段名以实施时生成的绑定为准；状态决策归领域层，事务和 SQL 仅在 storage，Service 负责编排与 DTO。

| 位置 | 拟议变更 | 兼容与约束 |
|---|---|---|
| 队列编辑详情 | `ChatQueueItemDTO` 回填两档位；`ChatQueueItemDetailDTO` 补 `queueRevision` | 详情、附件及队列修订在同一读事务取得，编辑开始即冻结版本 |
| `UpdateChatQueueItemInput` | 增补两个显式设置标记，透传到仓储 | 旧客户端空串不清空；正文编辑保留原摘要及未改字段 |
| `TaskContinueRequest`、`LegacyTaskContinueRequest` | 可选有序 `attachmentIds` | 无附件兼容原续作摘要；带附件时同请求换序不回放 |
| `ChatQueueDispatchResult.Existing` | 复用现有字段，贯通普通与完全访问内部回放 | 区分入队重复与 Run 回放，不改变公开发送返回值，不读取已被消费的通道 |
| `PauseAfterStartedFailure` | 建议新增的仓储操作 | 核实已绑定身份与真实终态，条件暂停，不重入队 |
| `ValidateSteer`、`ClaimItem`、`PromoteClaim` | 生产路径先预检；认领和升级校验暂停、版本、队头、租约 | 校验不可用不取消；同改测试替身和调用方 |
| `BlockInterruptingClaim` | 按租约阻塞超时项，补充中文原因 | 不撤销已发取消、不抢占前台；迟到回调无效 |
| 三个暂停入口 | 幂等写；`PauseForFailure` 保持原签名 | 仍有等待项与本次写入分别判断，重置阻塞项属于有效变更 |
| `chat_queue_changed` | 不修改既有事件字段 | 提交后经 eventbus 通知，不携带正文、路径、授权材料，不进诊断轨迹 |
| 数据库 schema | 优先复用现有结构 | 需要持久化新增事实时评审并追加迁移，不改已应用迁移 |

涉及 Service 签名或 DTO 变更时，在仓库根执行 `wails3 generate bindings -ts -d frontend/bindings ./...`，检查生成差异并同步 `frontend/src/api/index.ts` 和调用方。禁止手改生成目录。

---

## 13. 验收矩阵

以下均为**待验收标准**。R0 记录基线，R1–R7 用对应场景验证修改，R8 汇总实际证据。原有 A1–A16 保留编号；A17–A26 为本次复核新增。

| ID | 工作包 | 场景 | 通过标准 |
|---|---|---|---|
| A1 | R1 | 编辑 `strict/high` 队项 | 只改正文，详情、实际档位和附件顺序不变；并发编辑使用各自原始修订，过期者不能覆盖 |
| A2 | R1 | 原请求重试 | 原载荷命中同项、不重发、不回滚编辑；同 ID 变载荷返回 `request_conflict` |
| A3 | R2 | 历史附件自动继承 | 同端点且满足条件的近期图片进入纯文本下一轮，引用为 `inherited`；不符合筛选条件则跳过 |
| A4 | R2 | 显式引用历史附件 | 同会话已发送附件可引用、原消息归属不变，跨会话拒绝 |
| A5 | R2 | 新草稿抢用 | 普通发送和其他队项不能抢用已绑定草稿，原队项仍可认领 |
| A6 | R4 | 带截图插话及任务卡片续作 | 插话只停原目标并以 `supplement` 接续；卡片继续/补充及 legacy 原入口传入正确有序附件；换附件重试不回放旧 Run |
| A7 | R4 | 插话预检拒绝 | 确定的任务阻塞、附件不兼容或授权无效时，插话发起取消次数为 0，输入和附件可恢复 |
| A8 | R3 | 准备提交后附件交付失败 | 一条 Run、助手消息和队项满足 §7.2 的分字段断言；只有剩余项才新增失败暂停，重启不重放 |
| A9 | R3 | 普通任务回放 | 有效绑定回读原身份，不重跑；历史终态不会通过事件或同步回执重新激活前台 |
| A10 | R5 | 插话等待超时 | 单次认领满 15 秒且原目标未退出，转可编辑/删除的阻塞状态，不强占、不二次取消 |
| A11 | R6 | 后台直接接管后漏收终态 | 无需选中会话即收敛；旧回包不清新 Run，不影响其他会话 |
| A12 | R6 | 事件缓存压力 | TTL 过期、超大单事件拒收、全局预算淘汰、回放与销毁均正确计数；必要时补查快照 |
| A13 | R7 | 三条暂停路径 | 同状态同原因无增版；真实原因变化或重置阻塞项正常增版；重复失败暂停仍正确返回有无等待项 |
| A14 | R7 | 特殊模式回归 | 禁用普通队列时，忙时按键和点击均不调用普通提交；专用交互不变 |
| A15 | R4 | 完全访问 | 每个实际新 Run 独立复核并签发 grant，过期/撤回/漂移不降级、不后台弹确认 |
| A16 | R8 | 重启与后续意图区分 | 仅重启：未绑定认领退回，非空队列重启暂停，零自动执行。重试原请求：仅回读、不恢复；主动提交新 `auto`：仅解除 `restart`，可执行项按原序派发；手动/停止暂停不因新提交解除，旧授权不恢复，已绑定 Run 不重复物化 |
| A17 | R2 | 队列项认领无归属普通草稿 | 拒绝并整体回滚，草稿归属、消息与 Run 数均不变 |
| A18 | R5 | 插话等待期间持续入队/重排 | 原截止时间不变；暂停释放后重新认领计时独立，旧回调不影响新租约 |
| A19 | R4 | 预检期间暂停 | 暂停先提交，旧入队快照不能强制恢复，旧预检不得认领、取消或派发；若已认领但取消意图未提交，失效租约不得再取消 |
| A20 | R4 | 预检期间编辑或移走队头 | 旧结果失效，按新版本/新队头重检；不误取消、不误阻塞 |
| A21 | R3 | 物化后失败与并发推进 | 在前台释放而结果未确认时触发同步提交和 worker；待核对及失败暂停期间，后续模型和工具调用均为 0 |
| A22 | R3 | 已绑定 Run 的终态写入失败 | 记录终态持久化异常，保持待核对；仅重查/同步原记录，不伪造终态、不重放、不静默继续 |
| A23 | R3 | 完全访问幂等回放 | 覆盖加锁前后两次缓存命中及下游回放。不重复启动、授权或冒充活跃；未绑定不能直接报成功 |
| A24 | R6 | 运行中从 A 切到 B，A 丢失 done | 不切回即可清除 A 的运行标记，B 消息及状态不被覆盖，仍有其他 Run 的项目继续显示运行中 |
| A25 | R6 | 长任务耗尽 8 次回查后漏终态 | 低频对账仍能确认终态；隐藏再显示可恢复，终态/销毁后不残留计时器 |
| A26 | R1 | 旧前端编辑正文传两个空串 | 未带设置标记时保留原审批与推理配置；显式修改只影响选定字段 |

---

## 14. R8：测试、门禁与桌面验收

### 14.1 开发期针对性验证

以下命令按仓库根目录书写。先用 `go test -list` 核实名单，尤其是名称不含 `Attachment` 的 `TestStartPreparedDeliveryFailureFinalizesRunAndMessage`。新增并发、回放及续作用例若不匹配筛选式，单独指定完整名称，不以包退出成功代替实际命中。

```text
go test ./internal/agent -list "ChatQueue|ForegroundReservation|Attachment|StartPreparedDeliveryFailure"
go test ./internal/agent -run "^TestStartPreparedDeliveryFailureFinalizesRunAndMessage$" -count=1 -v
go test ./internal/services -run "^TestChatQueue(RestartPausedSubmitAutoResumes|ModelFailureDoesNotPauseEmptyQueue|FailurePausesRemainingItemsOnly)$" -count=1 -v
go test ./internal/storage -run "ChatQueue|Attachment|TaskContinuation" -count=1
go test ./internal/agent -run "ChatQueue|ForegroundReservation|Attachment|StartPreparedDeliveryFailure" -count=1
go test ./internal/services -run "ChatQueue|ContinueTask|ContinueLegacyTask|FullAccess" -count=1
go test ./internal/app ./internal/trajectory -run "ChatQueue" -count=1
pnpm --dir frontend exec vitest run ChatQueueBar chatQueue Composer conversation.test runReconciler memoryBudget
```

并发用例用同步屏障控制时序并重复运行；具备 CGO 和适配工具链时补跑 `go test -race ./internal/agent ./internal/storage ./internal/services -run "ChatQueue|ForegroundReservation" -count=1`。不支持则写明未执行原因，重复普通测试不能称为 Race 检测。

### 14.2 每次提交前的全量门禁

```text
gofmt -l internal cmd main.go
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
```

按 §9.1、§11.3，**每次提交前**均须基于对应待提交内容满足全量门禁，`gofmt -l` 无输出；涉及平台代码时另运行 `scripts/build.sh` 并检查所有目标平台。按 §9.3 记录基线、目录、实际命令、退出码、命中用例和结果摘要。未运行、未命中、失败、通过分别记录。

### 14.3 原生 Windows 桌面验收

- 连续发送、编辑、暂停、删除、恢复；单条模型异常不弹空托盘，多条失败只暂停后续。复查手动暂停与仅重启、重启后主动发送的差异。
- 近期图片继承、历史显式引用、带图插话与任务卡片补充；覆盖长输出、工具审批、Shell 执行时取消及超时撤回，已执行修改不回滚。
- 会话切换、长任务、窗口隐藏/恢复、侧栏及项目联动；核对等待提示、可点击与键盘行为。故障注入与自然交互分开记录。
- 授权有效、撤回、漂移及进程重启。记录构建标识、步骤、预期、实际和脱敏证据；无法运行原生窗口时明确标记未验收。

---

## 15. 建议原子提交拆分

以下为建议，不表示已执行提交：

1. `fix: 保留队列编辑时的执行参数`（R1，跨 Service/前端同一行为）
2. `fix(storage): 修复历史附件认领归属校验`（R2）
3. `fix(agent): 收敛队列物化后启动失败状态`（R3）
4. `fix(agent): 支持普通任务续作附件并增加插话预检`（R4）
5. `fix(agent): 为插话等待增加超时阻塞与撤回`（R5）
6. `fix(frontend): 修复后台运行对账与事件缓存回收`（R6）
7. `fix(storage): 幂等化队列暂停修订号`（R7 后端部分）
8. `test(frontend): 补充特殊模式队列入口回归`（R7 测试部分）
9. `docs(doc): 同步队列审计修复与验收结果`（设计文档、审计报告状态）

R0 的反例随对应修复提交，不单独提交失败基线；每次提交前执行 §14.2，不能只在最后一次执行。若需调整工程规则，先评审，按 §11.2 单独提交。

---

## 16. 发布与回退

- **发布条件**：R0–R8 证据齐备、A1–A26 逐项通过、全量门禁及原生窗口验收通过；无未解释的在途认领、待核对终态或授权回归。不得仅凭已有四条基线用例决定发布。
- **回退原则**：保留 `0056` 队列表、已绑定 Run、消息、附件与证据；不重放已物化项。确认回退版本可识别阻塞状态、保留暂停和队列附件，不能证明兼容时先停止派发，不直接降级。需变更持久结构只能追加迁移，不直接改用户库。

---

## 17. 当前状态

2026-12-31 已按本计划完成 R0–R7 的实现与自动化回归，未新增数据库迁移，复用 `0056` 的队项、租约和 Run 绑定。主要落地项：

- R1：队列详情回填推理/审批档位，编辑使用详情快照的双修订；旧客户端空串不再清空档位，原请求重试只回读。
- R2：附件按 `new / explicit / inherited` 来源校验归属；队列项不能抢用未绑定普通草稿或其他队项的新草稿。
- R3：派发按会话代次互斥；物化后失败核实原 Run 终态，终态不明停止派发；普通与完全访问显式传递回放标志，终态回放不重新点亮前台。
- R4：普通 `chat/legacy` 续作贯通有序附件；插话取消前执行只读预检，暂停、编辑或移走队头会使旧预检失效。
- R5：插话按租约独立计时 15 秒，超时原子阻塞当前项并暂停后续；旧计时器不影响新租约。
- R6：后台 Run 身份对账不依赖当前选中会话，8 次退避后转 60 秒低频恢复；未认领事件增加 60 秒 TTL、单事件上限和全局 1 MiB 预算。
- R7：暂停同状态同原因不增版，失败收尾不覆盖用户停止；重启暂停只由新提交解除，原请求重试不清除；补 Plan/Goal/对比模式普通队列入口回归。

自动化证据：

- `gofmt -l internal cmd main.go`：无输出。
- `go build ./...`、`go vet ./...`、`go test ./...`：通过。首次全量测试中 `internal/app/TestLoggingDoesNotBlockAppOrReopenAfterClose` 出现一次日志捕获波动，单独复跑与随后全量复跑均通过。
- `pnpm --dir frontend build`：通过。
- `pnpm --dir frontend test`：通过，147 个 Vitest 文件/1104 个用例及 23 个 Node 导航用例全部通过。
- 队列相关定向测试、真实 SQLite 归属/暂停/回放测试及前端队列/对账测试均通过。

未执行或未验收：

- `scripts/build.sh` 六平台打包：当前 Windows 执行环境没有 `bash`，未执行。
- `go test -race ...`：当前环境 `CGO_ENABLED=0` 且未安装 `gcc`，未执行 Race 检测。
- 原生 Windows GUI 的连续发送、附件、取消/超时、会话切换、授权与重启人工验收：未执行，发布前仍须按 §14.3 补验。

---

## 18. 2027-01-01 复审修复与性能收敛

本轮针对复审中发现的语义缺口和过度设计风险做最小修复，不新增数据库迁移、全局锁、缓存层或第二套队列状态机。

### 18.1 正确性修复

- 完全访问证据摘要纳入模型引用、预设、端点、配置版本和推理强度；插话取消前复核会话授权范围，范围漂移时阻止取消和降级执行。
- 任务插话预检允许目标 Run 对应的 `pending / running / waiting_approval` 状态，并保留操作核对、熔断和最终准备事务复核。
- 新入队请求使用带 `v2:` 前缀的原始输入摘要，会话默认模型/预设变化不再改变原请求身份；同 ID 改载荷在当前准入检查前返回 `request_conflict`。旧摘要行继续走兼容路径。
- 阻塞队项不再覆盖已生效的手动暂停或用户停止原因；Manager 仅在队列快照实际变化时发布暂停变更通知。
- 插话超时读库失败时保留原租约的恢复计时，区分“已删除/租约失效”和“暂时不可查”；停机后不再重新注册回调。
- 待对账状态记录具体队项和 Run 身份，不再只保存布尔值后猜测最新已启动项。

### 18.2 复杂度与性能收敛

- 删除只写不读的 `steerCancel` 状态；worker 退出且无在途推进时回收代次和暂停代次。
- 恢复队列时先在 Manager 锁外读取 Engine 前台身份，消除 Manager → Engine 的锁嵌套。
- 新增队列窄状态查询，通知和认领复核不再读取完整队列及附件；终态核对不再无条件重复读取完整快照。
- 空闲首条消息仅在 worker 尚未认领时做有上限的退避等待，忙碌队列立即返回，不增加排队提交延迟。
- 后台 Run 对账改为 `GetRunMessageStatus(conversationId, runId)` 单 Run 窄查询，不再拉取完整消息历史；Wails 绑定已重新生成。
- 未认领事件在读取时再次检查 TTL，过期事件即使尚未被定时清扫也不会回放。

### 18.3 自动化证据

以下命令均在仓库根目录执行，退出码均为 0：

```text
gofmt -l internal cmd main.go
git diff --check
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
go test ./internal/agent ./internal/services ./internal/storage -run "ChatQueue|FullAccessEvidenceDigest" -count=5 -timeout=240s
go test ./internal/agent -run "TestChatQueueInterruptTimeout|TestFullAccessEvidenceDigestBindsModelScope" -count=20 -timeout=180s
```

结果摘要：

- Go 全量构建、静态检查、测试通过。
- 前端构建通过；147 个 Vitest 文件/1114 个用例及 23 个 Node 导航用例通过。
- 队列定向 5 轮重复回归通过；计时器与完全访问摘要 20 轮重复回归通过。
- 连续插话测试改为等待最后一条 Run 真实终态，计时器测试使用线程安全假时钟并等待异步 worker 建立新租约，消除已发现的时序抖动。

### 18.4 仍未执行或未验收

- Race 检测：`CGO_ENABLED=0` 且环境无 `gcc`，未执行。
- `scripts/build.sh` 六平台打包：环境无 `bash`，未执行；本轮未新增平台专用代码。
- 原生 Windows GUI 人工验收：未执行，发布前仍须按 §14.3 补验。
- 本轮修复与验证记录随对应 Git 提交入库；未执行推送。
