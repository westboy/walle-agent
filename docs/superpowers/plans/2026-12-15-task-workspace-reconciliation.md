# 会话任务工作区变化恢复 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让会话任务在文件内容、Git 基线或暂存区发生变化时自动重新同步并继续；只在工作区身份、目录安全或当前权限失效时硬停止。

**Architecture:** 续作认领后、模型调用前，引擎对任务检查点执行只读工作区检查，将变化分类为可恢复内容变化或硬失败。可恢复变化在一个事务中标记旧文件回执过期、保存恢复记录、重建检查点并更新任务修订，然后重新读取任务事实继续执行。存储只负责事务和持久化，`workitem` 决定状态转换，`agent` 负责文件系统核验与恢复上下文。

**Tech Stack:** Go、SQLite（`modernc.org/sqlite`）、Wails v3、Vue 3、Vite、Vitest。

## Global Constraints

- 工程契约以 `.rule/engineering-contract.md` 为权威；本计划涉及 §5.1、§5.7、§6.1、§8、§9、§10.1。
- 只能新增迁移 `internal/storage/migrations/0032_task_workspace_reconciliation.sql`，禁止修改已应用迁移。
- 不新增 Go 或前端依赖。
- 工作区文件必须继续通过 `os.Root` 和现有路径守卫读取，禁止绕过工作区校验。
- 恢复事务提交前禁止模型、工具或执行型 Hook 调用。
- 日志只记录变化数量、类型和修订，不记录文件内容、原始工具参数或宿主绝对路径。
- 事件契约只允许新增；本方案复用 `conversation_task_changed`，不修改既有事件字段。
- Wails Service 签名或 DTO 变化后必须运行 `wails3 generate bindings -ts -d frontend/bindings ./...`，禁止手改生成绑定。
- 提交信息使用 Conventional Commits，scope 使用 `agent`、`storage`、`workitem`、`frontend` 或 `doc`，subject 中文优先。
- 完成前运行 `go build ./...`、`go vet ./...`、`go test ./internal/...`、`npm run build`、`npm test`。

---

## 文件结构

### 新增文件

- `internal/storage/migrations/0032_task_workspace_reconciliation.sql`：检查点基线 JSON、操作回执过期标记、工作区恢复记录。
- `internal/storage/task_workspace_reconciliation_repo.go`：恢复记录类型、查询和原子提交。
- `internal/storage/task_workspace_reconciliation_repo_test.go`：迁移、事务、修订竞争和审计测试。
- `internal/workitem/reconciliation.go`：工作区恢复的纯领域决策。
- `internal/workitem/reconciliation_test.go`：自动恢复、手动复核、未知副作用和硬停止状态测试。
- `internal/agent/task_workspace_reconcile.go`：文件回执检查、基线比较和恢复计划构建。
- `internal/agent/task_workspace_reconcile_test.go`：内容变化、删除、类型变化和目录身份变化测试。
- `frontend/src/components/TaskWorkspaceNotice.vue`：任务卡中的工作区同步提示。

### 修改文件

- `internal/storage/task_checkpoint_repo.go`：保存和读取 `baseline_json`。
- `internal/storage/task_operation_repo.go`：读取和写入 `evidence_stale`。
- `internal/storage/task_terminal_repo.go`：扩展任务策略类型。
- `internal/plan/baseline.go`：提取基线比较逻辑，供任务恢复复用。
- `internal/plan/baseline_test.go`：覆盖 `DiffBaselines`。
- `internal/agent/conversation_task.go`：重建基线、跳过过期回执、注入恢复上下文。
- `internal/agent/engine.go`：续作启动前自动恢复。
- `internal/services/conversation_task_service.go`：DTO 暴露最近一次同步通知。
- `internal/events/stream_event.go`：无需新增事件，只复用既有任务变更事件。
- `frontend/src/composables/taskPresentation.ts`：恢复提示文案和类型。
- `frontend/src/components/TaskDecisionCard.vue`：展示工作区同步通知。
- `frontend/src/composables/taskPresentation.test.ts`：通知文案测试。
- `.rule/engineering-contract.md`：补充内容变化与硬停止的边界。
- `docs/m7-work-items.md`：更新 §4.2 和 W5 验收标准。
- `internal/tools/task_effect.go`、`internal/tools/guard.go`、`internal/tools/builtin/file_write.go`：将可恢复的写入前拒绝返回给模型，避免升级为 `internal`。

---

## Task 1: 增加工作区恢复存储结构

**Files:**

- Create: `internal/storage/migrations/0032_task_workspace_reconciliation.sql`
- Modify: `internal/storage/task_checkpoint_repo.go:16-30`
- Modify: `internal/storage/task_operation_repo.go:50-92`
- Test: `internal/storage/task_workspace_reconciliation_repo_test.go`

**Interfaces:**

- Consumes: 现有 `conversation_tasks`、`conversation_task_checkpoints`、`conversation_task_operations`、`runs`。
- Produces: `TaskCheckpoint.BaselineJSON`、`TaskOperation.EvidenceStale`、`TaskWorkspaceChange`、`TaskWorkspaceReconciliation`。

- [ ] **Step 1: 新增迁移**

创建 `internal/storage/migrations/0032_task_workspace_reconciliation.sql`：

```sql
-- 保存可比较的任务基线，并记录工作区外部变化的原子恢复结果。
ALTER TABLE conversation_task_checkpoints ADD COLUMN baseline_json TEXT NOT NULL DEFAULT '';

ALTER TABLE conversation_task_operations
  ADD COLUMN evidence_stale INTEGER NOT NULL DEFAULT 0 CHECK (evidence_stale IN (0,1));

CREATE TABLE conversation_task_workspace_reconciliations (
  id TEXT PRIMARY KEY,
  task_id TEXT NOT NULL REFERENCES conversation_tasks(id) ON DELETE CASCADE,
  source_run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  previous_checkpoint_id TEXT NOT NULL DEFAULT '',
  checkpoint_id TEXT NOT NULL REFERENCES conversation_task_checkpoints(id) ON DELETE CASCADE,
  task_revision INTEGER NOT NULL,
  changes_json TEXT NOT NULL,
  created_at DATETIME NOT NULL
);

CREATE INDEX idx_task_workspace_reconciliations_task
  ON conversation_task_workspace_reconciliations(task_id, created_at, id);
```

- [ ] **Step 2: 扩展检查点和操作类型**

在 `internal/storage/task_checkpoint_repo.go` 中把结构改为：

```go
type TaskCheckpointInput struct {
	Step, Summary  string
	OperationIDs   []string
	BaselineDigest string
	BaselineJSON   string
}

type TaskCheckpoint struct {
	ID, TaskID, RunID, Step, Summary string
	BaselineDigest                   string
	BaselineJSON                     string
	OperationIDs                     []string
	Sequence, TaskRevision           int64
	CreatedAt                        time.Time
}
```

在 `internal/storage/task_operation_repo.go` 中把结构改为：

```go
type TaskOperation struct {
	ID, ConversationID, TaskID, RunID, OperationKey, ToolName string
	ToolIdentity, ToolVersion, Scope, WorkItemID, RetryOf     string
	AcceptedFailure, Superseded, EvidenceStale               bool
	Evidence                                                  string
	Status                                                    TaskOperationStatus
	CreatedAt, UpdatedAt                                      time.Time
}
```

把 `taskOperationColumns` 改为：

```go
const taskOperationColumns = `o.id,t.conversation_id,o.task_id,o.run_id,o.operation_key,o.tool_name,o.tool_identity,
	o.tool_version,o.scope,COALESCE(o.work_item_id,''),COALESCE(o.retry_of,''),o.accepted_failure,o.superseded,o.evidence_stale,o.evidence,o.status,o.created_at,o.updated_at`
```

把 `scanTaskOperation` 的 Scan 参数改为：

```go
err := row.Scan(&item.ID, &item.ConversationID, &item.TaskID, &item.RunID, &item.OperationKey, &item.ToolName, &item.ToolIdentity,
	&item.ToolVersion, &item.Scope, &item.WorkItemID, &item.RetryOf, &item.AcceptedFailure, &item.Superseded,
	&item.EvidenceStale, &item.Evidence, &item.Status, &item.CreatedAt, &item.UpdatedAt)
```

- [ ] **Step 3: 保存和读取基线 JSON**

在 `getTaskCheckpoint` 中把 SELECT 和 Scan 改为：

