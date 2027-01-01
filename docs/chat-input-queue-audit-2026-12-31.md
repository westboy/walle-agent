# 对话队列与立即插话｜审计复核报告
复核日期：2026-12-31　｜　Git 基线：`275360525eb2`（规则提交 `f20cf833`）　｜　依据：[工程契约](../.rule/engineering-contract.md) §5.12。文中行号对应此基线。

> 配套文档：[修复计划与 A1–A26 验收矩阵](chat-input-queue-repair-plan-2026-12-31.md)。本次增补的是源码复核和修复约束，原审计实验见 §5，补跑的既有用例见 §6。修复建议不是已实施结果。

## 1. 发布判断

最近修复的“模型失败后弹出空队列”通过专项验证，无证据要求回退该提交。整个队列功能仍建议暂缓发布：优先解决编辑丢失配置、历史附件认领、带附件续作准入，以及已创建 Run 但尚未启动时失败的处理。不能据此断言实际发生过越权、附件删除或用户消息丢失。

证据分层：流程测试＝运行仓库已有自动化用例；SQL 实验＝取源码原 SQL，在内存 SQLite 最小表上验证数据变化，不调用完整 Go 服务；源码判定＝核对可达路径和分支；条件风险＝还需要注入故障或模拟时序才能确认最终表现。优先级是本报告建议，不等于线上发生率。

| 原审计项 | 复核判定 | 证据与处置 |
| --- | --- | --- |
| 1 历史附件 | 条件成立，并非有历史就失败 | SQL＋源码；P0 |
| 2 插话带附件 | 实际解析为续作且携带附件时被拒 | 源码；P0 |
| 3 插话等待 | 缺少自动等待上限；暂停可释放租约 | 源码；P1 |
| 4 准备后失败 | 旧租约已失效；后续误派发有风险 | SQL＋源码；P0 |
| 5 编辑档位 | 两项被清空；原请求重试冲突推论不成立 | SQL＋源码；P0 |
| 6 后台状态与缓存 | 回查和回收条件存在缺口，未证明永久卡死 | 源码；P1 |
| 7a 暂停修订 | 重复调用会增加修订号 | SQL＋源码；P2 |
| 7b 特殊模式 | 原报告所述前端绕过路径不成立 | 源码反证；保留回归测试 |

## 2. 最近一次修复：失败暂停的实际边界

internal/storage/chat\_queue\_repo.go:641–668 的 PauseForFailure 仅在存在 queued、interrupting、starting 或 blocked 项时写暂停。frontend/src/components/ChatQueueBar.vue:92–93 要求存在等待项或 feedback；单独 paused 不再触发托盘。操作反馈仍可单独显示，不能将其误判为空暂停回归。

internal/services/chat\_queue\_service\_test.go:524、567 的 TestChatQueueModelFailureDoesNotPauseEmptyQueue 和 TestChatQueueFailurePausesRemainingItemsOnly 各重复 5 次，10 次均通过。验证范围是模型执行失败后的空队列及剩余项保护，不包含附件交付失败、旧版本遗留暂停状态或所有竞争时序。

## 3. 建议发布前解决的四项问题

### Q5｜编辑正文覆盖执行参数

frontend/src/components/ChatQueueBar.vue:151–156、177–178 把 reasoningEffort 和 approvalMode 初始化为空再提交；internal/services/chat\_queue\_service.go:51–68、420–423 未从详情中恢复原值；internal/storage/chat\_queue\_repo.go:338–341 直接覆盖。SQL 实验：原 strict / high，按现有编辑载荷保存后为两个空字符串。已证实原设置丢失，实际审批是否放宽取决于后续默认值，不能写成已经越权。

修复与验收：正文编辑只更新用户确实改动的字段，在服务端保留未提交的档位；区分未设置和主动清空。用 strict / high、带附件的队项只改正文，重查详情并核对最终 Run 的执行参数、附件顺序和授权标识。

纠正：chat\_queue\_repo.go:47–72、126–150 用原提交摘要比对请求。编辑不重算摘要时，完全相同的原始请求仍可匹配；同 ID 改载荷才可能冲突。不要直接重算覆盖原摘要。应分别验证原请求重试不重复派发、不覆盖编辑，以及变更载荷复用原 ID 被拒绝。

兼容性要求（R1，A1、A2、A26）：旧客户端发送空串不代表主动清空；建议用显式设置标记。编辑开始时固定队列与队项两份修订，过期保存不能覆盖他人修改或释放附件。更换载荷复用原请求 ID 的服务错误码为 `request_conflict`。

