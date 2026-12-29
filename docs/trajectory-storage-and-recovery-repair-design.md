# 诊断轨迹、思考持久化与启动恢复修复设计

> 状态：已实施。恢复预筛、`0055` 尝试索引、诊断白名单、thinking 单一有序写入与 fallback、显式维护命令和 retention 分批清理已落地；`0056` 时间索引仍为发布门禁，未在历史清理前加入自动迁移链。
>
> 编写日期：2026-12-29。
>
> 适用基线：当前工作区 `main@508e6fac8726` 及现有未提交改动；数据库已应用迁移至 `0054`。实施时须逐文件合并当前工作树，不回退或覆盖既有改动。
>
> 规则依据：[工程契约 §4](../.rule/engineering-contract.md#4-错误处理契约)、[§5](../.rule/engineering-contract.md#5-存储契约)、[§6](../.rule/engineering-contract.md#6-事件契约前后端宪法)、[§7](../.rule/engineering-contract.md#7-wails-应用契约)、[§8](../.rule/engineering-contract.md#8-测试契约)、[§9](../.rule/engineering-contract.md#9-静态检查与完成标准)、[§10](../.rule/engineering-contract.md#10-安全红线契约)。
>
> 相关设计：[启动性能优化](startup-performance-design.md)、[对话进度与工具批次](conversation-progress-design.md)、[日志与诊断](logging-design.md)、[Run 可靠性修复](run-reliability-repair-plan.md)、[存储瞬时故障修复](storage-reliability-hardening-plan.md)、[M7 会话任务](m7-work-items.md)。

---

## 1. 结论与范围

本方案处理三个相互关联但可以独立交付的问题：

1. **启动恢复把已永久失效的历史替代候选当成有效候选处理**，导致每次启动重复加载任务事实，并全表扫描尝试表。
2. **`run_events` 实际承担了消息日志职责**，逐 token 持久化 `delta/thinking`，同时还记录了大量已有业务表的事件。
3. **thinking 存在重复写入**：有序进度、raw `message_parts`、`run_events` 三份并存；展示降级时 raw 副本可能是唯一完整内容，不能简单删除。

推荐目标：

```text
瞬时流：内存 / eventbus / SSE
  ↓
展示事实：message_parts + message_progress_parts
  - 正文
  - 有序 thinking 块
  - 工具批次
  - thinking_fallback（仅降级时）
  ↓
诊断轨迹：run_events
  - tool_call / tool_result
  - error / interrupt
  - subagent_start / subagent_end
  - model_retry / model_failover
  - usage / done
  - 90 天保留
  ↓
业务审计：runs / task operations / attempts / resolutions / usage
  - 不参与诊断保留清理
```

实施顺序：

1. **第一批**：修恢复候选前置过滤、加 attempts 索引、补回归测试。
2. **第二批**：recorder 改白名单；thinking 改为单一有序写入，失败时写内部 fallback 片段。
3. **第三批**：提供显式维护命令，备份后分批清理历史瞬时轨迹和精确重复 raw thinking。
4. **第四批**：清理完成后加 `run_events(created_at,id)` 索引，retention 改为每批最多 500 条。
5. **第五批**：大工具输出外置压缩、诊断 span 化、单 Run 上限。

### 1.1 非目标

- 不新增 `reasoning_events` 表。
- 不把每个 token 作为长期业务记录持久化。
- 不删除有序 thinking 业务片段。
- 不在启动迁移中执行数百万行历史删除。
- 不自动清理缺少消息副本的旧 Run。
- 不把 raw thinking 全部当重复数据删除。
- 不改变任务结算政策，不让 SQL 预筛取代领域政策最终裁决。
- 不新增用户可见失败码、StreamEvent 字段或 Wails DTO 字段。
- 不把 thinking 写入应用日志、摘要、错误事件或模型上下文。
- 不在启动时执行 `VACUUM`。

---

## 2. 只读证据基线

以下数据来自 `2026-12-29T12:38:29Z` 对本地 `~/.walle/walle.db` 的同一只读事务快照。应用仍在写入，行数会继续变化；这些数字用于说明规模，不作为代码不变量。

### 2.1 启动恢复

| 项目 | 快照值 |
|---|---:|
| `conversation_task_attempts` | 23,144 |
| 当前恢复候选 | 52 |
| 成功结果不早于匹配失败 | 45 |
| 有更早失败、但缺少有效 attempt 身份 | 7 |
| 加入必要前置条件后的候选 | **0** |

当前候选查询位于 `internal/storage/task_completion_repo.go:563-605`。它只核对任务、工具、状态、工作项、路径和 scope，没有核对：

- 失败结果修订是否早于成功结果修订；
- 成功和失败是否都有有效 attempt；
- attempt 的 operation、Run、scope、工作区身份是否匹配；
- 任务工作区路径和身份是否非空。

每个候选随后执行：

```text
queryTask
  → scanTaskOperation
  → settleAutomaticSupersessions
  → loadTaskSettlementFacts
  → 查询全部 operations / attempts / resolutions
```

`loadTaskSettlementFacts` 的 attempts 查询位于 `internal/storage/task_settlement_policy.go:113-118`。当前执行计划为：

```text
SCAN a USING INDEX sqlite_autoindex_conversation_task_attempts_1
SEARCH o USING INDEX sqlite_autoindex_conversation_task_operations_1 (id=?)
SEARCH r USING INDEX sqlite_autoindex_runs_1 (id=?)
USE TEMP B-TREE FOR ORDER BY
```

因此 52 个候选会反复扫描整张 attempts 表。只读重放中，收紧后的候选 SQL 在当前快照返回 0 行，耗时约 184 ms；原始候选查询约 100 ms。该结果证明主要成本不在候选枚举，而在候选后续的事实加载。

### 2.2 `run_events`

| 类型 | 行数 |
|---|---:|
| `thinking` | 5,175,829 |
| `delta` | 275,294 |
| `tool_result` | 70,000 |
| `tool_call` | 69,926 |
| `conversation_task_changed` | 52,806 |
| `usage` | 38,955 |
| 其他 | 6,690 |
| **总计** | **5,689,500** |

`thinking + delta` 共 5,451,123 行，占全部轨迹 **95.81%**。

当前 recorder 是黑名单，只排除：

```text
run_metrics
conversation_progress_changed
conversation_observability_changed
run_file_changed
```

见 `internal/trajectory/recorder.go:76-103`。因此 `conversation_task_changed`、`work_items_changed`、`plan_changed`、`full_access_changed` 等业务通知仍会进入轨迹。

### 2.3 thinking 副本

| 类型 | 消息数 | raw 行数 | raw 字节 |
|---|---:|---:|---:|
| raw 与有序 thinking 完全一致 | 938 | 1,048 | 49,263,129 |
| 两者都有但内容不同 | 50 | 52 | 2,150,427 |
| 只有 raw thinking | 38 | 38 | 721,213 |
| 只有有序 thinking | 4 | 0 | 0 |

代码确认存在三份写入：

1. `conversationProgress.thinking()` → `AppendProgressThinking`：`internal/agent/conversation_progress.go:195-260`
2. `runStream.flush()` → raw `PartThinking`：`internal/agent/run_stream.go:199-207`
3. `EventThinking` → recorder：`internal/agent/run_stream.go:370-378`

### 2.4 旧轨迹保护边界

| 项目 | 快照值 |
|---|---:|
| 含 `thinking/delta` 的 Run | 981 |
| 其中有序进度 Run | 902 |
| 无序进度或旧数据 Run | 79 |
| 无序进度 Run 的瞬时事件 | 141,822 |
| 无序进度且无 assistant text part 的 Run | 68 |
| 这些 Run 的瞬时事件 | 83,057 |

因此不能按“凡 `thinking/delta` 皆重复”删除。自动清理必须证明消息片段已覆盖对应内容；无法证明的旧 Run 默认保留。

---

## 3. 根因与设计原则

### 3.1 根因

1. **恢复候选查询过宽**：把政策永远不可能接受的旧记录送入事实加载阶段。
2. **N+1 事实加载**：同一任务多个候选重复加载 operations、attempts、resolutions。
3. **attempts 缺少 operation 索引**：事实查询从 attempts 全表扫描，再 JOIN operations。
4. **recorder 使用黑名单**：新事件类型默认落库，轨迹职责持续膨胀。
5. **thinking 双写**：有序进度存在时仍无条件写 raw thinking。
6. **retention 单次整表删除**：没有时间索引，扫描 569 万行；超时后整批回滚。

### 3.2 原则

- **业务事实与诊断分离**：`run_events` 缺失、过期或清理不得影响消息、任务、操作审计和恢复资格。
- **单一 canonical writer**：正常 thinking 只写有序进度；raw 仅保留旧数据兼容。
- **失败兜底不伪造成功**：ordered thinking 失败时保留完整内容，但不能把失败写成成功 seal。
- **SQL 预筛只做必要条件**：最终结算仍由 `workitem.DecideTaskSettlement` 在事务内裁决。
- **先止血、后清理**：先停止新增瞬时事件，再清理历史数据。
- **破坏性操作显式执行**：历史删除不进启动迁移，默认 dry-run，必须先备份。
- **日志只记元数据**：候选数、跳过数、事实加载数、耗时、字节数和错误类型可记；thinking 正文、工具参数、用户内容不可记。
- **不新增并行状态机**：复用现有 progress、message parts、task recovery 和 trajectory repo。

---

## 4. 目标架构

### 4.1 存储职责

| 存储 | 职责 | 不承担 |
|---|---|---|
| `message_parts` | 正文、有序 thinking、降级 `thinking_fallback` | 逐 token 诊断事件 |
| `message_progress_parts` | 片段身份、顺序、修订、seal、thinking 标记 | 工具原始参数/输出 |
| `message_progress_calls` | 工具批次状态、结果引用、修订 | 完整工具详情 |
| `run_events` | 工具调用/结果、错误、中断、重试、子代理、usage、done | 正文/思考 delta、业务刷新通知 |
| `conversation_task_operations` | 操作意图与结果回执 | 诊断轨迹 |
| `conversation_task_attempts` | 尝试身份、Run、任务修订、时间 | 90 天清理 |
| `conversation_task_operation_resolutions` | 结果与结算决议历史 | 诊断轨迹 |
| `model_usage_attempts` | 实际请求计量 | 诊断轨迹 |

### 4.2 诊断事件白名单

recorder 只记录以下事件：

```text
tool_call
tool_result
error
interrupt
subagent_start
subagent_end
model_retry
model_failover
usage
done
```

明确不记录：

```text
delta
thinking
run_metrics
conversation_progress_changed
conversation_observability_changed
conversation_task_changed
work_items_changed
run_file_changed
full_access_changed
full_access_session_changed
conversation_title_changed
plan_changed
context_compression_status
goal_progress
task_notify
artifact_created / artifact_updated
rag_document_status / rag_import_status
plugin_changed
未知新事件
```

`OmitDiagnostics` 语义保持不变：显式保护载荷仍被忽略；`UsagePayload` 继续作为安全元数据例外允许记录。完全访问不得统一省略工具详情。

### 4.3 thinking 展示状态

```text
progress == nil
  → 旧 raw thinking 路径不变

progress != nil 且 ordered 写入成功
  → 只写有序 thinking
  → seal=true
  → 不写 raw，不写 run_events

progress != nil 且 ordered 部分写入后失败
  → 停止后续实时 ordered 写入
  → 模型输出边界用完整文本做一次重叠重放
  → 成功则补齐并 seal
  → 仍失败则写 thinking_fallback，保持 part 未 seal

progress != nil 且从未写入 ordered
  → 边界重试一次
  → 仍失败则写 thinking_fallback
```

`thinking_fallback` 是内部 `message_parts.type`，不是新 StreamEvent，不进入模型上下文；读取有序进度时，仅当对应 thinking part 尚未 seal 才用 fallback 文本覆盖展示。ordered 一旦成功 seal，fallback 自动退居后台，不重复展示。

---

## 5. 第一批：修启动恢复

### 5.1 收紧候选查询

修改 `internal/storage/task_completion_repo.go` 的 `reconcileAutomaticSupersessions`。

候选查询必须增加以下**必要条件**：

1. 成功和失败均为 `file_write`。
2. 成功 `status='succeeded'` 且 `evidence_stale=0`。
3. 失败 `status='failed'`、`not_started=1`、`accepted_failure=0`、`superseded=0`、`conflict_version=''`、`evidence_stale=0`。
4. 同任务、同非空工作项、同非空 scope、同目标路径；SQL 预筛只做 `lower` 相等，领域政策再做完整规范化。
5. 任务来源为 `chat/legacy`。
6. 任务 `workspace_path` 和 `workspace_identity` 非空。
7. 成功和失败的 `scope = task.workspace_path`。
8. 成功结果修订严格大于失败结果修订，且两者均大于 0。
9. 成功和失败的最新结果决议分别为 `succeeded/failed`，且决议修订等于操作结果修订。
10. 成功和失败都有有效 attempt：
    - `resolution.attempt_id` 优先，空时回退 `operation.attempt_id`；
    - attempt 存在；
    - `attempt.operation_id = operation.id`；
    - `attempt.run_id = operation.run_id`；
    - attempt 对应 Run 的 `workspace_identity = task.workspace_identity`；
    - `attempt.task_revision > 0`。

**注意：`conversation_task_attempts` 没有 `scope` 列。** 当前事实查询中的 attempt scope 来自 `COALESCE(o.scope,'')`。因此预筛应核对 `o.scope/t.workspace_path`，不能写 `a.scope`。

建议 SQL（已在当前快照只读重放返回 0 行）：

```sql
SELECT o.id, o.task_id
FROM conversation_task_operations o
JOIN conversation_tasks t ON t.id = o.task_id
WHERE o.tool_name = 'file_write'
  AND o.status = 'succeeded'
  AND o.evidence_stale = 0
  AND t.source IN ('chat', 'legacy')
  AND t.workspace_path <> ''
  AND t.workspace_identity <> ''
  AND o.scope = t.workspace_path
  AND EXISTS (
    SELECT 1
    FROM conversation_task_operation_resolutions sr
    WHERE sr.operation_id = o.id
      AND sr.decision = 'succeeded'
      AND sr.task_revision = (
        SELECT MAX(x.task_revision)
        FROM conversation_task_operation_resolutions x
        WHERE x.operation_id = o.id
      )
      AND sr.task_revision > 0
      AND EXISTS (
        SELECT 1
        FROM conversation_task_attempts a
        JOIN runs r ON r.id = a.run_id
        WHERE a.id = COALESCE(NULLIF(sr.attempt_id, ''), o.attempt_id)
          AND a.operation_id = o.id
          AND a.run_id = o.run_id
          AND r.workspace_identity = t.workspace_identity
          AND a.task_revision > 0
      )
      AND EXISTS (
        SELECT 1
        FROM conversation_task_operations f
        JOIN conversation_task_operation_resolutions fr ON fr.operation_id = f.id
        WHERE f.task_id = o.task_id
          AND f.tool_name = 'file_write'
          AND f.status = 'failed'
          AND f.not_started = 1
          AND f.accepted_failure = 0
          AND f.superseded = 0
          AND f.conflict_version = ''
          AND f.evidence_stale = 0
          AND f.work_item_id <> ''
          AND f.work_item_id = o.work_item_id
          AND f.target_path <> ''
          AND lower(f.target_path) = lower(o.target_path)
          AND f.scope = t.workspace_path
          AND fr.decision = 'failed'
          AND fr.task_revision = (
            SELECT MAX(y.task_revision)
            FROM conversation_task_operation_resolutions y
            WHERE y.operation_id = f.id
          )
          AND fr.task_revision > 0
          AND fr.task_revision < sr.task_revision
          AND EXISTS (
            SELECT 1
            FROM conversation_task_attempts a
            JOIN runs r ON r.id = a.run_id
            WHERE a.id = COALESCE(NULLIF(fr.attempt_id, ''), f.attempt_id)
              AND a.operation_id = f.id
              AND a.run_id = f.run_id
              AND r.workspace_identity = t.workspace_identity
              AND a.task_revision > 0
          )
      )
  )
ORDER BY (
  SELECT MAX(r.task_revision)
  FROM conversation_task_operation_resolutions r
  WHERE r.operation_id = o.id
), o.id;
```

该查询只做必要条件预筛，不实现“首个合格成功”等完整领域政策；`settleAutomaticSupersessions` 和 `DecideTaskSettlement` 仍是最终权威。同一最高修订存在多条决议时，SQL 可能保留额外候选，但不会放宽政策；最终仍按决议时间和领域规则裁决。

### 5.2 跳过原因只做统计，不改业务状态

`legacy_unverifiable` 只作为日志/报告中的跳过原因，不新增数据库列，不修改操作状态，不写 `superseded`，不推断历史关系。

建议报告结构：

```go
type TaskRecoveryReport struct {
    RecoveredTasks                 int64
    SupersessionCandidates         int
    SupersessionEligible           int
    SupersessionSettled            int
    SupersessionRevisionOrderSkip  int
    SupersessionLegacyUnverifiable int
    SupersessionFactLoads          int
    SupersessionErrors             int
    SupersessionDuration           time.Duration
}
```

为兼容现有调用，可保留 `RecoverInterrupted(ctx) (int64, error)`，新增 `RecoverInterruptedWithReport(ctx) (TaskRecoveryReport, error)` 供 `internal/app` 使用。

如果详细跳过原因统计需要额外全表扫描，则只记录 `candidate_count/eligible_count/skipped_count`，不得为了日志重新加载完整任务事实。

### 5.3 逐候选事务隔离

当前 `recoverTaskMaintenance` 把所有候选放在一个事务中；首个候选错误会回滚整批。改为：

1. 用只读查询取得严格过滤后的候选 ID。
2. 候选枚举本身不加载任务事实。
3. 每个候选独立调用 `recoverTaskMaintenance`，独立事务、独立提交。
4. 单候选失败记录安全错误类型和 SQLite 数值码，继续后续候选。
5. 上下文取消时停止后续候选。
6. 重复启动按现有政策幂等结算，不重复递增任务修订。

伪代码：

```go
func (r *ConversationTaskRepo) reconcileAutomaticSupersessions(
    ctx context.Context,
    policy TaskPolicy,
    now time.Time,
) (TaskRecoveryReport, error) {
    candidates, err := listEligibleSupersessionCandidates(ctx, r.db)
    if err != nil {
        return TaskRecoveryReport{}, err
    }

    report := TaskRecoveryReport{SupersessionEligible: len(candidates)}
    var firstErr error
    for _, candidate := range candidates {
        if err := ctx.Err(); err != nil {
            return report, err
        }
        err := r.recoverTaskMaintenance(ctx, func(ctx context.Context, tx *sql.Tx) error {
            task, err := queryTask(ctx, tx, `t.id=?`, candidate.TaskID)
            if err != nil {
                return err
            }
            operation, err := scanTaskOperation(tx.QueryRowContext(ctx,
                `SELECT `+taskOperationColumns+taskOperationJoin+` WHERE o.id=?`,
                candidate.OperationID))
            if err != nil {
                return err
            }
            report.SupersessionFactLoads++
            settled, err := settleAutomaticSupersessions(ctx, tx, policy, task, *operation, now)
            if err != nil {
                return err
            }
            if settled {
                report.SupersessionSettled++
            }
            return nil
        })
        if err != nil {
            report.SupersessionErrors++
            if firstErr == nil {
                firstErr = fmt.Errorf("reconcile supersession %s: %w", candidate.OperationID, err)
            }
        }
    }
    return report, firstErr
}
```

实际实现应避免在事务闭包内修改 report 时产生歧义；可在事务成功后根据返回值更新统计。

### 5.4 attempts 索引

新增迁移 `0055_task_attempt_operation_created.sql`：

```sql
-- 尝试事实按操作读取，避免恢复和结算时全表扫描。
-- 契约状态：追加迁移，应用后冻结；禁止修改已应用迁移。
CREATE INDEX idx_task_attempts_operation_created
ON conversation_task_attempts(operation_id, created_at, id);
```

同步把 `loadTaskSettlementFacts` 的 attempts 查询改为从任务操作驱动：

```sql
SELECT a.id, a.operation_id, a.run_id, a.task_revision,
       COALESCE(r.workspace_identity, ''),
       COALESCE(o.scope, ''),
       a.not_started,
       COALESCE(a.conflict_version, ''),
       a.created_at
FROM conversation_task_operations o
JOIN conversation_task_attempts a ON a.operation_id = o.id
JOIN runs r ON r.id = a.run_id
WHERE o.task_id = ?
ORDER BY a.created_at, a.id;
```

验收时用 `EXPLAIN QUERY PLAN` 确认：

- 不再出现 `SCAN conversation_task_attempts`；
- 出现 `SEARCH a USING INDEX idx_task_attempts_operation_created (operation_id=?)`；
- 允许仍有临时 B-tree 排序，但不能以全表扫描替代 operation 驱动。

### 5.5 启动日志

在 `internal/app/app.go` 的 `recoverInterrupted` 中记录一条结构化事件：

```text
task.reconcile_supersessions
  candidate_count=52
  eligible_count=0
  settled_count=0
  revision_order_skip=45
  legacy_unverifiable=7
  fact_load_count=0
  error_count=0
  duration_ms=...
```

只记录计数、耗时、受控 ID 和脱敏错误类型；不记录任务正文、路径、thinking 或工具参数。

### 5.6 第一批测试

新增或扩展：

- `internal/storage/task_supersession_recovery_test.go`
- `internal/workitem/operation_settlement_integration_test.go`
- `internal/storage/recovery_isolation_test.go`
- `internal/storage/task_operation_attempt_migration_test.go`

必须覆盖：

| 场景 | 期望 |
|---|---|
| 成功修订早于失败 | 预筛排除，事实加载 0 |
| 成功修订晚于失败但 attempt 为空 | 预筛排除，标记 `legacy_unverifiable` |
| resolution attempt 为空、operation attempt 有效 | 允许进入领域裁决 |
| attempt operation 不匹配 | 排除 |
| attempt Run 不匹配 | 排除 |
| scope 与任务工作区不一致 | 排除 |
| Run workspace identity 不匹配 | 排除 |
| 合法历史失败后成功 | 正常补结算，重复启动幂等 |
| 首个候选注入冲突 | 后续候选仍处理 |
| 迁移后查询计划 | 不全表扫描 attempts |

---

## 6. 第二批：阻止轨迹继续增长

### 6.1 recorder 改白名单

修改 `internal/trajectory/recorder.go`：

```go
func shouldRecordDiagnosticEvent(t events.EventType) bool {
    switch t {
    case events.EventToolCall,
         events.EventToolResult,
         events.EventError,
         events.EventInterrupt,
         events.EventSubagentStart,
         events.EventSubagentEnd,
         events.EventModelRetry,
         events.EventModelFailover,
         events.EventUsage,
         events.EventDone:
        return true
    default:
        return false
    }
}
```

`record` 先执行白名单，再执行 `OmitDiagnostics`：

```go
if !shouldRecordDiagnosticEvent(ev.Type) {
    return
}
if ev.OmitDiagnostics {
    if _, safeUsage := ev.Payload.(events.UsagePayload); ev.Type != events.EventUsage || !safeUsage {
        return
    }
}
```

约束：

- 不修改 `internal/events/stream_event.go`。
- 不重新生成 Wails 绑定。
- `EventThinking`、`EventDelta` 仍实时下发前端，只是 recorder 不落库。
- 未知事件默认不记录；新增诊断事件必须显式加入白名单并补测试。
- 工具参数、结果、退出码、耗时和 stderr 的既有脱敏与保留规则不变。

### 6.2 recorder 测试

更新 `internal/trajectory/recorder_test.go`：

- `delta/thinking` 不落库。
- 业务通知事件不落库。
- 白名单工具、错误、中断、子代理、重试、failover、usage、done 正常落库。
- 未知事件不落库。
- `OmitDiagnostics` 工具载荷仍忽略，usage 元数据仍记录。
- 完全访问工具详情仍记录并脱敏明确凭据。
- Stop 仍排空已接收的白名单事件。

---

## 7. 第二批：thinking 单一写入与降级兜底

### 7.1 存储层补齐 thinking 重叠重放

当前 `AppendProgressThinking` 在 `input.Offset < len(existing)` 时，只接受完全落在已有范围内的重放；如果完整文本比已有前缀长，会返回 `sealed_update/content_mismatch`，无法补齐部分写入后的后缀。

修改 `internal/storage/message_progress_write.go`，使其与正文重放语义一致：

1. 校验重叠前缀逐字节一致。
2. 如果完整文本超出已有前缀，且 part 未 seal，则追加缺少的后缀。
3. 如果 seal 文本比 existing 短，返回 `sealed_update`。
4. 如果 part 已 seal 且尝试扩展，返回 `sealed_update`。
5. 重叠内容不一致仍返回 `content_mismatch`。
6. 偏移出现无法证明的缺口仍返回 `offset_gap`。

伪代码：

```go
existingLen := int64(len(existing))
end := input.Offset + int64(len(input.Text))

switch {
case input.Offset < existingLen:
    overlapEnd := min(end, existingLen)
    overlapLen := overlapEnd - input.Offset
    if overlapLen < 0 || existing[input.Offset:overlapEnd] != input.Text[:overlapLen] {
        return nil, progressConflictContentMismatch(...)
    }
    if end > existingLen {
        if p.Sealed {
            return nil, progressConflictSealedUpdate(...)
        }
        suffix := input.Text[existingLen-input.Offset:]
        if err := insertProgressMessagePart(ctx, tx, owner.MessageID, input.PartID, PartThinking, suffix); err != nil {
            return nil, err
        }
        changed = true
    }
    if input.Seal && end < existingLen {
        return nil, progressConflictSealedUpdate(...)
    }
case input.Offset > existingLen:
    return nil, progressConflictOffsetGap(...)
case input.Text != "":
    // existing == offset，正常追加
}
```

这样模型输出边界可以用 `Offset=0 + 完整文本 + Seal=true` 安全重放，补齐已经提交的前缀。空文本 seal 继续沿用现有精确语义：只有偏移等于已有长度且 part 未 seal 时才允许封口，其他情况返回类型化冲突。

### 7.2 新增内部 `thinking_fallback` 片段类型

在 `internal/storage/models.go` 增加：

```go
PartThinkingFallback = "thinking_fallback" // 展示降级兜底，不进入模型上下文
```

在 `MessageRepo` 增加 `AppendThinkingFallback`：

- 输入：owner、thinking part ID、完整文本。
- 校验 part 存在、`is_thinking=1`、尚未 seal。
- 同一 part 已有相同 fallback 时幂等返回。
- 已有不同 fallback 时返回类型化冲突。
- 写入 `message_parts(type='thinking_fallback', progress_part_id=partID)`。
- 递增消息进度修订和对应 thinking part 的修订，并返回 `ProgressCommit`，供前端刷新。
- 不修改 `message_progress_parts.sealed`，避免伪造成功。

修改 `loadProgressPositions`：

- 额外聚合该 part 的 `thinking_fallback` 文本。
- 当 `part.IsThinking && !part.Sealed && fallback != ""` 时，DTO 的 `Thinking` 使用 fallback 完整文本。
- 当 part 已 seal 时，仍使用正常 ordered thinking，fallback 不覆盖。

修改 `sealProgressText`：

- 只 seal 正文，不自动 seal thinking。
- thinking 只能由 `AppendProgressThinking(... Seal=true)` 成功封口。
- 防止后续正文或工具批次把降级 thinking 误标为完整。

该设计不需要新增表、列、StreamEvent、DTO 字段或 Wails 绑定。旧版本会忽略未知 `message_parts.type`；数据仍保留，但旧版本可能只能看到部分 ordered thinking。

### 7.3 agent 层状态与边界重试

扩展 `progressThinking`：

```go
type progressThinking struct {
    id              string
    displayed       strings.Builder
    full            strings.Builder
    offset          int64
    sealed          bool
    degraded        bool
    fallbackAttempt bool
}
```

`thinking()` 同时维护 `displayed` 和 `full`。`completeThinkingLocked` 在模型输出边界执行：

1. 用聚合 reasoning 修正 `full`；只有聚合结果以已显示文本为前缀时才替换，否则保留流式文本并记录降级。
2. 未降级：正常 `AppendProgressThinking(Offset=offset, Text=full[offset:], Seal=true)`。
3. 已降级或 seal 失败：用 `Offset=0, Text=full, Seal=true` 做一次边界重放。
4. 重放成功：更新 offset、seal，发布进度修订。
5. 重放仍失败：调用 `AppendThinkingFallback(partID, full)`，保持未 seal，Run 继续。
6. 同一 part 只尝试一次 fallback，重复 `completeAssistant` 不重复写。

`flushThinkingLocked` 失败时不再直接把 thinking 标为 sealed；它只标记 degraded 并保留 offset，等待边界重试。

### 7.4 `runStream.flush()` 去掉常规 raw thinking

修改 `internal/agent/run_stream.go:188-209`：

```go
if s.thinkBuf.Len() > 0 {
    if s.config.progress == nil {
        content := s.thinkBuf.String()
        if err := s.config.appendPart(&storage.MessagePart{
            Type: storage.PartThinking, Content: content,
        }); err != nil {
            if s.config.onDisplayFailure != nil {
                s.config.onDisplayFailure(err)
            }
        }
    }
    s.thinkBuf.Reset()
}
```

即：

- `progress == nil`：保持旧 raw thinking 路径。
- `progress != nil`：周期 flush 不再写 raw thinking。
- 降级兜底统一由 `conversationProgress` 在模型输出边界写 `thinking_fallback`。

### 7.5 thinking 测试

新增或扩展：

- `internal/storage/message_progress_test.go`
- `internal/agent/conversation_progress_test.go`
- `internal/agent/run_stream_test.go`（如不存在则新建）
- `internal/services/conversation_progress_test.go`

| 场景 | 期望 |
|---|---|
| 正常有序 thinking | 无 raw `PartThinking`，无 `run_events.thinking` |
| 部分有序写入后瞬时失败 | 边界完整重放补齐并 seal |
| 边界重放仍失败 | 写 `thinking_fallback`，part 保持未 seal，Run 正常完成 |
| fallback 重复提交 | 幂等，不重复插入 |
| ordered 后续成功 seal | 读取优先 ordered，fallback 不覆盖 |
| `progress == nil` | 旧 raw thinking 路径不变 |
| 重启后读取 | 正文、thinking、工具批次和修订完整 |
| 模型上下文 | `thinking_fallback` 不进入 `messagesForTurn` |
| 日志 | 不含 thinking 正文，只含 part ID、字节数和错误类型 |

---

## 8. 第三批：历史数据清理

### 8.1 清理原则

- 停止新增 `delta/thinking` 轨迹后再清理。
- 破坏性清理必须是显式维护命令，不能放在启动迁移或普通启动恢复中。
- 默认 dry-run。
- `--apply` 前必须生成一致性备份。
- 按 rowid keyset 分批，每批独立事务。
- 记录 checkpoint，可中断续跑。
- 内容无法证明已备份的 Run 默认保留。
- 不在清理后自动 `VACUUM`。

### 8.2 维护命令

建议在 `cmd/walle` 增加显式子命令：

```text
walle maintenance purge-transient-events [--apply] [--batch-size 2000] [--resume]
walle maintenance purge-raw-thinking [--apply] [--batch-size 500]
```

约束：

- 不传 `--apply` 时只输出 dry-run 报告。
- 直接使用 `storage.Open()` 获取数据目录独占锁并执行必要迁移，不装配完整 App，不启动 GUI、MCP、调度器或恢复流程。
- GUI 正在运行时会因数据目录锁失败而拒绝执行。
- 备份使用 SQLite 一致性备份 API 或 `VACUUM INTO`，不能直接复制主 db 而忽略 WAL。
- checkpoint 存放在数据目录 `maintenance/` 下，原子写入，只包含版本、last_rowid、计数、时间和选择集哈希，不包含事件正文。
- 为支持部分删除后的续跑，checkpoint 同时保存原始 eligible/protected Run ID 选择集（仅受控标识，不含事件正文）。续跑复核选择集哈希、受保护事件、总数、rowid 上界和已删除前缀；若删除已提交但 checkpoint 未写入，则按数据库剩余 eligible 事件对齐进度，而不是要求重新 dry-run。
- 续跑时若选择集哈希变化，或出现新的 `thinking/delta` 事件，停止并要求重新 dry-run，不能沿用旧 checkpoint。

### 8.3 `run_events` 瞬时事件清理

#### 合格 Run 判定

默认只自动删除满足以下条件的 Run：

1. 存在有序 `message_progress`。
2. 从 `run_events` 按 `seq,id` 聚合 `json_extract(payload_json,'$.text')`，与有序正文 `message_parts` 按 `seq,id` 聚合后的 SHA-256 一致；不存在 `delta` 事件时跳过此项。
3. 从 `run_events` 按 `seq,id` 聚合 `thinking` 文本，与有序 thinking `message_parts` 按进度顺序和 `seq,id` 聚合后的 SHA-256 一致；不存在 `thinking` 事件时跳过此项。
4. JSON 解析失败、内容不一致、缺少消息副本或无法归属的 Run 进入保护名单。

当前快照中，902 个有序进度 Run 最多贡献约 530.9 万条候选事件；最终可删除数量以 dry-run 内容校验为准。79 个无序进度 Run 的 141,822 条事件默认全部保留；其中 68 个 Run、83,057 条事件连 assistant text part 都没有，尤其不能删除。

#### 分批删除

使用专用 `*sql.Conn` 和临时合格 Run 表，避免每批重新扫描：

```sql
SELECT rowid, id
FROM run_events
WHERE type IN ('thinking', 'delta')
  AND rowid > ?
  AND run_id IN (SELECT run_id FROM temp.cleanup_eligible_runs)
ORDER BY rowid
LIMIT ?;
```

随后在独立事务中按 rowid 删除：

```sql
DELETE FROM run_events
WHERE rowid IN (?, ?, ..., ?);
```

每批建议 1000～5000 行；单批设置独立超时，失败回滚该批并保留 checkpoint。连续失败达到阈值后停止，不无限重试。

### 8.4 raw thinking 清理

只删除同时满足以下条件的 raw thinking `message_parts`：

- `type='thinking'`；
- `progress_part_id IS NULL`；
- 同消息存在有序 thinking；
- raw 聚合文本与 ordered 聚合文本**完全一致**。

当前快照：

- 可精确清理：938 条消息、1,048 行、49,263,129 字节。
- 内容不同：50 条消息、52 行、2,150,427 字节，保留。
- 只有 raw：38 条消息、38 行、721,213 字节，保留。
- 新写入的 `thinking_fallback` 类型不参与此清理。

清理按消息分批，在 Go 中比较完整文本后再删除 raw part ID；不要仅凭“存在有序 thinking”删除。删除事务内会按消息重新聚合 raw 与 ordered 文本，只有仍完全一致才执行删除。

### 8.5 清理后验证

- `PRAGMA integrity_check` 通过。
- `PRAGMA foreign_key_check` 无新增问题。
- 除精确重复 raw thinking 外，`message_parts` 数量不变。
- 抽样会话的正文、思考、工具批次和操作审计与清理前一致。
- 受保护旧 Run 的 `run_events` 数量不变。
- 工具调用和结果详情仍可查。
- checkpoint 可续跑，重复执行不重复删除。
- 记录 freelist 和数据库文件大小，但不把文件缩小作为成功前提。

---

## 9. 第四批：时间索引与 retention 分批

### 9.1 索引时机

只有在瞬时事件停止新增且历史分批清理完成后，才新增迁移 `0056_run_events_created_at_id.sql`：

```sql
-- 轨迹保留清理按时间范围分批定位。
-- 契约状态：追加迁移，应用后冻结；禁止修改已应用迁移。
CREATE INDEX idx_run_events_created_at_id
ON run_events(created_at, id);
```

不能在第一批就带上该迁移，否则首次升级会把 569 万行扫描成本转移到升级启动。`0056` 是发布门禁：包含它的版本不得在目标数据目录尚未完成历史清理时直接放量；自动升级链无法保证清理先执行时，应暂缓发布 `0056`，不能把未知大表建索引成本转嫁给用户。应在快照副本上基准验证：

- 清理后表规模；
- 建索引耗时；
- 索引后写入延迟；
- 磁盘占用；
- 首次升级启动总耗时。

### 9.2 retention 改为每批 500 条

修改 `internal/storage/trajectory_repo.go`：

```go
type PurgeBatchResult struct {
    Deleted int64
    HasMore bool
}

func (r *TrajectoryRepo) PurgeOlderThanBatch(
    ctx context.Context,
    days int,
    limit int,
) (PurgeBatchResult, error)
```

SQL：

```sql
DELETE FROM run_events
WHERE id IN (
    SELECT id
    FROM run_events
    WHERE created_at < ?
    ORDER BY created_at, id
    LIMIT ?
);
```

`HasMore` 由删除后的同条件 `EXISTS` 查询确定，不能只用 `deleted == limit` 推断。

`internal/app/app.go` 的 `purgeTrajectory` 在现有 5 秒预算内循环：

1. 每批最多 500 条。
2. 每批独立提交。
3. 批间检查上下文和剩余预算。
4. 返回 `deleted/has_more/duration_ms`。
5. 超时保留已提交进度，下次启动继续。
6. 失败只记脱敏诊断，不影响业务状态。

不在启动时执行 `VACUUM`。SQLite 删除后的页面进入 freelist；磁盘回收作为单独离线维护操作评估。

---

## 10. 日志、隐私与安全

- 恢复统计只记录数量、耗时、受控 ID、错误类型和 SQLite 数值码。
- thinking fallback 日志只记录 `part_id`、`committed_bytes`、`fallback_bytes`、`error_type`。
- 不记录 thinking 正文、模型输入输出、用户内容、工具参数/结果、URL、凭据或宿主路径。
- `run_events` 继续保存工具诊断详情，并按现有规则仅脱敏明确凭据。
- 维护命令的备份和 checkpoint 存放在数据目录，使用私有权限，不上传。
- 清理命令必须持数据目录锁，不能与 GUI 同时写库。
- 不在应用日志中输出 checkpoint 全部内容或备份路径细节。

---

## 11. 测试与验收

### 11.1 自动化测试矩阵

| 编号 | 场景 | 通过标准 |
|---|---|---|
| R01 | 52 个历史无效候选快照 | 严格预筛后 eligible=0，fact_load=0 |
| R02 | 成功修订早于失败 | 排除 |
| R03 | 缺少 attempt 身份 | 排除并计为 legacy_unverifiable |
| R04 | resolution attempt 空、operation attempt 有效 | 不被误排除 |
| R05 | operation/Run/scope/workspace 不匹配 | 排除 |
| R06 | 合法历史候选 | 正常结算，重复启动幂等 |
| R07 | 单候选注入冲突 | 后续候选继续，已提交候选不回滚 |
| R08 | attempts 查询计划 | 无全表 SCAN |
| T01 | delta/thinking 实时事件 | 前端仍收到，run_events 不写 |
| T02 | 业务刷新通知 | 不写 run_events |
| T03 | 白名单诊断事件 | 正常写入并脱敏 |
| T04 | 未知事件 | 默认不写 |
| T05 | OmitDiagnostics | 保护载荷忽略，usage 例外保留 |
| H01 | 正常 thinking | 只有 ordered 一份 |
| H02 | 部分写入后失败 | 边界重放补齐并 seal |
| H03 | 边界重放持续失败 | thinking_fallback 完整可读，Run 继续 |
| H04 | fallback 幂等 | 重复调用不重复插入 |
| H05 | ordered 后续 seal | 正常文本优先，fallback 不覆盖 |
| H06 | progress=nil | 旧 raw 路径不变 |
| H07 | 模型上下文 | thinking/fallback 不进入输入 |
| C01 | 瞬时事件 dry-run | 输出 eligible/protected 数量，不删除 |
| C02 | keyset 中断续跑 | checkpoint 恢复，不重复不漏删 |
| C03 | 保护旧 Run | 无消息副本的 Run 不删 |
| C04 | raw thinking 清理 | 只删精确重复 |
| C05 | retention 分批 | 每批≤500，超时不回滚已提交批次 |
| C06 | 迁移升级 | 0055/0056 在事务内应用，失败回滚 |
| S01 | 隐私扫描 | 日志、checkpoint、报告不含 thinking/工具正文/凭据 |

### 11.2 性能验收

在同一设备、同一构建、同一数据库快照副本上：

1. 当前基线至少 20 次暖启动，记录 `startup.begin → recovery_ready` 中位数和 P95。
2. 第一批改造后至少 20 次暖启动。
3. 目标：当前快照下 `recovery_ready` P95 ≤ 300 ms；若其他恢复模块成为瓶颈，分别报告，不能把本模块达标等同整体达标。
4. 记录候选查询、事实加载次数、attempts 扫描行数和恢复阶段耗时。
5. 对清理命令记录每批 p50/p95/max、总耗时、锁等待、checkpoint 和失败回滚。
6. 对 1000 次工具调用记录 `run_events` 增长量，验证不随 token 数线性增长。
7. 对 1000 次 thinking 增量记录 `message_parts` 和 `run_events` 增长量，验证正常路径无 raw 副本、无 thinking 轨迹行。

### 11.3 Windows 原生验收

按工程契约 §8.4、§8.5 使用原生 EXE、真实 SQLite、临时 `WALLE_DATA_DIR` 和本地模拟模型验证：

- 正常流式思考、正文、工具批次和重启恢复。
- thinking 部分写入失败、边界重试、持续失败 fallback。
- 旧消息、无轨迹消息、无有序进度旧 Run。
- 轨迹清理后正文、思考、工具批次和操作审计不变。
- 1000 次工具调用和长思考场景的数据库增长。
- 清理命令持锁、dry-run、备份、中断续跑和重复执行。
- 完全访问下工具详情仍可查，日志无 thinking 正文和凭据。

### 11.4 工程验证

实施代码后按工程契约 §9.1 执行：

```sh
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
```

涉及平台相关代码时补 `scripts/build.sh`。验证汇报必须包含实际命令、执行目录、退出码和结果摘要。

---

## 12. 回滚与风险

| 风险 | 缓解 | 回滚 |
|---|---|---|
| 预筛误排除合法历史候选 | 只加必要条件；领域政策最终裁决；shadow 对比旧查询 | 回退候选 SQL，保留索引 |
| 逐候选事务导致部分结算 | 幂等写入；下次启动重新枚举；单候选独立提交 | 回退为整批事务，但保留预筛 |
| recorder 白名单漏掉重要诊断 | 新事件显式评审；未知默认拒绝；工具/错误/重试测试 | 回退白名单，但立即停止 delta/thinking |
| thinking fallback 与 ordered 不一致 | fallback 只在未 seal 时覆盖；ordered seal 后优先；完整文本重放 | 回退 agent 写入逻辑，保留 fallback 数据 |
| `thinking_fallback` 旧版本不识别 | 旧版本忽略未知 type；新版本从 progress 读取；不进模型上下文 | 升级回旧版本后保留数据，展示可能退化为部分 ordered |
| 历史清理误删 | dry-run、内容哈希、保护旧 Run、备份、checkpoint、小批次 | 从一致性备份恢复 |
| 时间索引拖慢升级 | 清理后再建；快照副本基准；独立发布 | 暂缓 0056 发布 |
| freelist 不缩小 | 不作为成功前提；离线评估 vacuum | 不在启动执行 VACUUM |

---

## 13. 实施批次与提交建议

| 批次 | 内容 | 完成条件 |
|---|---|---|
| 0 | 规则修订与测试设计 | §5.8 明确诊断白名单和 thinking 归属；规则独立提交 |
| 1 | 恢复预筛 + 0055 索引 + 逐候选隔离 | 已实施；52→0；fact_load=0；查询计划无全表扫描 |
| 2 | recorder 白名单 | 已实施；新 Run 不再产生 delta/thinking 轨迹行 |
| 3 | thinking 单一写入 + fallback | 已实施；正常无 raw；降级完整可读；异常终止也兜底 |
| 4 | 维护命令 + 历史清理 | 命令已实施；dry-run/备份/checkpoint/保护旧 Run 测试通过；未操作用户数据库 |
| 5 | 0056 时间索引 + retention 分批 | retention 分批已实施；0056 仅在目标库清理并完成基准后发布 |
| 6 | P2 外置 blob / span / 单 Run 上限 | 单独评审 |

建议原子提交：

```text
docs(rule): 明确诊断轨迹事件白名单与思考存储边界
perf(storage): 收紧自动替代恢复候选并增加尝试索引
refactor(storage): 隔离自动替代恢复的逐候选事务
refactor(trajectory): 将诊断记录改为显式事件白名单
fix(agent): 统一思考片段写入并增加降级兜底
feat(storage): 增加轨迹分批清理与显式维护命令
perf(storage): 为轨迹保留清理增加时间索引
test(storage): 补充恢复预筛与历史清理回归
```

---

## 14. 实施时需同步更新的文档

- `.rule/engineering-contract.md` §5.8：增加诊断事件白名单、thinking 单一展示事实和 fallback 边界；规则变更独立提交。
- `docs/architecture-design.md` §4.3：更新 `run_events` 职责和 thinking 存储说明。
- `docs/conversation-progress-design.md` §4.3：补充 thinking 重叠重放、未 seal 语义和 `thinking_fallback`。
- `docs/logging-design.md` §4.3：把 recorder 从黑名单描述改为白名单。
- `docs/startup-performance-design.md` §6：更新分批 retention、时间索引和迁移时机。
- `docs/m3-autonomy.md`：更新当前轨迹记录与清理描述，保留历史验收记录。

---

## 15. 最终验收清单

- [ ] 当前快照恢复候选事实加载次数从 52 降为 0。
- [ ] `EXPLAIN QUERY PLAN` 不再出现 `SCAN conversation_task_attempts`。
- [ ] 新 Run 的 `run_events` 中 `delta/thinking` 行数为 0。
- [ ] 正常 thinking 只有一份 ordered canonical 存储。
- [ ] thinking 部分写入失败可边界重放补齐。
- [ ] thinking 持续失败时 fallback 完整可读，Run 状态不受影响。
- [ ] 旧消息和 `progress == nil` 路径保持兼容。
- [ ] 历史清理不影响正文、工具批次和操作审计。
- [ ] 无消息副本的旧 Run 默认保留。
- [ ] raw thinking 只清理精确重复。
- [ ] retention 每批最多 500 条，超时不回滚已提交批次。
- [ ] 当前快照下至少 20 次暖启动，`recovery_ready` P95 ≤ 300 ms。
- [ ] 每 1000 次工具调用的事件增长量可预测，不随 token 数增长。
- [ ] Go 构建、vet、测试和前端构建、测试全部通过。

## 16. 实施记录与验证边界

2026-12-29 完成第一批至第四批代码实施：

- 恢复候选 SQL 增加结果修订、attempt/Run/scope/workspace identity 前置必要条件，并逐候选独立事务；新增 `0055_task_attempt_operation_created.sql`。
- Recorder 改为显式诊断白名单，`delta/thinking` 与业务刷新通知不再写入 `run_events`。
- thinking 正常路径只写有序片段；支持重叠重放和完整文本边界封口；持续失败写未 seal 的 `thinking_fallback`，异常终止边界同样执行封口或兜底。
- 新增 `walle maintenance purge-transient-events` 与 `purge-raw-thinking`：默认 dry-run、`--apply` 前一致性备份、keyset 分批、checkpoint 续跑、受保护旧 Run、raw 删除前内容复核。
- retention 改为每批最多 500 条并独立提交；`0056_run_events_created_at_id.sql` 未加入迁移链，必须在目标库历史清理完成并验证首次迁移成本后发布。

本轮未对用户真实数据库执行任何历史删除、raw thinking 清理、`VACUUM` 或 `0056` 建索引。真实数据库上的 20 次暖启动 P95、Windows 原生 EXE 验收和清理基准仍需在隔离快照上执行。

### 16.1 2026-12-29 验证结果

在当前 Windows 工作区执行以下检查，退出码均为 0：

```text
go build ./...
go vet ./...
go test ./...
pnpm --dir frontend build
pnpm --dir frontend test
F:\soft\Git\bin\bash.exe scripts/build.sh
gofmt -l <本轮 Go 文件>
git diff --check
```

- `go test ./...` 全包通过；`TestRunRecoveryContinuesAfterTransientSQLiteBusyBudget` 原先依赖两个 Run 的恢复顺序，在重复运行时偶发失败，已改为断言“一个中断、一个仍在运行”的契约，连续 50 次通过。
- 前端 134 个测试文件、974 个 Vitest 用例及 23 个 Node 用例通过；构建保留既有大分包与循环依赖警告。
- 四平台打包成功：windows/amd64、darwin/amd64、darwin/arm64、linux/amd64。
- 真实数据库只读快照复验：`supersessionRecoveryCandidatesSQL` 返回 52 个历史候选，eligible=0、revision_order_skip=45、legacy_unverifiable=7，查询约 146.8 ms。
- 真实数据库尚未应用 `0055`，因此只读计划仍显示 attempts 全表扫描；在临时一致性副本上应用 `0055` 后，计划变为 `SEARCH a USING INDEX idx_task_attempts_operation_created (operation_id=?)`，不再全表扫描。
- 未执行真实数据库历史删除、raw thinking 清理、`VACUUM` 或 `0056` 建索引；20 次暖启动 P95 与 Windows 原生真机验收仍未执行。