```go
err := q.QueryRowContext(ctx, `SELECT id,task_id,run_id,sequence,task_revision,step,summary,operation_ids_json,baseline_digest,baseline_json,created_at
	FROM conversation_task_checkpoints WHERE task_id = ? AND id = ?`, taskID, checkpointID).
	Scan(&checkpoint.ID, &checkpoint.TaskID, &checkpoint.RunID, &checkpoint.Sequence, &checkpoint.TaskRevision,
		&checkpoint.Step, &checkpoint.Summary, &operationIDs, &checkpoint.BaselineDigest, &checkpoint.BaselineJSON, &checkpoint.CreatedAt)
```

在 `writeTaskCheckpoint` 中，继承旧基线时同时继承 JSON：

```go
if previous.BaselineDigest != "" {
	input.BaselineDigest, input.BaselineJSON = previous.BaselineDigest, previous.BaselineJSON
	input.OperationIDs = previous.OperationIDs
	inheritedBaseline = true
}
```

在插入前增加校验：

```go
if input.BaselineJSON != "" && (!json.Valid([]byte(input.BaselineJSON)) || len(input.BaselineJSON) > 1<<20) {
	return nil, ErrTaskConflict
}
```

把 INSERT 改为：

```go
if err := tx.QueryRowContext(ctx, `INSERT INTO conversation_task_checkpoints
	(id,task_id,run_id,sequence,task_revision,step,summary,operation_ids_json,baseline_digest,baseline_json,created_at)
	VALUES (?,?,?,(SELECT COALESCE(MAX(sequence),0)+1 FROM conversation_task_checkpoints WHERE task_id = ?),?,?,?,?,?,?,?)
	RETURNING sequence`, checkpoint.ID, checkpoint.TaskID, runID, task.ID, checkpoint.TaskRevision,
	checkpoint.Step, checkpoint.Summary, string(data), checkpoint.BaselineDigest, checkpoint.BaselineJSON, now).Scan(&checkpoint.Sequence); err != nil {
	return nil, err
}
```

- [ ] **Step 4: 写迁移测试**

在 `internal/storage/task_workspace_reconciliation_repo_test.go` 新增：

```go
func TestTaskWorkspaceReconciliationMigration(t *testing.T) {
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	checkpointColumns := make(map[string]bool)
	rows, err := db.SQL.Query(`PRAGMA table_info(conversation_task_checkpoints)`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			t.Fatal(err)
		}
		checkpointColumns[name] = true
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	operationColumns := make(map[string]bool)
	rows, err = db.SQL.Query(`PRAGMA table_info(conversation_task_operations)`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notNull, pk int
		var name, columnType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			t.Fatal(err)
		}
		operationColumns[name] = true
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if !checkpointColumns["baseline_json"] || !operationColumns["evidence_stale"] {
		t.Fatal("reconciliation columns missing")
	}
	var count int
	if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='conversation_task_workspace_reconciliations'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("reconciliation table missing")
	}
}
```

- [ ] **Step 5: 运行测试**

```bash
go test ./internal/storage -run TestTaskWorkspaceReconciliationMigration -count=1
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/storage/migrations/0032_task_workspace_reconciliation.sql internal/storage/task_checkpoint_repo.go internal/storage/task_operation_repo.go internal/storage/task_workspace_reconciliation_repo_test.go
git commit -m "feat(storage): 增加任务工作区恢复记录"
```

---

## Task 2: 实现工作区恢复领域策略与原子仓储

**Files:**

- Create: `internal/workitem/reconciliation.go`
- Create: `internal/workitem/reconciliation_test.go`
- Modify: `internal/storage/task_terminal_repo.go:11-60`
- Create: `internal/storage/task_workspace_reconciliation_repo.go`
- Test: `internal/storage/task_workspace_reconciliation_repo_test.go`
- Modify: `internal/app/app.go:122-122`、`internal/app/app.go:243-243`

**Interfaces:**

- Consumes: Task 1 的存储字段。
- Produces: `DecideTaskWorkspaceReconciliation`、`ConversationTaskRepo.ReconcileWorkspace`、`GetWorkspaceReconciliation`。

- [ ] **Step 1: 写领域策略失败测试**

在 `internal/workitem/reconciliation_test.go` 新增：

```go
func TestDecideTaskWorkspaceReconciliation(t *testing.T) {
	tests := []struct {
		name string
		facts storage.TaskWorkspaceReconciliationFacts
		want storage.TaskWorkspaceReconciliationDecision
	}{
		{
			name: "active run adopts content drift",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskRunning, ActiveRunID: "run-new", ExpectedActiveRunID: "run-new",
				Revision: 8, ExpectedRevision: 8,
			},
			want: storage.TaskWorkspaceReconciliationDecision{Allowed: true, State: storage.ConversationTaskRunning},
		},
		{
			name: "manual recheck restores ready",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopScopeChanged,
				Revision: 8, ExpectedRevision: 8,
			},
			want: storage.TaskWorkspaceReconciliationDecision{Allowed: true, State: storage.ConversationTaskReady},
		},
		{
			name: "unknown effect remains blocking",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopScopeChanged, UnknownEffect: true,
				Revision: 8, ExpectedRevision: 8,
			},
			want: storage.TaskWorkspaceReconciliationDecision{Allowed: true, State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopUnknownEffect},
		},
		{
			name: "stale revision rejected",
			facts: storage.TaskWorkspaceReconciliationFacts{
				State: storage.ConversationTaskNeedsReview, StopReason: storage.RunStopScopeChanged,
				Revision: 9, ExpectedRevision: 8,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DecideTaskWorkspaceReconciliation(tt.facts); got != tt.want {
				t.Fatalf("decision = %+v, want %+v", got, tt.want)
			}
		})
	}
}
```

- [ ] **Step 2: 运行并确认失败**

```bash
go test ./internal/workitem -run TestDecideTaskWorkspaceReconciliation -count=1
```

Expected: FAIL，类型和函数尚未定义。

- [ ] **Step 3: 实现策略**

在 `internal/storage/task_terminal_repo.go` 增加：

```go
type TaskWorkspaceReconciliationFacts struct {
	State              ConversationTaskState
	StopReason         RunStopReason
	ActiveRunID        string
	ExpectedActiveRunID string
	Revision           int64
	ExpectedRevision   int64
	UnknownEffect      bool
}

type TaskWorkspaceReconciliationDecision struct {
	Allowed    bool
	State      ConversationTaskState
	StopReason RunStopReason
}
```

把 `TaskPolicy` 改为：

```go
type TaskPolicy struct {
	Terminal       TaskTerminalPolicy
	Operation      TaskOperationPolicy
	Reconciliation TaskWorkspaceReconciliationPolicy
}

type TaskWorkspaceReconciliationPolicy func(TaskWorkspaceReconciliationFacts) TaskWorkspaceReconciliationDecision
```

创建 `internal/workitem/reconciliation.go`：

```go
package workitem

import "walle-agent/internal/storage"

// DecideTaskWorkspaceReconciliation 决定内容变化是否可被当前任务安全吸收。
func DecideTaskWorkspaceReconciliation(facts storage.TaskWorkspaceReconciliationFacts) storage.TaskWorkspaceReconciliationDecision {
	var decision storage.TaskWorkspaceReconciliationDecision
	if facts.Revision != facts.ExpectedRevision || facts.State == storage.ConversationTaskCompleted || facts.State == storage.ConversationTaskEnded {
		return decision
	}
	if facts.ExpectedActiveRunID != "" {
		if facts.ActiveRunID != facts.ExpectedActiveRunID || facts.State != storage.ConversationTaskRunning && facts.State != storage.ConversationTaskWaitingApproval {
			return decision
		}
		decision.Allowed = true
		decision.State = facts.State
		decision.StopReason = facts.StopReason
		return decision
	}
	if facts.ActiveRunID != "" || facts.State != storage.ConversationTaskNeedsReview || facts.StopReason != storage.RunStopScopeChanged {
		return decision
	}
	decision.Allowed = true
	if facts.UnknownEffect {
		decision.State = storage.ConversationTaskNeedsReview
		decision.StopReason = storage.RunStopUnknownEffect
		return decision
	}
	decision.State = storage.ConversationTaskReady
	return decision
}
```

- [ ] **Step 4: 实现恢复记录仓储**

创建 `internal/storage/task_workspace_reconciliation_repo.go`：