### Q1｜历史附件被按新草稿归属校验

internal/storage/chat\_queue\_repo.go:1061–1075 只为新草稿写入队项归属。internal/storage/attachment\_repo.go:440–465 在判断来源前统一比较 ownerQueueID 和 queueItemID。SQL 实验：Q1 认领 A 后读回 (M1, ep, 空)，与 Q2 不相等，进入该判断会返回 ErrNotFound。该结论针对实际传进认领流程的历史引用。

internal/agent/attachments.go:197、262–310 会按端点、文件大小、工作区绑定、图片能力及上下文预算筛选历史候选；engine.go:552–566 只传最终引用。近期有附件不等于本轮一定继承。

修复与验收（R2，A3–A5、A17）：普通发送的新草稿必须未绑定队项；队列发送的新草稿必须精确归属本队项。读取与更新使用一致的排他条件，队列不能认领未绑定的普通草稿。显式历史引用核验同会话和已发送状态，继承还要经过端点、近期回合与预算等筛选，不改变原消息归属。

### Q2｜带附件的插话与任务续作准入不一致

internal/services/chat\_queue\_dispatcher.go:46–82、86–133 可同时传入 continuation 和附件。internal/agent/engine.go:552–580 要求普通附件路径的 TaskContinuation 为空，否则有附件便报“附件仅支持普通对话”。仅在实际建立续作时成立；作为新任务、无可续任务或原任务已结束的路径不能一概而论。Composer.vue:1060 还单独限制无正文插话。

范围（R4，A6、A7、A15）：拟同时支持合规的队列插话与普通任务卡片续作。`Composer.vue:558` 排除任务附件，`conversation_task_service.go:194–235` 未贯通附件，`task_continuation_repo.go:25–33` 的续作摘要不含附件。需补齐入口、授权与有序附件幂等，不放宽特殊模式限制，也不重算 Q5 的原入队摘要。

并发风险（A19、A20）：`internal/storage/chat_queue_repo.go:672–705` 的认领未复核暂停、有效队头及预检快照的队列修订。只增加只读预检仍不够；需在认领事务内重新校验，再按有效租约与目标 ID 提交取消意图。暂停/编辑先提交时，不采纳旧预检。此为拟议流程的防护要求，尚无并发复现结果。

### Q4｜队项绑定后出错，不能再靠原租约阻塞

internal/storage/run\_repo.go:357–360 和 chat\_queue\_repo.go:855–874 在准备事务中绑定 Run 并清空租约。SQL 实验：租约 L 绑定 R 后读到 (started, 空, R)，旧租约匹配数为 0。实际 transitionClaim 在 chat\_queue\_repo.go:746–747 就会返回 ErrQueueState，并非必然执行 UPDATE 后才发现 0 行。

internal/agent/engine.go:1008–1016、1105–1122 存在工作区核验及附件交付等失败分支，部分会显式记录失败。chat\_queue\_manager.go:497–539 只在派发成功时登记上一 Run，普通拒绝分支仍按旧租约释放，失败后记录告警。因此有后续项未按预期暂停的风险；不等于所有错误记录都丢失。未注入该故障验证下一项是否实际启动。

入口区分：普通 `Engine.run` 的目录准备（:701）早于 `prepareRun`（:772），不能一概认作物化后失败。已准备入口和共用 `startPrepared` 的后续失败需按实际绑定另判。附件交付失败且收尾成功时，`Run.Status=failed`、`FailureCode=run_prepare_failed`、`FailurePhase=prepare`、助手消息 `error`，队项保留 `started` 及原 Run ID。

修复与验收：按是否已绑定 Run 分流。已绑定则按 itemID 和 runID 核对持久终态，保留原消息、证据与附件归属，有剩余项才暂停；不可直接退回待执行重放。注入准备提交后附件交付失败，断言 R 只有一条、错误可见、后续模型调用数为 0、重启不重放。

回放另判：run\_repo.go:278–285 与 engine.go:776–781 的幂等回放不重跑模型是正确行为。Dispatcher 返回旧 ID 后可能发布活跃通知，需构造同请求命中历史终态的流程测试，未证实为正常提交必现缺陷。

复核补充（R3，A8、A9、A21–A23）：前台释放可能早于 Manager 确认失败。`TryStart` 与 worker 应共用每会话推进保护，终态未确认时禁止自动继续。完全访问的 `sendWithFullAccessSessionInternal` 返回值不含 `done`，且 `full_access_service.go:731–737、777–795` 有两处缓存回放。建议贯通现有 `ChatQueueDispatchResult.Existing` 并核实绑定。后续抢先派发、回放误激活尚待独立故障注入。

