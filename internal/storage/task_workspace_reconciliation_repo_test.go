package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
)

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
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID,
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
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: first.ID,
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
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: second.ID,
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
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID,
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