```go
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

type TaskWorkspaceChange struct {
	Kind        string `json:"kind"`
	Path        string `json:"path,omitempty"`
	OperationID string `json:"operationId,omitempty"`
	BeforeHash  string `json:"beforeHash,omitempty"`
	AfterHash   string `json:"afterHash,omitempty"`
}

type TaskWorkspaceReconciliation struct {
	ID                   string
	TaskID               string
	SourceRunID          string
	PreviousCheckpointID string
	CheckpointID         string
	TaskRevision         int64
	Changes              []TaskWorkspaceChange
	CreatedAt            time.Time
}

type ReconcileTaskWorkspaceInput struct {
	ConversationID      string
	TaskID              string
	SourceRunID         string
	ExpectedActiveRunID string
	ExpectedRevision    int64
	Changes             []TaskWorkspaceChange
	StaleOperationIDs   []string
	Checkpoint          TaskCheckpointInput
}

func (r *ConversationTaskRepo) ReconcileWorkspace(ctx context.Context, input ReconcileTaskWorkspaceInput) (*ConversationTask, error) {
	if r.taskPolicy.Reconciliation == nil {
		return nil, ErrTaskPolicyRequired
	}
	if input.ConversationID == "" || input.TaskID == "" || input.SourceRunID == "" || len(input.Changes) > 128 || len(input.StaleOperationIDs) > 128 {
		return nil, ErrTaskConflict
	}
	for _, change := range input.Changes {
		if !validTaskEvidence(change.Kind, 64) || change.Kind == "" || !validTaskEvidence(change.Path, 600) ||
			!validTaskEvidence(change.OperationID, 128) || !validTaskEvidence(change.BeforeHash, 64) || !validTaskEvidence(change.AfterHash, 64) {
			return nil, ErrTaskConflict
		}
		if change.Path != "" && !filepath.IsLocal(filepath.FromSlash(change.Path)) {
			return nil, ErrTaskConflict
		}
	}
	changes, err := json.Marshal(input.Changes)
	if err != nil || len(changes) > 1<<20 {
		return nil, ErrTaskConflict
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.id = ?`, input.ConversationID, input.TaskID)
	if err != nil {
		return nil, err
	}
	unknown, err := taskHasReviewRequiredEffects(ctx, tx, task.ID)
	if err != nil {
		return nil, err
	}
	decision := r.taskPolicy.Reconciliation(TaskWorkspaceReconciliationFacts{
		State: task.State, StopReason: task.StopReason, ActiveRunID: task.ActiveRunID,
		ExpectedActiveRunID: input.ExpectedActiveRunID, Revision: task.Revision,
		ExpectedRevision: input.ExpectedRevision, UnknownEffect: unknown,
	})
	if !decision.Allowed {
		return nil, ErrTaskConflict
	}
	now := time.Now().UTC()
	for _, operationID := range input.StaleOperationIDs {
		result, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations
			SET evidence_stale=1,updated_at=? WHERE id=? AND task_id=? AND status='succeeded'`, now, operationID, task.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return nil, ErrTaskConflict
		}
	}
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return nil, err
	}
	previousCheckpointID := task.CheckpointID
	checkpoint, err := writeTaskCheckpoint(ctx, tx, task, input.SourceRunID, input.Checkpoint, now)
	if err != nil {
		return nil, err
	}
	reconciliationID := uuid.NewString()
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_workspace_reconciliations
		(id,task_id,source_run_id,previous_checkpoint_id,checkpoint_id,task_revision,changes_json,created_at)
		VALUES (?,?,?,?,?,?,?,?)`, reconciliationID, task.ID, input.SourceRunID, previousCheckpointID,
		checkpoint.ID, task.Revision, string(changes), now); err != nil {
		return nil, err
	}
	if input.ExpectedActiveRunID == "" {
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state=?,stop_reason=?,active_run_id=NULL WHERE id=?`, decision.State, decision.StopReason, task.ID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE runs SET checkpoint_id=?,task_revision=? WHERE id=? AND conversation_task_id=?`, checkpoint.ID, task.Revision, input.SourceRunID, task.ID); err != nil {
		return nil, err
	}
	return commitTask(ctx, tx, task.ID)
}

func (r *ConversationTaskRepo) GetWorkspaceReconciliation(ctx context.Context, conversationID, taskID, checkpointID string) (*TaskWorkspaceReconciliation, error) {
	if _, err := r.Get(ctx, conversationID, taskID); err != nil {
		return nil, err
	}
	var item TaskWorkspaceReconciliation
	var changesJSON string
	err := r.db.QueryRowContext(ctx, `SELECT id,task_id,source_run_id,previous_checkpoint_id,checkpoint_id,task_revision,changes_json,created_at
		FROM conversation_task_workspace_reconciliations WHERE task_id=? AND checkpoint_id=?`, taskID, checkpointID).
		Scan(&item.ID, &item.TaskID, &item.SourceRunID, &item.PreviousCheckpointID, &item.CheckpointID, &item.TaskRevision, &changesJSON, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(changesJSON), &item.Changes); err != nil {
		return nil, err
	}
	return &item, nil
}
```

在文件头部补充 `database/sql` import。

- [ ] **Step 5: 装配策略**

在 `internal/storage/conversation_task_repo_test.go` 的 `testTaskPolicy` 返回结构中增加：

```go
		Reconciliation: func(facts TaskWorkspaceReconciliationFacts) TaskWorkspaceReconciliationDecision {
			decision := TaskWorkspaceReconciliationDecision{}
			if facts.Revision != facts.ExpectedRevision {
				return decision
			}
			if facts.ExpectedActiveRunID != "" {
				decision.Allowed = facts.ActiveRunID == facts.ExpectedActiveRunID
				decision.State = facts.State
				decision.StopReason = facts.StopReason
				return decision
			}
			if facts.ActiveRunID != "" || facts.State != ConversationTaskNeedsReview || facts.StopReason != RunStopScopeChanged {
				return decision
			}
			decision.Allowed = true
			if facts.UnknownEffect {
				decision.State = ConversationTaskNeedsReview
				decision.StopReason = RunStopUnknownEffect
			} else {
				decision.State = ConversationTaskReady
			}
			return decision
		},
```

把 `internal/app/app.go` 两处 `taskPolicy` 改为：

```go
taskPolicy := storage.TaskPolicy{
	Terminal: workitem.DecideTaskTerminal, Operation: workitem.DecideTaskOperation,
	Reconciliation: workitem.DecideTaskWorkspaceReconciliation,
}
```

- [ ] **Step 6: 写仓储事务测试**

在 `internal/storage/task_workspace_reconciliation_repo_test.go` 增加：

```go
func TestReconcileWorkspaceCommitsEvidenceAndCheckpointTogether(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	run := prepareTaskTestRun(t, f, f.input("原始工作请求"))
	operation := seedSucceededFileOperation(t, f, run)
	task, err := f.tasks.Get(ctx, f.conv.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := TaskCheckpointInput{Step: "workspace_reconciled", Summary: "已按当前现场重建恢复基线", OperationIDs: []string{operation.ID}}
	updated, err := f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
		ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: run.ID,
		ExpectedActiveRunID: run.ID, ExpectedRevision: task.Revision,
		Changes: []TaskWorkspaceChange{{Kind: "file_modified", Path: "receipt.txt", OperationID: operation.ID}},
		StaleOperationIDs: []string{operation.ID}, Checkpoint: checkpoint,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.State != ConversationTaskRunning || updated.Revision != task.Revision+1 {
		t.Fatalf("task = %+v", updated)
	}
	stored, err := f.items.ResumeFacts(ctx, f.conv.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Operations) != 1 || !stored.Operations[0].EvidenceStale || stored.Checkpoint.ID != updated.CheckpointID {
		t.Fatalf("facts = %+v", stored)
	}
	reconciliation, err := f.tasks.GetWorkspaceReconciliation(ctx, f.conv.ID, task.ID, updated.CheckpointID)
	if err != nil || len(reconciliation.Changes) != 1 {
		t.Fatalf("reconciliation = %+v, %v", reconciliation, err)
	}
}
```

在同一测试文件增加夹具：

```go
func seedSucceededFileOperation(t *testing.T, f *taskRepositoryFixture, run *Run) *TaskOperation {
	t.Helper()
	ctx := context.Background()
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.ID, OperationKey: "file:receipt",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: run.WorkspacePath,
	})
	if err != nil {
		t.Fatal(err)
	}
	evidence := `{"summary":"文件写入完成","path":"receipt.txt","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.ID, OperationID: operation.ID,
		Status: TaskOperationSucceeded, Evidence: evidence,
	}); err != nil {
		t.Fatal(err)
	}
	operations, err := f.tasks.ListOperations(ctx, f.conv.ID, operation.TaskID)
	if err != nil || len(operations) != 1 {
		t.Fatalf("operations = %+v, %v", operations, err)
	}
	return &operations[0]
}
```

- [ ] **Step 7: 运行测试**

```bash
go test ./internal/workitem ./internal/storage -run 'TestDecideTaskWorkspaceReconciliation|TestReconcileWorkspaceCommitsEvidenceAndCheckpointTogether' -count=1
```

Expected: PASS。

- [ ] **Step 8: 提交**

