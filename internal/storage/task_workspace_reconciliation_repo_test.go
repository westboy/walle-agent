package storage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"time"
)

func TestTaskWorkspaceReconciliationUpgradeFromEitherVersion32(t *testing.T) {
	for _, script := range []string{"0032_file_write_operation_rejection.sql", "0035_task_workspace_reconciliation.sql"} {
		t.Run(script, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("WALLE_DATA_DIR", dir)
			legacy, err := openSQLite(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer legacy.Close()
			if _, err := legacy.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
				t.Fatal(err)
			}
			entries, err := fs.Glob(migrationsFS, "migrations/*.sql")
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				var version int
				if _, err := fmt.Sscanf(entry, "migrations/%d_", &version); err != nil {
					t.Fatal(err)
				}
				if version > 32 {
					break
				}
				if version == 32 {
					entry = "migrations/" + script
				}
				content, err := migrationsFS.ReadFile(entry)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := legacy.Exec(string(content)); err != nil {
					t.Fatal(err)
				}
				if _, err := legacy.Exec(`INSERT INTO schema_migrations VALUES (?,CURRENT_TIMESTAMP)`, version); err != nil {
					t.Fatal(err)
				}
			}
			if err := legacy.Close(); err != nil {
				t.Fatal(err)
			}
			for attempt := range 2 {
				db, err := Open()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.SQL.Exec(`SELECT not_started,target_path,key_version,evidence_stale FROM conversation_task_operations LIMIT 0`); err != nil {
					t.Fatal(err)
				}
				if attempt == 1 && db.AppliedMigrations() != 0 {
					t.Fatal("重复打开数据库又执行了迁移")
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestTaskWorkspaceReconciliationMigration(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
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
	if err := rows.Err(); err != nil {
		t.Fatal(err)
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
	if err := rows.Err(); err != nil {
		t.Fatal(err)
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
	if err := db.SQL.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_task_workspace_reconciliations_task'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("reconciliation task index missing")
	}
}

func TestTaskCheckpointPersistsBaselineJSON(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("保存工作区基线"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "写入回执", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "file:receipt",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: "receipt.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	const baselineJSON = `{"files":[{"path":"receipt.txt","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`
	digest := strings.Repeat("a", 64)
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "文件写入完成",
		Checkpoint: &TaskCheckpointInput{
			Step: "baseline_saved", Summary: "保存可比较基线", OperationIDs: []string{operation.ID},
			BaselineDigest: digest, BaselineJSON: baselineJSON,
		},
	}); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.Get(ctx, f.conv.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := f.tasks.GetCheckpoint(ctx, f.conv.ID, task.ID, task.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint.BaselineJSON != baselineJSON || checkpoint.BaselineDigest != digest || len(checkpoint.OperationIDs) != 1 || checkpoint.OperationIDs[0] != operation.ID {
		t.Fatalf("checkpoint baseline = %+v", checkpoint)
	}
}

func TestTaskOperationReadsEvidenceStale(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("记录文件回执"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "写入回执", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "file:receipt",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: "receipt.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	operations, err := f.tasks.ListOperations(ctx, f.conv.ID, operation.TaskID)
	if err != nil || len(operations) != 1 || operations[0].EvidenceStale {
		t.Fatalf("new operation evidence = %+v, %v", operations, err)
	}
	if _, err := f.db.SQL.ExecContext(ctx, `UPDATE conversation_task_operations SET evidence_stale = 1 WHERE id = ?`, operation.ID); err != nil {
		t.Fatal(err)
	}
	operations, err = f.tasks.ListOperations(ctx, f.conv.ID, operation.TaskID)
	if err != nil || len(operations) != 1 || !operations[0].EvidenceStale {
		t.Fatalf("stale operation evidence = %+v, %v", operations, err)
	}
}

func TestTaskCheckpointInheritsBaselineJSON(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("继承工作区基线"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "写入回执", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	first, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "file:first",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: "first.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	const baselineJSON = `{"files":[{"path":"first.txt","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`
	digest := strings.Repeat("a", 64)
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: first.ID, AttemptID: first.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "第一份回执",
		Checkpoint: &TaskCheckpointInput{
			Step: "baseline_saved", Summary: "保存基线", OperationIDs: []string{first.ID},
			BaselineDigest: digest, BaselineJSON: baselineJSON,
		},
	}); err != nil {
		t.Fatal(err)
	}
	second, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "file:second",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: "second.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: second.ID, AttemptID: second.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "第二份回执",
		Checkpoint: &TaskCheckpointInput{Step: "baseline_inherited", Summary: "继承基线"},
	}); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.Get(ctx, f.conv.ID, first.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := f.tasks.GetCheckpoint(ctx, f.conv.ID, task.ID, task.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint.BaselineJSON != baselineJSON || checkpoint.BaselineDigest != digest || len(checkpoint.OperationIDs) != 1 || checkpoint.OperationIDs[0] != first.ID {
		t.Fatalf("inherited checkpoint baseline = %+v", checkpoint)
	}
}

func TestTaskCheckpointRejectsInvalidBaselineJSON(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		data string
	}{
		{name: "invalid JSON", data: `{"files":`},
		{name: "oversized JSON", data: `{"padding":"` + strings.Repeat("a", 1<<20) + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			run := prepareTaskTestRun(t, f, f.input("校验工作区基线"))
			item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "写入回执", Status: WorkItemInProgress}
			if err := f.items.CreateForExecution(ctx, item); err != nil {
				t.Fatal(err)
			}
			operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "file:receipt",
				ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: "receipt.txt",
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
				Status: TaskOperationSucceeded, Evidence: "文件写入完成",
				Checkpoint: &TaskCheckpointInput{Step: "baseline_saved", Summary: "保存基线", BaselineJSON: tt.data},
			}); !errors.Is(err, ErrTaskConflict) {
				t.Fatalf("baseline validation error = %v", err)
			}
			operations, err := f.tasks.ListOperations(ctx, f.conv.ID, operation.TaskID)
			if err != nil || len(operations) != 1 || operations[0].Status != TaskOperationPending {
				t.Fatalf("failed checkpoint did not roll back operation = %+v, %v", operations, err)
			}
		})
	}
}

func TestReconcileWorkspaceCommitsEvidenceAndCheckpointTogether(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	run := prepareTaskTestRun(t, f, f.input("原始工作请求")).Run
	operation := seedSucceededFileOperation(t, f, run)
	task, err := f.tasks.Get(ctx, f.conv.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint := TaskCheckpointInput{Step: "workspace_reconciled", Summary: "已按当前现场重建恢复基线", OperationIDs: []string{operation.ID}}
	updated, err := f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
		ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: run.ID,
		ExpectedActiveRunID: run.ID, ExpectedRevision: task.Revision,
		Changes:           []TaskWorkspaceChange{{Kind: "file_modified", Path: "receipt.txt", OperationID: operation.ID}},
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
	if stored.WorkspaceReconciliation == nil || stored.WorkspaceReconciliation.ID != reconciliation.ID {
		t.Fatalf("resume reconciliation = %+v", stored.WorkspaceReconciliation)
	}
}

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
		ConversationID: f.conv.ID, RunID: run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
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

func TestReconcileWorkspaceRejectsForeignSourceRun(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	prepared := prepareTaskTestRun(t, f, f.input("原始工作请求"))
	operation := seedSucceededFileOperation(t, f, prepared.Run)
	finishTaskTestRun(t, f, prepared, StatusError, RunStopScopeChanged, false)
	task, err := f.tasks.Get(ctx, f.conv.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}

	foreign := &Conversation{Title: "其他会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(f.db).Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	foreignInput := f.input("其他会话请求")
	foreignInput.ConversationID = foreign.ID
	foreignInput.WorkspacePath = foreign.WorkspacePath
	foreignRun := prepareTaskTestRun(t, f, foreignInput).Run

	_, err = f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
		ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: foreignRun.ID,
		ExpectedRevision: task.Revision,
		Changes:          []TaskWorkspaceChange{{Kind: "rechecked"}},
		Checkpoint:       TaskCheckpointInput{Step: "workspace_rechecked", Summary: "工作区复核通过"},
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign source run error = %v", err)
	}
	stored, err := f.tasks.Get(ctx, f.conv.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != ConversationTaskNeedsReview || stored.StopReason != RunStopScopeChanged || stored.Revision != task.Revision {
		t.Fatalf("foreign source run changed task = %+v", stored)
	}
}

func TestReconcileWorkspaceRejectsOlderSourceRunForActiveAttempt(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	first := prepareTaskTestRun(t, f, f.input("原始工作请求"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "继续处理", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopIterationLimit, false)
	task, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	resume := f.input("继续当前任务")
	resume.TaskContinuation = &TaskContinuationInput{TaskID: task.ID, ExpectedRevision: task.Revision, RequestID: "active-reconciliation"}
	active := prepareTaskTestRun(t, f, resume).Run
	operation := seedSucceededFileOperation(t, f, active)
	task, err = f.tasks.Get(ctx, f.conv.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	activeBefore, err := f.runs.Get(ctx, active.ID)
	if err != nil {
		t.Fatal(err)
	}

	_, err = f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
		ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: first.Run.ID,
		ExpectedActiveRunID: active.ID, ExpectedRevision: task.Revision,
		Changes:           []TaskWorkspaceChange{{Kind: "file_modified", Path: "receipt.txt", OperationID: operation.ID}},
		StaleOperationIDs: []string{operation.ID},
		Checkpoint:        TaskCheckpointInput{Step: "workspace_reconciled", Summary: "已按当前现场重建恢复基线", OperationIDs: []string{operation.ID}},
	})
	if !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("older source run error = %v", err)
	}
	stored, err := f.tasks.Get(ctx, f.conv.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Revision != task.Revision || stored.CheckpointID != task.CheckpointID {
		t.Fatalf("older source run changed task = %+v", stored)
	}
	activeAfter, err := f.runs.Get(ctx, active.ID)
	if err != nil {
		t.Fatal(err)
	}
	if activeAfter.CheckpointID != activeBefore.CheckpointID || activeAfter.TaskRevision != activeBefore.TaskRevision {
		t.Fatalf("older source run advanced active checkpoint = %+v", activeAfter)
	}
	operations, err := f.tasks.ListOperations(ctx, f.conv.ID, task.ID)
	if err != nil || len(operations) != 1 || operations[0].EvidenceStale {
		t.Fatalf("older source run changed evidence = %+v, %v", operations, err)
	}
}

func TestReconcileWorkspaceCommits129Changes(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	run := prepareTaskTestRun(t, f, f.input("批量恢复外部变化")).Run
	changes := make([]TaskWorkspaceChange, 0, 129)
	staleOperationIDs := make([]string, 0, 129)
	var taskID string
	for i := 0; i < 129; i++ {
		path := fmt.Sprintf("receipt-%03d.txt", i)
		operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
			ConversationID: f.conv.ID, RunID: run.ID, OperationKey: "file:" + path,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: path,
		})
		if err != nil {
			t.Fatal(err)
		}
		evidence := fmt.Sprintf(`{"path":%q,"sha256":%q}`, path, strings.Repeat("a", 64))
		if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
			ConversationID: f.conv.ID, RunID: run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
			Status: TaskOperationSucceeded, Evidence: evidence,
		}); err != nil {
			t.Fatal(err)
		}
		if taskID == "" {
			taskID = operation.TaskID
		}
		changes = append(changes, TaskWorkspaceChange{Kind: "file_modified", Path: path, OperationID: operation.ID})
		staleOperationIDs = append(staleOperationIDs, operation.ID)
	}
	task, err := f.tasks.Get(ctx, f.conv.ID, taskID)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
		ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: run.ID,
		ExpectedActiveRunID: run.ID, ExpectedRevision: task.Revision,
		Changes: changes, StaleOperationIDs: staleOperationIDs,
		Checkpoint: TaskCheckpointInput{Step: "workspace_reconciled", Summary: "批量恢复外部变化", OperationIDs: staleOperationIDs[:1]},
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Revision != task.Revision+1 {
		t.Fatalf("task revision = %d, want %d", updated.Revision, task.Revision+1)
	}
	stored, err := f.items.ResumeFacts(ctx, f.conv.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Operations) != 129 {
		t.Fatalf("operations = %d, want 129", len(stored.Operations))
	}
	for _, operation := range stored.Operations {
		if !operation.EvidenceStale {
			t.Fatalf("operation %s was not marked stale", operation.ID)
		}
	}
	reconciliation, err := f.tasks.GetWorkspaceReconciliation(ctx, f.conv.ID, task.ID, updated.CheckpointID)
	if err != nil || len(reconciliation.Changes) != 129 {
		t.Fatalf("reconciliation changes = %d, err = %v", len(reconciliation.Changes), err)
	}
}

