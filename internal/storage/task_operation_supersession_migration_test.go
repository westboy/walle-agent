package storage

import (
	"context"
	"testing"
	"time"
)

func TestTaskOperationSupersessionMigrationConstraintsAndCascade(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("迁移约束"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "写入", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	begin := func(key string) *TaskOperation {
		t.Helper()
		operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
			ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: key, KeyVersion: 2,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID, Scope: f.conv.WorkspacePath,
		})
		if err != nil {
			t.Fatal(err)
		}
		return operation
	}
	rejected := begin("rejected")
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: rejected.ID, AttemptID: rejected.AttemptID,
		Status: TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
	replacement := begin("replacement")
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: replacement.ID, AttemptID: replacement.AttemptID,
		Status: TaskOperationSucceeded, Evidence: `{"path":"a.txt"}`, TargetPath: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
	rejected, err := scanTaskOperation(f.db.SQL.QueryRowContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+` WHERE o.id=?`, rejected.ID))
	if err != nil {
		t.Fatal(err)
	}
	replacement, err = scanTaskOperation(f.db.SQL.QueryRowContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+` WHERE o.id=?`, replacement.ID))
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.GetByRun(ctx, f.conv.ID, run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	settlementRevision := task.Revision + 1
	now := time.Now().UTC()
	if _, err := f.db.SQL.ExecContext(ctx, `UPDATE conversation_tasks SET revision=?,updated_at=? WHERE id=?`, settlementRevision, now, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SQL.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
		(operation_id,task_revision,decision,evidence,run_id,attempt_id,created_at) VALUES (?,?,?,?,?,?,?)`,
		rejected.ID, settlementRevision, TaskOperationSuperseded, "migration-test", run.Run.ID, rejected.AttemptID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.SQL.ExecContext(ctx, `INSERT INTO conversation_task_operation_supersessions
		(rejected_operation_id,rejected_result_revision,replacement_operation_id,replacement_result_revision,task_revision,reason_code)
		VALUES (?,?,?,?,?,?)`, rejected.ID, rejected.ResultRevision, replacement.ID, replacement.ResultRevision, settlementRevision, "same_path_success"); err != nil {
		t.Fatal(err)
	}
	rejected, err = scanTaskOperation(f.db.SQL.QueryRowContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+` WHERE o.id=?`, rejected.ID))
	if err != nil {
		t.Fatal(err)
	}
	if rejected.SupersessionReasonCode != "same_path_success" || rejected.ReplacementOperationID != replacement.ID || rejected.ReplacementResultRevision != replacement.ResultRevision {
		t.Fatalf("supersession read model = %+v", rejected)
	}
	if _, err := f.db.SQL.ExecContext(ctx, `INSERT INTO conversation_task_operation_supersessions
		(rejected_operation_id,rejected_result_revision,replacement_operation_id,replacement_result_revision,task_revision,reason_code)
		VALUES (?,?,?,?,?,?)`, rejected.ID, replacement.ResultRevision, replacement.ID, rejected.ResultRevision, settlementRevision, "invalid_order"); err == nil {
		t.Fatal("invalid revision order was accepted")
	}
	if _, err := f.db.SQL.ExecContext(ctx, `INSERT INTO conversation_task_operation_supersessions
		(rejected_operation_id,rejected_result_revision,replacement_operation_id,replacement_result_revision,task_revision,reason_code)
		VALUES (?,?,?,?,?,?)`, rejected.ID, rejected.ResultRevision, replacement.ID, replacement.ResultRevision, settlementRevision+1, "missing_resolution"); err == nil {
		t.Fatal("missing settlement resolution was accepted")
	}
	if _, err := f.db.SQL.ExecContext(ctx, `DELETE FROM conversation_task_operations WHERE id=?`, rejected.ID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := f.db.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM conversation_task_operation_supersessions`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("supersession cascade count=%d err=%v", count, err)
	}
}