```bash
git add internal/workitem/reconciliation.go internal/workitem/reconciliation_test.go internal/storage/task_terminal_repo.go internal/storage/task_workspace_reconciliation_repo.go internal/storage/task_workspace_reconciliation_repo_test.go internal/app/app.go
git commit -m "feat(workitem): 增加工作区恢复状态策略"
```

---

## Task 3: 让任务基线可比较并保存 JSON

**Files:**

- Modify: `internal/plan/baseline.go:124-176`
- Test: `internal/plan/baseline_test.go`
- Modify: `internal/agent/conversation_task.go:405-476`
- Test: `internal/agent/task_workspace_reconcile_test.go`

**Interfaces:**

- Consumes: `plan.Baseline`、`plan.FileBaseline`、`plan.Change`。
- Produces: `plan.DiffBaselines`、`captureTaskBaseline`。

- [ ] **Step 1: 写基线比较测试**

在 `internal/plan/baseline_test.go` 增加：

```go
func TestDiffBaselinesReportsContentAndGitChanges(t *testing.T) {
	before := &Baseline{Git: &GitBaseline{Root: "repo", Branch: "main", Head: "a"}, Files: []FileBaseline{{Path: "a.txt", Worktree: &FileState{Exists: true, Type: "file", SHA256: "a"}}}}
	after := &Baseline{Git: &GitBaseline{Root: "repo", Branch: "main", Head: "b"}, Files: []FileBaseline{{Path: "a.txt", Worktree: &FileState{Exists: true, Type: "file", SHA256: "b"}}}}
	changes := DiffBaselines(before, after)
	if len(changes) != 2 || changes[0].Kind != "git" || changes[1].Kind != "worktree" {
		t.Fatalf("changes = %+v", changes)
	}
}
```

- [ ] **Step 2: 运行并确认失败**

```bash
go test ./internal/plan -run TestDiffBaselinesReportsContentAndGitChanges -count=1
```

Expected: FAIL，`DiffBaselines` 尚未定义。

- [ ] **Step 3: 提取比较逻辑**

把 `internal/plan/baseline.go` 的 `Verify` 改为：

```go
func Verify(ctx context.Context, workspacePath string, structured *StructuredPlan, baseline *Baseline) ([]Change, error) {
	if baseline == nil {
		return nil, fmt.Errorf("baseline is required")
	}
	current, err := Capture(ctx, workspacePath, structured)
	if err != nil {
		return nil, err
	}
	changes := DiffBaselines(baseline, current)
	observed, err := verifyWorkspaceReads(ctx, workspacePath, baseline.ReadFiles, baseline.Directories)
	if err != nil {
		return nil, err
	}
	return append(changes, observed...), nil
}

func DiffBaselines(baseline, current *Baseline) []Change {
	if baseline == nil || current == nil {
		return []Change{{Kind: "baseline", Detail: "baseline missing"}}
	}
	var changes []Change
	if current.WorkspacePath != baseline.WorkspacePath {
		changes = append(changes, Change{Kind: "workspace", Detail: "effective workspace changed"})
	}
	if !sameGitContext(current.Git, baseline.Git) {
		changes = append(changes, Change{Kind: "git", Detail: "git root, branch or HEAD changed"})
	} else if current.Git != nil && !equalRenames(current.Git.Renames, baseline.Git.Renames) {
		changes = append(changes, Change{Kind: "git", Detail: "related rename state changed"})
	}
	currentFiles := make(map[string]FileBaseline, len(current.Files))
	for _, file := range current.Files {
		currentFiles[file.Path] = file
	}
	baselineFiles := make(map[string]FileBaseline, len(baseline.Files))
	for _, file := range baseline.Files {
		baselineFiles[file.Path] = file
	}
	for _, file := range baseline.Files {
		now, ok := currentFiles[file.Path]
		if !ok {
			changes = append(changes, Change{Kind: "file", Path: file.Path, Detail: "path disappeared from plan"})
			continue
		}
		if !equalFileState(file.Index, now.Index) {
			changes = append(changes, Change{Kind: "index", Path: file.Path, Detail: "staged content changed"})
		}
		if !equalFileState(file.Worktree, now.Worktree) {
			changes = append(changes, Change{Kind: "worktree", Path: file.Path, Detail: "working tree content changed"})
		}
		if file.Untracked != now.Untracked {
			changes = append(changes, Change{Kind: "untracked", Path: file.Path, Detail: "untracked state changed"})
		}
	}
	for _, file := range current.Files {
		if _, ok := baselineFiles[file.Path]; !ok {
			changes = append(changes, Change{Kind: "file", Path: file.Path, Detail: "path added to plan"})
		}
	}
	return changes
}
```

- [ ] **Step 4: 重构任务基线捕获**

在 `internal/agent/conversation_task.go` 用以下函数替换 `taskBaselineDigest`：

```go
func captureTaskBaseline(ctx context.Context, workspace string, operationIDs []string, operations []storage.TaskOperation) (*plan.Baseline, string, string, error) {
	if workspace == "" {
		return nil, "", "", errTaskScopeChanged
	}
	include := make(map[string]bool, len(operationIDs))
	for _, id := range operationIDs {
		include[id] = true
	}
	seen := make(map[string]bool)
	var paths []string
	for _, operation := range operations {
		var receipt tools.EffectEvidence
		if !include[operation.ID] || json.Unmarshal([]byte(operation.Evidence), &receipt) != nil || receipt.Path == "" || !filepath.IsLocal(filepath.FromSlash(receipt.Path)) || seen[receipt.Path] {
			continue
		}
		seen[receipt.Path] = true
		paths = append(paths, receipt.Path)
	}
	sort.Strings(paths)
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	baseline, err := plan.CapturePaths(readCtx, workspace, paths)
	if err != nil {
		return nil, "", "", err
	}
	baseline.CapturedAt = time.Time{}
	data, err := json.Marshal(baseline)
	if err != nil {
		return nil, "", "", err
	}
	digest := sha256.Sum256(data)
	return baseline, hex.EncodeToString(digest[:]), string(data), nil
}

func taskBaselineDigest(ctx context.Context, workspace string, operationIDs []string, operations []storage.TaskOperation) (string, error) {
	_, digest, _, err := captureTaskBaseline(ctx, workspace, operationIDs, operations)
	return digest, err
}
```

把 `buildTaskCheckpoint` 中计算基线的两行改为：

```go
_, checkpoint.BaselineDigest, checkpoint.BaselineJSON, err = captureTaskBaseline(ctx, workspace, checkpoint.OperationIDs, facts.Operations)
return checkpoint, err
```

- [ ] **Step 5: 运行测试**

```bash
go test ./internal/plan ./internal/agent -run 'TestDiffBaselinesReportsContentAndGitChanges|TestTaskContinuationUsesDurableFactsAndDoesNotReplayFileWrite' -count=1
```