## 4. 状态机、前端与并发加固

### Q3｜插话等待目标释放没有独立期限

internal/agent/chat\_queue\_manager.go:413–418、448–459 的 8 秒只作用于取消调用。若前台始终是原目标，调度器继续等待；chat\_queue\_repo.go:324、384、467 禁止直接编辑、移动或删除 interrupting。原审计漏掉 manager:266–271、302–308：暂停后调度器可释放尚未物化的交接租约。建议超时后显示等待对象并允许安全撤回，绝不强占仍在写入的槽位。用忽略取消的假工具验证等待、暂停、撤回和迟到结束。

计时约束（R5，A10、A18）：`writeChatQueueOrder`（`chat_queue_repo.go:969–976`）会刷新等待项的 `updated_at`，不能据此推算认领起点。建议按会话、队项和本次租约独立计时，15 秒为拟议阈值。重排不能续期，释放后旧回调不得影响新租约。

### Q6｜后台漏收终态与未认领事件缓存

frontend/src/stores/conversation.ts:396–426、532–559 可接管非当前会话，1639–1647 的回查却只接受当前会话。后台漏收 done 后可能留下运行标记，尚未验证其他刷新是否能清除。358–385 有 256 桶、每桶 160 条及估算字节预算，没有时间过期；超大单事件在空桶时仍可能被加入。不能把预算乘积当作实测内存或严格上限。

补充（R6，A11、A12、A24、A25）：切换会话还会调用 `runReconciler.cancel(previousId)`（`conversation.ts:1332`），常规回查最多 8 次（`runReconciler.ts:21–22`）。仅移除当前会话条件不足以恢复已撤销或耗尽的回查。须验证切走后继续轻量对账、长任务低频恢复、旧结果不污染新会话，以及超大单事件、全局预算和 TTL 回收。

### Q7｜重复暂停会写新版本；特殊模式绕过不成立

internal/storage/chat\_queue\_repo.go:626–628、655–657 在有等待项时未判断状态是否已相同。对同一等待项连续执行两次 run\_failed 暂停 SQL，修订号从 1 到 2 再到 3，两次各影响 1 行。可导致旧修订被拒，但没有复现真实按钮冲突。建议同状态同原因不增版，原因变化时才增版；保留“仍处于暂停”和“本次是否改变”的语义区别。

补充（R7，A13）：手动 `SetPaused`（`chat_queue_repo.go:570–608`）也要检查相同状态、原因及实际队项变化。恢复重置阻塞项属于有效变化。`PauseForFailure` 的“仍有等待项”不能用“本次是否写入”替代。手动路径为源码核对，前述 SQL 实验只针对失败暂停。

**暂停与重试的两个待验证边界（A16、A19）**：普通 `auto` 提交在检查请求是否重复之前清除 `restart` 暂停（`chat_queue_repo.go:141–163`）；插话提交可依据入队返回的暂停快照强制恢复（`chat_queue_service.go:281–285`）。复核只确认了调用顺序，未实测重复请求恢复执行或并发覆盖用户暂停。修复计划将原请求回读、新消息提交和暂停先提交分别验收。

反证：frontend/src/components/Composer.vue:1132 虽因 sending 进入提交分支，但 1055 会在 queueEnabled 为假时立即返回；465–466 排除了计划、对比、细化、Goal 等状态。撤回“忙时直接绕过普通聊天限制”的结论。另测这些模式下 Enter 和点击是否有正确反馈；本判断不代表所有后端入口都已审计。

## 5. 原审计验证记录与复跑方法

| 目录 | 命令或实验 | 原审计结果 |
| --- | --- | --- |
| 仓库根 | go test ./internal/storage ./internal/agent ./internal/services -run &#34;ChatQueue\|Attachment\|ForegroundReservation&#34; -count=1 | 三个包通过 |
| 仓库根 | go test ./internal/services -run &#34;TestChatQueue(ModelFailureDoesNotPauseEmptyQueue\|FailurePausesRemainingItemsOnly)$&#34; -count=5 -v | 两场景各 5 次通过 |
| frontend | pnpm exec vitest run ChatQueueBar chatQueue ComposerQueue conversation.test | 实际命中 3 文件，54 项通过 |
| frontend | pnpm exec vitest run Composer | 8 文件，71 项通过 |
| 内存 SQLite | 提取 chat\_queue\_repo.go 第 338、655、869 行及 attachment\_repo.go 第 441、464 行起的原 SQL | 四类数据库行为见 Q5、Q7、Q4、Q1 |