func TestTaskTerminalCheckpointIncludesAllCommittedOperationIDs(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	prepared := prepareTaskTestRun(t, f, f.input("批量提交检查点"))
	run := prepared.Run
	var taskID string
	for i := 0; i < 129; i++ {
		path := fmt.Sprintf("receipt-%03d.txt", i)
		operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
			ConversationID: f.conv.ID, RunID: run.ID, OperationKey: "file:" + path,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: path,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
			ConversationID: f.conv.ID, RunID: run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
			Status: TaskOperationSucceeded, Evidence: `{"summary":"文件写入完成"}`,
		}); err != nil {
			t.Fatal(err)
		}
		taskID = operation.TaskID
	}
	if err := f.runs.Finish(ctx, FinishRunInput{
		RunID: run.ID, ConversationID: f.conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusError, StopReason: RunStopIterationLimit,
	}); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.Get(ctx, f.conv.ID, taskID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := f.tasks.GetCheckpoint(ctx, f.conv.ID, taskID, task.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if len(checkpoint.OperationIDs) != 129 {
		t.Fatalf("terminal checkpoint operation IDs = %d, want 129", len(checkpoint.OperationIDs))
	}
}

func TestLatestWorkspaceReconciliationForRunSurvivesLaterCheckpoint(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	run, task, record := seedFinishedReconciledTaskRun(t, f)
	current, err := f.tasks.GetCheckpoint(ctx, f.conv.ID, task.ID, task.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if current.ID == record.CheckpointID || current.Summary != "续作执行完成检查点" {
		t.Fatalf("later checkpoint = %+v, reconciliation = %+v", current, record)
	}
	latest, err := f.tasks.GetLatestWorkspaceReconciliationForRun(ctx, f.conv.ID, task.ID, task.LatestRunID)
	if err != nil || latest.ID != record.ID || latest.SourceRunID != run.Run.ID {
		t.Fatalf("latest reconciliation = %+v, err = %v", latest, err)
	}
	if _, err := f.tasks.GetLatestWorkspaceReconciliationForRun(ctx, "foreign-conversation", task.ID, task.LatestRunID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign conversation error = %v", err)
	}
}

func TestLatestWorkspaceReconciliationForRunDisappearsForNewerRun(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	first, task, _ := seedFinishedReconciledTaskRun(t, f)
	resume := f.input("后续独立执行")
	resume.TaskContinuation = &TaskContinuationInput{TaskID: task.ID, ExpectedRevision: task.Revision, RequestID: "newer-without-reconciliation"}
	newer := prepareTaskTestRun(t, f, resume)
	finishTaskTestRun(t, f, newer, StatusError, RunStopIterationLimit, false)
	task, err := f.tasks.Get(ctx, f.conv.ID, task.ID)
	if err != nil || task.LatestRunID != newer.Run.ID {
		t.Fatalf("task after newer run = %+v, err = %v", task, err)
	}
	if _, err := f.tasks.GetLatestWorkspaceReconciliationForRun(ctx, f.conv.ID, task.ID, task.LatestRunID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("newer run reconciliation error = %v", err)
	}
	if _, err := f.tasks.GetLatestWorkspaceReconciliationForRun(ctx, f.conv.ID, task.ID, first.Run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("older run reconciliation error = %v", err)
	}
}

func TestLatestWorkspaceReconciliationForRunPrefersTaskRevisionOverTimestamp(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	prepared := prepareTaskTestRun(t, f, f.input("同一执行多次恢复"))
	operation := seedSucceededFileOperation(t, f, prepared.Run)
	task, err := f.tasks.Get(ctx, f.conv.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	firstTask, err := f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
		ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: prepared.Run.ID,
		ExpectedActiveRunID: prepared.Run.ID, ExpectedRevision: task.Revision,
		Changes:           []TaskWorkspaceChange{{Kind: "file_modified", Path: "receipt.txt", OperationID: operation.ID}},
		StaleOperationIDs: []string{operation.ID},
		Checkpoint:        TaskCheckpointInput{Step: "workspace_reconciled", Summary: "第一次恢复", OperationIDs: []string{operation.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.tasks.GetWorkspaceReconciliation(ctx, f.conv.ID, task.ID, firstTask.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	secondTask, err := f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
		ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: prepared.Run.ID,
		ExpectedActiveRunID: prepared.Run.ID, ExpectedRevision: firstTask.Revision,
		Changes:    []TaskWorkspaceChange{{Kind: "rechecked"}},
		Checkpoint: TaskCheckpointInput{Step: "workspace_reconciled", Summary: "第二次恢复", OperationIDs: []string{operation.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.tasks.GetWorkspaceReconciliation(ctx, f.conv.ID, task.ID, secondTask.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if second.TaskRevision <= first.TaskRevision {
		t.Fatalf("reconciliation revisions = %d, %d", first.TaskRevision, second.TaskRevision)
	}
	if _, err := f.db.SQL.ExecContext(ctx, `UPDATE conversation_task_workspace_reconciliations SET created_at=? WHERE id=?`, first.CreatedAt.Add(-time.Hour), second.ID); err != nil {
		t.Fatal(err)
	}
	latest, err := f.tasks.GetLatestWorkspaceReconciliationForRun(ctx, f.conv.ID, task.ID, prepared.Run.ID)
	if err != nil || latest.ID != second.ID {
		t.Fatalf("latest reconciliation = %+v, want %s, err = %v", latest, second.ID, err)
	}
}

func seedFinishedReconciledTaskRun(t *testing.T, f *taskRepositoryFixture) (*PreparedRunRecord, *ConversationTask, *TaskWorkspaceReconciliation) {
	t.Helper()
	ctx := context.Background()
	prepared := prepareTaskTestRun(t, f, f.input("原始工作请求"))
	operation := seedSucceededFileOperation(t, f, prepared.Run)
	task, err := f.tasks.Get(ctx, f.conv.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	reconciled, err := f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
		ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: prepared.Run.ID,
		ExpectedActiveRunID: prepared.Run.ID, ExpectedRevision: task.Revision,
		Changes:           []TaskWorkspaceChange{{Kind: "file_modified", Path: "receipt.txt", OperationID: operation.ID}},
		StaleOperationIDs: []string{operation.ID},
		Checkpoint:        TaskCheckpointInput{Step: "workspace_reconciled", Summary: "已按当前现场重建恢复基线", OperationIDs: []string{operation.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	record, err := f.tasks.GetWorkspaceReconciliation(ctx, f.conv.ID, task.ID, reconciled.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Finish(ctx, FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusError, StopReason: RunStopIterationLimit,
		Checkpoint: &TaskCheckpointInput{Step: "attempt_finished", Summary: "续作执行完成检查点"},
	}); err != nil {
		t.Fatal(err)
	}
	task, err = f.tasks.Get(ctx, f.conv.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	return prepared, task, record
}