Expected: PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/plan/baseline.go internal/plan/baseline_test.go internal/agent/conversation_task.go
git commit -m "feat(agent): 保存可比较的任务工作区基线"
```

---

## Task 4: 实现启动前工作区检查与自动恢复

**Files:**

- Create: `internal/agent/task_workspace_reconcile.go`
- Create: `internal/agent/task_workspace_reconcile_test.go`
- Modify: `internal/agent/engine.go:1209-1227`
- Modify: `internal/agent/conversation_task.go:336-365`
- Modify: `internal/agent/conversation_task.go:248-285`
- Modify: `internal/storage/task_checkpoint_repo.go:39-45`

**Interfaces:**

- Consumes: `captureTaskBaseline`、`ConversationTaskRepo.ReconcileWorkspace`。
- Produces: `inspectTaskWorkspace`、`reconcileTaskWorkspace`、`TaskResumeFacts.WorkspaceReconciliation`。

- [ ] **Step 1: 写自动恢复失败测试**

在 `internal/agent/task_workspace_reconcile_test.go` 增加：

```go
func TestTaskContinuationReconcilesExternalFileChangeBeforeModel(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := initGitRepo(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "工作区恢复", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	create, err := builtin.NewTaskCreate(manager)
	if err != nil {
		t.Fatal(err)
	}
	update, err := builtin.NewTaskUpdate(manager)
	if err != nil {
		t.Fatal(err)
	}
	complete, err := builtin.NewTaskComplete(manager)
	if err != nil {
		t.Fatal(err)
	}
	write, err := builtin.NewFileWriteWithRecorder(workspace, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "TaskCreate", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: create}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "TaskUpdate", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: update}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "TaskComplete", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: complete}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(tools.Entry{Name: "file_write", Risk: tools.RiskHigh, Effect: tools.EffectReported, Tool: write}); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	var models atomic.Int32
	var continuationItemID string
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
		WorkTasks: manager, TaskRepo: taskRepo, ToolReg: registry, Approval: tools.NewApprovalManager(bus),
		Workspace: workspace, Resolver: workspacepkg.NewResolver(conversations, workspace),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			models.Add(1)
			return &taskAttemptModel{continuation: models.Load() > 1, itemID: continuationItemID}, nil
		},
	})
	preset := &Preset{ID: "reconcile", Tools: []string{"TaskCreate", "TaskUpdate", "TaskComplete", "file_write"}, PermissionMode: tools.PermAuto, MaxIterations: 1}
	modelRef := MakeModelRef("p", "m")
	_, original, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "创建待核对后续结果", modelRef, preset, RunOptions{TaskAutoContinue: true})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.StopReason != storage.RunStopIterationLimit {
		t.Fatalf("initial result = %+v", result)
	}
	tasks, err := taskRepo.List(ctx, conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil || len(view.Items) != 1 {
		t.Fatalf("view = %+v, %v", view, err)
	}
	continuationItemID = view.Items[0].ID
	if err := os.WriteFile(filepath.Join(workspace, "receipt.txt"), []byte("external change"), 0o644); err != nil {
		t.Fatal(err)
	}
	preset.MaxIterations = 3
	_, continued, continuedDone, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续", modelRef, preset, RunOptions{
		TaskContinuation: &RunTaskContinuation{TaskID: tasks[0].ID, RequestID: "reconcile-external", ExpectedRevision: tasks[0].Revision},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, continuedDone); result.Status != storage.StatusDone || result.StopReason == storage.RunStopScopeChanged {
		t.Fatalf("continued result = %+v", result)
	}
	if models.Load() != 2 || continued.RunID == original.RunID {
		t.Fatalf("models = %d, continued = %s", models.Load(), continued.RunID)
	}
	view, err = taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Operations) == 0 || !view.Operations[len(view.Operations)-1].EvidenceStale {
		t.Fatalf("operations = %+v", view.Operations)
	}
}
```

- [ ] **Step 2: 运行并确认失败**

```bash
go test ./internal/agent -run TestTaskContinuationReconcilesExternalFileChangeBeforeModel -count=1
```

Expected: FAIL，当前实现返回 `workspace_changed`。

- [ ] **Step 3: 扩展恢复事实**

在 `internal/storage/task_checkpoint_repo.go` 中把 `TaskResumeFacts` 改为：

```go
type TaskResumeFacts struct {
	Task                 *ConversationTask
	Checkpoint           *TaskCheckpoint
	Items                []WorkItem
	Operations           []TaskOperation
	WorkspaceReconciliation *TaskWorkspaceReconciliation
}
```

在 `ResumeFacts` 返回前读取当前检查点的恢复记录：

```go
var reconciliation *TaskWorkspaceReconciliation
if checkpoint != nil {
	reconciliation, err = r.getWorkspaceReconciliationIn(ctx, tx, task.ID, checkpoint.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if errors.Is(err, ErrNotFound) {
		reconciliation = nil
	}
}
return &TaskResumeFacts{Task: task, Checkpoint: checkpoint, Items: view.Items, Operations: view.Operations, WorkspaceReconciliation: reconciliation}, tx.Commit()
```

在 `task_workspace_reconciliation_repo.go` 增加事务内读取：

```go
func (r *ConversationTaskRepo) getWorkspaceReconciliationIn(ctx context.Context, tx *sql.Tx, taskID, checkpointID string) (*TaskWorkspaceReconciliation, error) {
	var item TaskWorkspaceReconciliation
	var changesJSON string
	err := tx.QueryRowContext(ctx, `SELECT id,task_id,source_run_id,previous_checkpoint_id,checkpoint_id,task_revision,changes_json,created_at
		FROM conversation_task_workspace_reconciliations WHERE task_id=? AND checkpoint_id=?`, taskID, checkpointID).
		Scan(&item.ID, &item.TaskID, &item.SourceRunID, &item.PreviousCheckpointID, &item.CheckpointID, &item.TaskRevision, &changesJSON, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(changesJSON), &item.Changes); err != nil {
		return nil, err
	}
	return &item, nil
}
```

- [ ] **Step 4: 实现工作区检查**

创建 `internal/agent/task_workspace_reconcile.go`：

```go
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

type taskWorkspaceInspection struct {
	Changes           []storage.TaskWorkspaceChange
	StaleOperationIDs []string
	Checkpoint        storage.TaskCheckpointInput
}

func (e *Engine) inspectTaskWorkspace(ctx context.Context, conversationID, workspace string, facts *storage.TaskResumeFacts) (taskWorkspaceInspection, error) {
	var result taskWorkspaceInspection
	if facts == nil || facts.Task == nil || facts.Checkpoint == nil {
		return result, errTaskScopeChanged
	}
	if e.resolver != nil {
		current, err := e.resolver.Resolve(ctx, conversationID)
		if err != nil || current.ProjectID != facts.Task.ProjectID || current.Mode != facts.Task.WorkspaceMode || current.Path != facts.Task.WorkspacePath {
			return result, errTaskScopeChanged
		}
	}
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil || identity != facts.Task.WorkspaceIdentity {
		return result, errTaskScopeChanged
	}
	if workspace == "" {
		result.Checkpoint = storage.TaskCheckpointInput{
			Step: "workspace_reconciled", Summary: "任务未绑定工作区，无需同步文件基线",
			OperationIDs: facts.Checkpoint.OperationIDs,
		}
		return result, nil
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return result, fmt.Errorf("%w: %v", errTaskScopeChanged, err)
	}
	defer root.Close()
	seen := make(map[string]bool)
	for i := len(facts.Operations) - 1; i >= 0; i-- {
		operation := facts.Operations[i]
		if operation.EvidenceStale || operation.Status != storage.TaskOperationSucceeded {
			continue
		}
		var receipt tools.EffectEvidence
		if json.Unmarshal([]byte(operation.Evidence), &receipt) != nil || receipt.Path == "" || receipt.SHA256 == "" || !filepath.IsLocal(filepath.FromSlash(receipt.Path)) {
			continue
		}
		key := taskEvidencePathKey(receipt.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		change, matched, err := inspectTaskFile(ctx, root, receipt.Path, receipt.SHA256)
		if err != nil {
			return result, err
		}
		if !matched {
			change.OperationID = operation.ID
			result.Changes = append(result.Changes, change)
			result.StaleOperationIDs = append(result.StaleOperationIDs, operation.ID)
		}
	}
	baseline, digest, baselineJSON, err := captureTaskBaseline(ctx, workspace, facts.Checkpoint.OperationIDs, facts.Operations)
	if err != nil {
		return result, fmt.Errorf("%w: %v", errTaskScopeChanged, err)
	}
	if facts.Checkpoint.BaselineDigest != "" && facts.Checkpoint.BaselineDigest != digest {
		if facts.Checkpoint.BaselineJSON == "" {
			result.Changes = append(result.Changes, storage.TaskWorkspaceChange{Kind: "baseline_changed"})
		} else {
			var previous plan.Baseline
			if err := json.Unmarshal([]byte(facts.Checkpoint.BaselineJSON), &previous); err != nil {
				return result, errTaskScopeChanged
			}
			result.Changes = append(result.Changes, taskBaselineChanges(plan.DiffBaselines(&previous, baseline))...)
		}
	}
	result.Changes = uniqueTaskWorkspaceChanges(result.Changes)
	sort.Strings(result.StaleOperationIDs)
	result.Checkpoint = storage.TaskCheckpointInput{
		Step: "workspace_reconciled", Summary: "检测到工作区外部变化，已按当前现场重建恢复基线",
		OperationIDs: facts.Checkpoint.OperationIDs, BaselineDigest: digest, BaselineJSON: baselineJSON,
	}
	return result, nil
}

func inspectTaskFile(ctx context.Context, root *os.Root, path, expected string) (storage.TaskWorkspaceChange, bool, error) {
	before, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return storage.TaskWorkspaceChange{Kind: "file_deleted", Path: path}, false, nil
	}
	if err != nil || !before.Mode().IsRegular() {
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	file, err := root.Open(path)
	if err != nil {
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	actual, err := taskFileDigest(file)
	if err != nil {
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	if actual == expected {
		return storage.TaskWorkspaceChange{}, true, nil
	}
	return storage.TaskWorkspaceChange{Kind: "file_modified", Path: path, BeforeHash: expected, AfterHash: actual}, false, nil
}

func taskBaselineChanges(changes []plan.Change) []storage.TaskWorkspaceChange {
	out := make([]storage.TaskWorkspaceChange, 0, len(changes))
	for _, change := range changes {
		out = append(out, storage.TaskWorkspaceChange{Kind: change.Kind, Path: change.Path})
	}
	return out
}

func uniqueTaskWorkspaceChanges(changes []storage.TaskWorkspaceChange) []storage.TaskWorkspaceChange {
	seen := make(map[string]bool)
	out := make([]storage.TaskWorkspaceChange, 0, len(changes))
	for _, change := range changes {
		key := strings.ToLower(change.Kind + "\x00" + change.Path)
		if change.Path != "" {
			key = "path:" + strings.ToLower(change.Path)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, change)
	}
	return out
}
```

- [ ] **Step 5: 实现原子恢复调用**

在 `internal/agent/task_workspace_reconcile.go` 增加：

```go
func (e *Engine) reconcileTaskWorkspace(ctx context.Context, conversationID, runID string, facts *storage.TaskResumeFacts, inspection taskWorkspaceInspection) (*storage.ConversationTask, error) {
	if e.taskRepo == nil {
		return nil, errTaskScopeChanged
	}
	return e.taskRepo.ReconcileWorkspace(ctx, storage.ReconcileTaskWorkspaceInput{
		ConversationID: conversationID, TaskID: facts.Task.ID, SourceRunID: runID,
		ExpectedActiveRunID: runID, ExpectedRevision: facts.Task.Revision,
		Changes: inspection.Changes, StaleOperationIDs: inspection.StaleOperationIDs, Checkpoint: inspection.Checkpoint,
	})
}
```

- [ ] **Step 6: 接入续作启动流程**

把 `internal/agent/engine.go:1216-1226` 改为：

```go
if options.TaskContinuation != nil {
	if facts == nil || facts.Task == nil {
		return fail("task_context", "task.resume", errTaskScopeChanged)
	}
	inspection, err := e.inspectTaskWorkspace(ctx, conv.ID, options.Workspace, facts)
	if err != nil {
		return fail("task_context", "task.resume", err)
	}
	if len(inspection.Changes) > 0 {
		task, err := e.reconcileTaskWorkspace(ctx, conv.ID, runID, facts, inspection)
		if err != nil {
			return fail("task_context", "task.resume", err)
		}
		diagnostics.detail.Info("task.workspace_reconciled", zap.Int("change_count", len(inspection.Changes)), zap.Int("stale_operation_count", len(inspection.StaleOperationIDs)))
		publish(events.EventConversationTaskChanged, events.ConversationTaskChangedPayload{
			TaskID: task.ID, Revision: task.Revision, ActiveRunID: task.ActiveRunID, ActiveMessageID: assistantMsg.ID,
		})
		facts, err = e.workTasks.ResumeFacts(ctx, conv.ID, runID)
		if err != nil {
			return fail("task_context", "task.resume", err)
		}
		taskFacts = facts
	}
}
```

- [ ] **Step 7: 注入恢复上下文**

在 `internal/agent/conversation_task.go` 的 `taskResumeText` 中，`task := facts.Task` 之后增加：

```go
if reconciliation := facts.WorkspaceReconciliation; reconciliation != nil && len(reconciliation.Changes) > 0 {
	text.WriteString("## 工作区已重新同步\n以下现场变化已记录，历史文件回执仅保留审计，不再代表当前文件状态：\n")
	for _, change := range reconciliation.Changes {
		if change.Path != "" {
			fmt.Fprintf(&text, "- %s：%s\n", change.Path, taskWorkspaceChangeLabel(change.Kind))
		} else {
			fmt.Fprintf(&text, "- %s\n", taskWorkspaceChangeLabel(change.Kind))
		}
	}
	text.WriteString("请先读取当前文件，再决定剩余工作；不要重放已过期操作。\n")
}
```

在 `taskResumeText` 遍历 `facts.Operations` 时，把 `if operation.Superseded || operation.AcceptedFailure` 之前增加：

```go
		if operation.EvidenceStale {
			fmt.Fprintf(&text, "- 操作 %s [%s] 历史回执过期：%s\n", operation.ID, operation.Status, operation.Evidence)
			continue
		}
```

在文件末尾增加：

```go
func taskWorkspaceChangeLabel(kind string) string {
	switch kind {
	case "file_modified", "worktree":
		return "内容已变化"
	case "file_deleted", "file":
		return "文件状态已变化"
	case "index":
		return "暂存区已变化"
	case "untracked":
		return "未跟踪状态已变化"
	case "git":
		return "Git 分支或 HEAD 已变化"
	case "baseline_changed":
		return "工作区基线已变化"
	default:
		return "工作区已变化"
	}
}
```

- [ ] **Step 8: 运行测试**

```bash
go test ./internal/agent -run 'TestTaskContinuationReconcilesExternalFileChangeBeforeModel|TestTaskContinuationUsesDurableFactsAndDoesNotReplayFileWrite' -count=1
```

Expected: PASS。

- [ ] **Step 9: 提交**

```bash
git add internal/agent/task_workspace_reconcile.go internal/agent/task_workspace_reconcile_test.go internal/agent/engine.go internal/agent/conversation_task.go internal/storage/task_checkpoint_repo.go internal/storage/task_workspace_reconciliation_repo.go
git commit -m "feat(agent): 续作前自动同步工作区变化"
```

---

## Task 5: 手动复核与 DTO 通知

**Files:**

- Modify: `internal/agent/conversation_task.go:108-152`
- Modify: `internal/services/conversation_task_service.go:37-67`
- Modify: `internal/services/conversation_task_service.go:284-356`
- Test: `internal/agent/conversation_task_recheck_test.go`
- Test: `internal/services/conversation_task_service_test.go`

**Interfaces:**

- Consumes: `inspectTaskWorkspace`、`ReconcileWorkspace`。
- Produces: `ConversationTaskDTO.WorkspaceNotice`。

- [ ] **Step 1: 修改手动复核测试**

把 `internal/agent/conversation_task_recheck_test.go` 中“文件变化后复核仍失败”的断言改为：

```go
	ready, err := engine.RecheckTaskWorkspace(ctx, conversation.ID, blocked.ID, blocked.Revision)
	if err != nil || ready.State != storage.ConversationTaskReady || models != 1 {
		t.Fatalf("content recheck rejected the current workspace: %+v, %v", ready, err)
	}
```

删除随后手工把文件写回旧内容的步骤，直接使用 `ready.Revision` 创建续作。

- [ ] **Step 2: 运行并确认失败**

```bash
go test ./internal/agent -run TestTaskScopeRecheckAdoptsCurrentGitBaseline -count=1
```

Expected: FAIL，旧实现仍要求旧文件哈希。

- [ ] **Step 3: 替换手动复核实现**

把 `internal/agent/conversation_task.go` 的 `RecheckTaskWorkspace` 改为：

```go
func (e *Engine) RecheckTaskWorkspace(ctx context.Context, conversationID, taskID string, expectedRevision int64) (*storage.ConversationTask, error) {
	if e.taskRepo == nil || e.resolver == nil {
		return nil, storage.ErrTaskNotApplicable
	}
	view, err := e.taskRepo.GetView(ctx, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	task := view.Task
	if task.State != storage.ConversationTaskNeedsReview || task.StopReason != storage.RunStopScopeChanged || task.Revision != expectedRevision || task.ActiveRunID != "" {
		return nil, storage.ErrTaskConflict
	}
	facts := &storage.TaskResumeFacts{Task: task, Items: view.Items, Operations: view.Operations}
	if task.CheckpointID != "" {
		facts.Checkpoint, err = e.taskRepo.GetCheckpoint(ctx, conversationID, taskID, task.CheckpointID)
		if err != nil {
			return nil, err
		}
	}
	inspection, err := e.inspectTaskWorkspace(ctx, conversationID, task.WorkspacePath, facts)
	if err != nil {
		return nil, err
	}
	if len(inspection.Changes) == 0 {
		inspection.Changes = []storage.TaskWorkspaceChange{{Kind: "rechecked"}}
		inspection.Checkpoint.Step = "workspace_rechecked"
		inspection.Checkpoint.Summary = "工作区复核通过，已恢复当前任务"
	}
	return e.taskRepo.ReconcileWorkspace(ctx, storage.ReconcileTaskWorkspaceInput{
		ConversationID: conversationID, TaskID: taskID, SourceRunID: task.LatestRunID,
		ExpectedRevision: expectedRevision, Changes: inspection.Changes,
		StaleOperationIDs: inspection.StaleOperationIDs, Checkpoint: inspection.Checkpoint,
	})
}
```

- [ ] **Step 4: 增加 DTO 类型**

在 `internal/services/conversation_task_service.go` 增加：

```go
type TaskWorkspaceChangeDTO struct {
	Kind string `json:"kind"`
	Path string `json:"path,omitempty"`
}

type TaskWorkspaceNoticeDTO struct {
	Summary     string                  `json:"summary"`
	ReconciledAt string                 `json:"reconciledAt"`
	Changes     []TaskWorkspaceChangeDTO `json:"changes"`
}
```

在 `ConversationTaskDTO` 中增加：

```go
	WorkspaceNotice *TaskWorkspaceNoticeDTO `json:"workspaceNotice,omitempty"`
```

- [ ] **Step 5: 填充通知**

在 `taskDTO` 读取检查点的分支中增加：

```go
		if err == nil {
			dto.CheckpointSummary = checkpoint.Summary
			reconciliation, err := s.taskRepo.GetWorkspaceReconciliation(ctx, task.ConversationID, task.ID, checkpoint.ID)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return nil, err
			}
			if err == nil {
				notice := &TaskWorkspaceNoticeDTO{Summary: checkpoint.Summary, ReconciledAt: reconciliation.CreatedAt.Format(time.RFC3339Nano), Changes: []TaskWorkspaceChangeDTO{}}
				for _, change := range reconciliation.Changes {
					notice.Changes = append(notice.Changes, TaskWorkspaceChangeDTO{Kind: change.Kind, Path: change.Path})
				}
				dto.WorkspaceNotice = notice
			}
		}
```

- [ ] **Step 6: 写服务测试**

在 `internal/services/conversation_task_service_test.go` 增加：

```go
func TestConversationTaskDTOExposesWorkspaceNotice(t *testing.T) {
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	seedInterruptedTask(t, fixture, conversation.ID, false)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	if tasks[0].WorkspaceNotice != nil {
		t.Fatalf("unexpected notice = %+v", tasks[0].WorkspaceNotice)
	}
}
```

该测试先保证旧任务没有伪造通知；内容恢复通知由 Task 4 的引擎集成测试和 Task 6 的前端测试覆盖。

- [ ] **Step 7: 生成绑定**

```bash
wails3 generate bindings -ts -d frontend/bindings ./...
```

Expected: 更新 `frontend/bindings/walle-agent/internal/services/chatservice.ts` 及模型类型，不手改。

- [ ] **Step 8: 运行测试**

```bash
go test ./internal/agent ./internal/services -run 'TestTaskScopeRecheckAdoptsCurrentGitBaseline|TestConversationTaskDTOExposesWorkspaceNotice' -count=1
```

Expected: PASS。

- [ ] **Step 9: 提交**

```bash
git add internal/agent/conversation_task.go internal/agent/conversation_task_recheck_test.go internal/services/conversation_task_service.go internal/services/conversation_task_service_test.go frontend/bindings
git commit -m "feat(services): 暴露任务工作区同步通知"
```

---

## Task 6: 前端展示可恢复的工作区通知

**Files:**

- Create: `frontend/src/components/TaskWorkspaceNotice.vue`
- Modify: `frontend/src/components/TaskDecisionCard.vue:24-43`
- Modify: `frontend/src/composables/taskPresentation.ts:72-88`
- Modify: `frontend/src/composables/taskPresentation.ts:146-167`
- Test: `frontend/src/composables/taskPresentation.test.ts`

**Interfaces:**

- Consumes: 生成的 `ConversationTaskDTO.workspaceNotice`。
- Produces: `TaskWorkspaceNotice.vue`。

- [ ] **Step 1: 写前端失败测试**

在 `frontend/src/composables/taskPresentation.test.ts` 增加：

```ts
it('把内容变化恢复展示为同步通知而不是失败', () => {
  const task = paused('a', '补齐测试', { stopReason: 'scope_changed' })
  task.recovery.kind = 'continue_work'
  task.recovery.reasonCode = ''
  task.recovery.primaryAction = 'continue'
  task.recovery.allowedActions = ['continue', 'view_run', 'end']
  task.workspaceNotice = {
    summary: '检测到工作区外部变化，已按当前现场重建恢复基线',
    reconciledAt: '2026-12-15T09:54:14Z',
    changes: [{ kind: 'file_modified', path: 'frontend/src/App.vue' }],
  }
  expect(taskDescription(task)).toContain('进度已保留')
  expect(taskFailureDescription('workspace_changed')).toContain('身份或权限')
})
```

- [ ] **Step 2: 运行并确认失败**

```bash
cd frontend && npm test -- --run src/composables/taskPresentation.test.ts
```

Expected: FAIL，新文案尚未实现。

- [ ] **Step 3: 更新文案**

在 `frontend/src/composables/taskPresentation.ts` 中把 `recheck_workspace` 文案改为：

```ts
    case 'recheck_workspace':
      return '工作区或文件有变化，重新核对后会同步当前内容并继续。'
```

把 `workspace_changed` 失败文案改为：

```ts
    case 'workspace_changed': return '工作区身份或权限已变化，请重新核对工作区。'
```

- [ ] **Step 4: 新增通知组件**

创建 `frontend/src/components/TaskWorkspaceNotice.vue`：

```vue
<template>
  <section v-if="notice" class="workspace-notice" aria-label="工作区同步通知">
    <strong>工作区已同步</strong>
    <p>{{ notice.summary }}</p>
    <ul v-if="notice.changes.length">
      <li v-for="change in notice.changes" :key="`${change.kind}:${change.path ?? ''}`">
        <code v-if="change.path">{{ change.path }}</code>
        <span v-else>{{ changeLabel(change.kind) }}</span>
      </li>
    </ul>
  </section>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { ConversationTaskDTO } from '@/api'

const props = defineProps<{ task: ConversationTaskDTO }>()
const notice = computed(() => props.task.workspaceNotice)

function changeLabel(kind: string): string {
  if (kind === 'git') return 'Git 分支或 HEAD 已变化'
  if (kind === 'index') return '暂存区已变化'
  if (kind === 'baseline_changed' || kind === 'rechecked') return '工作区基线已更新'
  return '工作区状态已更新'
}
</script>

<style scoped>
.workspace-notice {
  display: grid;
  gap: var(--w-space-1);
  padding: var(--w-space-2);
  border: 1px solid var(--w-color-border);
  border-radius: var(--w-radius-sm);
  background: var(--w-color-surface-2);
  color: var(--w-color-text-2);
  font-size: var(--w-font-size-sm);
}
.workspace-notice p { margin: 0; }
.workspace-notice ul { margin: 0; padding-inline-start: var(--w-space-4); }
.workspace-notice code { overflow-wrap: anywhere; }
</style>
```

- [ ] **Step 5: 接入任务卡**

在 `frontend/src/components/TaskDecisionCard.vue` 的说明段落后增加：

```vue
    <TaskWorkspaceNotice :task="task" />
```

在脚本中增加：

```ts
import TaskWorkspaceNotice from './TaskWorkspaceNotice.vue'
```

- [ ] **Step 6: 运行前端测试**

```bash
cd frontend && npm test -- --run src/composables/taskPresentation.test.ts && npm run build
```

Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add frontend/src/components/TaskWorkspaceNotice.vue frontend/src/components/TaskDecisionCard.vue frontend/src/composables/taskPresentation.ts frontend/src/composables/taskPresentation.test.ts
git commit -m "feat(frontend): 展示任务工作区同步通知"
```

---

## Task 7: 避免可恢复的 file_write 拒绝升级为 internal

**Files:**

- Modify: `internal/tools/task_effect.go:27-34`
- Modify: `internal/tools/guard.go:306-309`
- Modify: `internal/tools/builtin/file_write.go:48-63`
- Test: `internal/tools/guard_error_test.go`
- Test: `internal/tools/builtin/write_tools_test.go`

**Interfaces:**

- Consumes: 现有工具守卫和文件写入回执。
- Produces: `tools.ErrToolRejected`。

- [ ] **Step 1: 写守卫测试**

在 `internal/tools/guard_error_test.go` 的 import 中增加 `fmt`，并在 `TestGuardedToolErrorPolicy` 的用例表增加：

```go
		{name: "可恢复拒绝返回工具结果", effect: EffectReported, err: fmt.Errorf("%w: 原文未匹配", ErrToolRejected)},
```

- [ ] **Step 2: 运行并确认失败**

```bash
go test ./internal/tools -run TestGuardedToolErrorPolicy -count=1
```

Expected: FAIL，当前返回 Go error。

- [ ] **Step 3: 实现可恢复拒绝**

在 `internal/tools/task_effect.go` 增加：

```go
// ErrToolRejected marks a known pre-execution rejection that the model can recover from.
var ErrToolRejected = errors.New("工具调用已拒绝")
```

在 `internal/tools/guard.go` 把错误转换条件改为：

```go
if err != nil && !fatalToolError(err) && (g.Effect == EffectNone || errors.Is(err, ErrToolRejected)) {
	return fmt.Sprintf("[工具调用失败] %s: %v", g.Name, err), nil
}
```

在 `internal/tools/builtin/file_write.go` 中，把写入前校验错误统一包装为 `tools.ErrToolRejected`：

```go
if in.OldText != nil && (in.Append || *in.OldText == "" || target.IsFullAccess()) {
	return "", fmt.Errorf("%w: 局部替换仅支持普通工作区文件，oldText 不能为空或与 append 同用", tools.ErrToolRejected)
}
```

```go
if version.Missing || version.Unavailable != "" {
	return "", fmt.Errorf("%w: 无法读取原文，局部替换已取消", tools.ErrToolRejected)
}
```

```go
if pos < 0 || pos != strings.LastIndex(version.Text, old) {
	return "", fmt.Errorf("%w: 原文未匹配或匹配多处，请读取文件后提供唯一的 oldText", tools.ErrToolRejected)
}
```

- [ ] **Step 4: 运行测试**

```bash
go test ./internal/tools ./internal/tools/builtin -run 'TestGuardedToolErrorPolicy|TestFileWrite' -count=1
```

Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/tools/task_effect.go internal/tools/guard.go internal/tools/builtin/file_write.go internal/tools/guard_error_test.go internal/tools/builtin/write_tools_test.go
git commit -m "fix(tools): 让写入前拒绝返回模型重试"
```

---

## Task 8: 更新规则、设计文档与 Windows 验收

**Files:**

- Modify: `.rule/engineering-contract.md:130-141`
- Modify: `docs/m7-work-items.md:78-92`
- Modify: `docs/m7-work-items.md:120-127`
- Modify: `internal/workitem/task_auto_continue_test.go:35-35`
- Modify: `internal/agent/conversation_task_test.go:189-215`

**Interfaces:**

- Consumes: Task 1–7 的最终行为。
- Produces: 更新后的契约、W5 验收和回归测试。

- [ ] **Step 1: 更新工程契约**

在 `.rule/engineering-contract.md` §5.7 的续作条款后增加：

```markdown
- 续作启动复核必须区分工作区身份变化与内容变化。目录身份、项目归属、有效根或当前权限失效时返回 `workspace_changed` 并阻止执行；文件内容、Git HEAD/分支、暂存区或未跟踪状态变化属于可恢复内容变化，须在模型调用前原子记录恢复证据、标记过期回执、重建检查点并同步任务修订，然后基于当前现场继续。恢复记录只保存路径、类型和哈希等必要元数据，禁止保存文件正文或原始工具参数。内容变化不得伪装成执行失败，也不得自动重放结果未知的操作。
```

- [ ] **Step 2: 更新 M7 设计**

把 `docs/m7-work-items.md` §4.2 中现有 `scope_changed` 段落替换为：

```markdown
`scope_changed` 是工作区身份或权限失效时的安全保护。续作启动前，Harness 先核对会话、任务、有效目录和目录身份；这些要素变化时阻止直接续跑。文件内容、Git HEAD/分支、暂存区和未跟踪状态变化属于可恢复内容变化：Harness 在模型调用前原子保存恢复记录，将受影响的成功文件回执标记为过期，按当前现场重建检查点并同步任务修订，然后让 Agent 重新读取相关文件继续。用户显式点击「重新核对工作区」时执行同一恢复流程；存在未知副作用时，恢复后仍进入待核验。整个流程不调用模型、不重放操作。
```

把 W5 的通过标准改为：

```markdown
| W5 | 在同一会话改变有关文件、暂存内容或分支；另行替换非 Git 项目目录身份、撤权或使完全访问过期。用项目外的临时文件与受管 Shell 验证旧授权，并回归两档审批。 | 文件和 Git 内容变化在原任务内恢复并继续，界面显示同步通知，不产生 `workspace_changed` 失败 Run；目录身份、端点和工具失效时阻止相应执行。旧「完全访问」回执不产生新授权。文件和 Shell 操作按本轮实际档位进入审批或使用新签发的单轮授权。 |
```

- [ ] **Step 3: 更新旧回归断言**

把 `internal/agent/conversation_task_test.go` 中外部修改后期望 `scope_changed` 的断言改为期望续作成功，并断言旧操作 `EvidenceStale=true`、模型调用次数增加到 2、文件没有被自动重写。

把 `internal/workitem/task_auto_continue_test.go` 中 `scope changed` 用例保留为硬停止回归，并新增 `content drift reconciled` 用例，期望自动续作资格保持。

- [ ] **Step 4: 运行完整检查**

```bash
gofmt -w internal/storage/task_checkpoint_repo.go internal/storage/task_operation_repo.go internal/storage/task_terminal_repo.go internal/storage/task_workspace_reconciliation_repo.go internal/storage/task_workspace_reconciliation_repo_test.go internal/workitem/reconciliation.go internal/workitem/reconciliation_test.go internal/plan/baseline.go internal/plan/baseline_test.go internal/agent/conversation_task.go internal/agent/engine.go internal/agent/task_workspace_reconcile.go internal/agent/task_workspace_reconcile_test.go internal/agent/conversation_task_test.go internal/agent/conversation_task_recheck_test.go internal/services/conversation_task_service.go internal/services/conversation_task_service_test.go internal/tools/task_effect.go internal/tools/guard.go internal/tools/builtin/file_write.go internal/tools/guard_error_test.go internal/tools/builtin/write_tools_test.go internal/workitem/task_auto_continue_test.go
go build ./...
go vet ./...
go test ./internal/...
cd frontend && npm run build && npm test
```

Expected: 全部 PASS。

- [ ] **Step 5: Windows 原生验收**

使用隔离 `WALLE_DATA_DIR` 构建 Windows EXE，执行：

1. 模型创建任务并成功写入 `receipt.txt`。
2. 外部把 `receipt.txt` 改为其他内容。
3. 点击继续，确认没有 `workspace_changed` 失败卡，任务卡显示“工作区已同步”。
4. 确认模型收到当前文件内容，旧回执标记过期，文件未被自动重放。
5. 修改 Git HEAD 后继续，确认同样同步并继续。
6. 替换项目目录身份后继续，确认返回 `workspace_changed` 且模型调用次数为 0。
7. 注入未知副作用后改变文件并复核，确认同步后仍要求核验未知操作。

- [ ] **Step 6: 提交**

```bash
git add .rule/engineering-contract.md docs/m7-work-items.md internal/workitem/task_auto_continue_test.go internal/agent/conversation_task_test.go
git commit -m "docs(rule): 明确工作区内容变化恢复契约"
```

---

## 验收清单

- [ ] 文件内容变化不会产生 `workspace_changed` 失败 Run。
- [ ] Git HEAD、分支、暂存区和未跟踪状态变化不会产生 `workspace_changed` 失败 Run。
- [ ] 目录身份、项目归属、有效根或权限变化仍硬停止。
- [ ] 恢复事务提交前没有模型、工具或执行型 Hook 调用。
- [ ] 旧文件回执保留原证据并标记过期，不被删除或伪装为当前事实。
- [ ] 恢复上下文只包含必要路径和变化类型，不包含文件正文。
- [ ] 未知副作用不会被内容恢复自动结算。
- [ ] 重复恢复请求按任务修订和活动 Run 约束返回可判定结果。
- [ ] 旧检查点没有 `baseline_json` 时通过通用基线变化恢复。
- [ ] 前端显示信息型同步通知，不显示红色执行失败。
- [ ] `file_write` 原文不匹配时返回模型可恢复的工具结果，不再升级为 `internal`。

## 实施结果与修订（2026-12-15）

最终实现保留本计划的主架构，并在代码审查后完成以下修订：

- 启动前目录不可达或身份读取失败时，使用任务保存的作用域创建失败 Run，再进入统一的工作区准入检查，确保终态为 `workspace_changed` 且不调用模型。
- 基线捕获超时、Git 未合并索引和暂时 I/O 失败使用 `workspace_inspection_failed / temporary_failure`；只有目录身份、有效根、权限和不安全路径变化使用 `workspace_changed`。
- 文件原子替换、父路径类型变化和文件类型变化按可恢复内容变化记录；符号链接和特殊文件仍硬停止。
- `file_write` 的执行前拒绝持久化为非阻塞的已接受失败，并跳过后置 Hook，避免模型修正重试后任务无法完成。
- 移除检查点回执的 128 条上限，基线覆盖所有已提交回执路径。
- `TaskOperationDTO` 暴露 `evidenceStale`，任务卡显示“历史回执已过期”。
- 工作区通知按 `kind + path` 去重并同时显示变化类型和路径。
- 未知副作用与内容漂移的组合回归已纳入提交。
- Windows 原生 GUI 已验证文件漂移、Git HEAD 漂移、目录身份替换、同步通知和未知副作用复核。