实验只使用临时内存表和合成数据，未写用户数据库。最小表只包含 SQL 涉及的列，不覆盖完整迁移、外键、服务校验或并发调度。原审计未新增业务测试、未运行全量门禁、Go -race 或 Windows GUI；此前报告中的测试数字不作为本轮证据。

## 6. 本次文档复核补跑的基线

下列命令在仓库根目录执行，Git 基线 `275360525eb2`，退出码均为 0。原审计的组合筛选不匹配 `TestStartPreparedDeliveryFailureFinalizesRunAndMessage`，此次单独运行，不追改 §5 的历史结果。

```text
go test ./internal/agent -run "^TestStartPreparedDeliveryFailureFinalizesRunAndMessage$" -count=1 -v
go test ./internal/services -run "^TestChatQueue(RestartPausedSubmitAutoResumes|ModelFailureDoesNotPauseEmptyQueue|FailurePausesRemainingItemsOnly)$" -count=1 -v
```

| 命中用例 | 结果 | 能证明的范围 |
|---|---|---|
| `TestStartPreparedDeliveryFailureFinalizesRunAndMessage` | 通过 | 已准备 Run 在交付失败后的 Run、助手消息收尾；不含队列绑定、后续派发或终态写入故障 |
| `TestChatQueueRestartPausedSubmitAutoResumes` | 通过 | 重启暂停后用户主动发送的恢复路径；不代表允许仅因重启自动执行 |
| `TestChatQueueModelFailureDoesNotPauseEmptyQueue` | 通过 | 单条模型失败无剩余项时不新增失败暂停 |
| `TestChatQueueFailurePausesRemainingItemsOnly` | 通过 | 模型失败保护已有等待项，不等于覆盖物化后、模型启动前的错误 |

建议顺序：R0 固化基线和反例 → R1/Q5 与 R2/Q1 → R3/Q4 → R4/Q2 → R5/Q3 → R6/Q6 → R7/Q7 → R8 验收。每次提交前满足工程契约 §9.1、§11.3。此次未新增业务测试、未运行全量门禁、Race 或原生 Windows 验收，四个基线通过不等于 A1–A26 已通过。

---

## 7. 2027-01-01 复审问题闭环

本轮复读实际代码后，确认并修复了以下问题；详细实施和验证证据见[修复计划 §18](chat-input-queue-repair-plan-2026-12-31.md#18-2027-01-01-复审修复与性能收敛)。

| 复审问题 | 状态 | 闭环方式 |
|---|---|---|
| 完全访问授权摘要未绑定模型/端点/推理范围 | 已修复 | 摘要纳入模型引用、预设、端点、配置版本和推理强度；插话取消前做范围复核 |
| 运行中任务插话被预检误拒绝 | 已修复 | 允许目标 Run 对应的 pending/running/waiting_approval，并保留操作核对与最终事务复核 |
| 原请求重试被当前状态或默认配置漂移拦截 | 已修复 | 新请求使用 v2 原始输入摘要并在准入前幂等回读；旧摘要保持兼容 |
| 阻塞写入覆盖手动/用户停止暂停原因 | 已修复 | 暂停原因按已有用户决定优先保留，Manager 仅在实际变化时通知 |
| 插话超时读库失败后永久失去恢复计时 | 已修复 | 暂时错误按原租约重试，确定性失效才停止计时，停机阻止重新注册 |
| Manager 冗余状态、锁嵌套和模糊对账 | 已收敛 | 删除无效 map，回收临时代次，锁外读取前台，对账绑定具体队项/Run |
| 重复快照、10ms 轮询和完整消息历史对账 | 已优化 | 窄状态查询、有界退避、单 Run 消息状态查询 |
| 未认领事件读取未检查 TTL | 已修复 | drain 时再次校验 expiresAt |
| 连续插话/计时器测试时序抖动 | 已修复 | 等待真实终态和异步计时器建立，假时钟加并发同步 |

本轮还确认：未发现明确的 Go 互斥锁循环等待；修复未新增全局锁、缓存中间件、数据库迁移或独立重试框架。原有完全访问回执在全局锁内落库的跨会话等待风险仍属于既有实现，本轮未扩大改动范围。

自动化门禁与重复回归均通过；Race、六平台打包和原生 Windows GUI 人工验收仍未执行，不得据本节标记为发布验收完成。
