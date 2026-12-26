package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRejectedOperationRetryPreservesResolutionHistory(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("修正文件编辑"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "编辑文件", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	input := TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "canonical", KeyVersion: 2,
		ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID}
	operation, err := f.items.BeginOperation(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationID: operation.ID, AttemptID: operation.AttemptID, Status: TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt"}); err != nil {
		t.Fatal(err)
	}
	retry, err := f.items.BeginOperation(ctx, input)
	if err != nil || retry.ID != operation.ID || retry.Status != TaskOperationPending || retry.RetryOf != "" {
		t.Fatalf("rejected retry = %+v, %v", retry, err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationID: retry.ID, AttemptID: retry.AttemptID, Status: TaskOperationSucceeded, Evidence: `{"path":"a.txt"}`, TargetPath: "a.txt"}); err != nil {
		t.Fatal(err)
	}
	rows, err := f.db.SQL.Query(`SELECT decision FROM conversation_task_operation_resolutions WHERE operation_id=? ORDER BY task_revision`, operation.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var decisions []string
	for rows.Next() {
		var decision string
		if err := rows.Scan(&decision); err != nil {
			t.Fatal(err)
		}
		decisions = append(decisions, decision)
	}
	if len(decisions) != 3 || decisions[0] != "failed" || decisions[1] != "retry_rejected" || decisions[2] != "succeeded" {
		t.Fatalf("resolution history = %v", decisions)
	}
}

func TestActualFailureAllowsModelDrivenRetry(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("执行失败写入"))
	input := TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "actual-failure", KeyVersion: 2,
		ToolName: "file_write", ToolIdentity: "builtin:file_write"}
	operation, err := f.items.BeginOperation(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationID: operation.ID, AttemptID: operation.AttemptID, Status: TaskOperationFailed, Evidence: "write failed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.BeginOperation(ctx, input); err != nil {
		t.Fatalf("known failure blocked a model-driven retry = %v", err)
	}
}

func TestFileWriteRejectionSupersedeRequiresSameItemAndPath(t *testing.T) {
	ctx := context.Background()
	newFixture := func(t *testing.T) (*taskRepositoryFixture, *PreparedRunRecord, *WorkItem) {
		f := newTaskRepositoryFixture(t)
		run := prepareTaskTestRun(t, f, f.input("替代文件拒绝"))
		item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "编辑目标", Status: WorkItemCompleted}
		if err := f.items.CreateForExecution(ctx, item); err != nil {
			t.Fatal(err)
		}
		return f, run, item
	}
	record := func(t *testing.T, f *taskRepositoryFixture, runID, key string, version int, item *WorkItem, status TaskOperationStatus, notStarted bool, path string) string {
		t.Helper()
		op, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: runID, OperationKey: key, KeyVersion: version,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: runID,
			OperationID: op.ID, AttemptID: op.AttemptID, Status: status, Evidence: path, NotStarted: notStarted, TargetPath: path}); err != nil {
			t.Fatal(err)
		}
		return op.ID
	}
	complete := func(f *taskRepositoryFixture, run *PreparedRunRecord, rejected string, ids ...string) error {
		_, err := f.items.RecordCompletion(ctx, f.conv.ID, run.Run.ID, TaskCompletionInput{RequestID: "fixture-completion", ExpectedRevision: f.completionRevision(t, run.Run.ID),
			Summary: "编辑完成", Evidence: "已核对目标文件", SupersededOperationIDs: ids})
		return err
	}

	t.Run("无关路径成功不能替代", func(t *testing.T) {
		f, run, item := newFixture(t)
		rejected := record(t, f, run.Run.ID, "reject-a", 2, item, TaskOperationFailed, true, "a.txt")
		record(t, f, run.Run.ID, "success-b", 2, item, TaskOperationSucceeded, false, "b.txt")
		if err := complete(f, run, rejected, rejected); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("unrelated success superseded rejection: %v", err)
		}
	})

	t.Run("过期的同路径成功回执不能替代", func(t *testing.T) {
		f, run, item := newFixture(t)
		rejected := record(t, f, run.Run.ID, "reject-a", 2, item, TaskOperationFailed, true, "a.txt")
		success := record(t, f, run.Run.ID, "success-a", 2, item, TaskOperationSucceeded, false, "a.txt")
		task, err := f.tasks.GetByRun(ctx, f.conv.ID, run.Run.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
			ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: run.Run.ID,
			ExpectedActiveRunID: run.Run.ID, ExpectedRevision: task.Revision,
			Changes:           []TaskWorkspaceChange{{Kind: "file_deleted", Path: "a.txt", OperationID: success}},
			StaleOperationIDs: []string{success}, Checkpoint: TaskCheckpointInput{Step: "workspace_reconciled"},
		}); err != nil {
			t.Fatal(err)
		}
		if err := complete(f, run, rejected, rejected); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("stale success superseded rejection: %v", err)
		}
	})

	t.Run("不同工作项同路径成功不能替代", func(t *testing.T) {
		f, run, item := newFixture(t)
		other := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "其他编辑", Status: WorkItemCompleted}
		if err := f.items.CreateForExecution(ctx, other); err != nil {
			t.Fatal(err)
		}
		rejected := record(t, f, run.Run.ID, "reject-a", 2, item, TaskOperationFailed, true, "a.txt")
		record(t, f, run.Run.ID, "success-a-other", 2, other, TaskOperationSucceeded, false, "a.txt")
		if err := complete(f, run, rejected, rejected); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("other item success superseded rejection: %v", err)
		}
	})

	t.Run("先登记后完成的成功可以替代", func(t *testing.T) {
		f, run, item := newFixture(t)
		succeeded, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			OperationKey: "success-registered-first", KeyVersion: 2, ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID})
		if err != nil {
			t.Fatal(err)
		}
		rejected, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			OperationKey: "reject-registered-later", KeyVersion: 2, ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			OperationID: rejected.ID, AttemptID: rejected.AttemptID, Status: TaskOperationFailed, Evidence: "a.txt", NotStarted: true, TargetPath: "a.txt"}); err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			OperationID: succeeded.ID, AttemptID: succeeded.AttemptID, Status: TaskOperationSucceeded, Evidence: "a.txt", TargetPath: "a.txt"}); err != nil {
			t.Fatal(err)
		}
		if err := complete(f, run, rejected.ID, rejected.ID); err != nil {
			t.Fatalf("later success could not supersede rejection: %v", err)
		}
	})

	t.Run("成功回执早于拒绝不能替代", func(t *testing.T) {
		f, run, item := newFixture(t)
		rejected, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			OperationKey: "reject-later", KeyVersion: 2, ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID})
		if err != nil {
			t.Fatal(err)
		}
		succeeded, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			OperationKey: "success-earlier", KeyVersion: 2, ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			OperationID: succeeded.ID, AttemptID: succeeded.AttemptID, Status: TaskOperationSucceeded, Evidence: "a.txt", TargetPath: "a.txt"}); err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			OperationID: rejected.ID, AttemptID: rejected.AttemptID, Status: TaskOperationFailed, Evidence: "a.txt", NotStarted: true, TargetPath: "a.txt"}); err != nil {
			t.Fatal(err)
		}
		if err := complete(f, run, rejected.ID, rejected.ID); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("earlier success superseded later rejection: %v", err)
		}
	})

	t.Run("同工作项同路径成功仍需显式替代", func(t *testing.T) {
		f, run, item := newFixture(t)
		rejected := record(t, f, run.Run.ID, "reject-a", 2, item, TaskOperationFailed, true, "a.txt")
		record(t, f, run.Run.ID, "success-a", 2, item, TaskOperationSucceeded, false, "a.txt")
		if err := complete(f, run, rejected); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("completion ignored unresolved rejection: %v", err)
		}
		if err := complete(f, run, rejected, rejected); err != nil {
			t.Fatal(err)
		}
		view, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
		if err != nil || !view.Operations[0].Superseded || view.Operations[0].Status != TaskOperationFailed {
			t.Fatalf("replacement settlement = %+v, %v", view, err)
		}
	})
}

func TestOperationKeyAliasMatchesOnlyHistoricalRows(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("兼容旧操作键"))
	legacy, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationKey: "legacy", ToolName: "file_write", ToolIdentity: "builtin:file_write", ReviewRequired: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationID: legacy.ID, AttemptID: legacy.AttemptID, Status: TaskOperationUnknown, Evidence: "legacy"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationKey: "canonical", LegacyOperationKey: "legacy", KeyVersion: 2,
		ToolName: "file_write", ToolIdentity: "builtin:file_write", ReviewRequired: true}); !errors.Is(err, ErrTaskNeedsReview) {
		t.Fatalf("legacy high-risk replay = %v", err)
	}
	finishTaskTestRun(t, f, run, StatusError, RunStopUnknownEffect, false)
	view, err := f.tasks.GetView(ctx, f.conv.ID, legacy.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{ConversationID: f.conv.ID, TaskID: legacy.TaskID,
		OperationID: legacy.ID, ExpectedRevision: view.Task.Revision, Decision: string(TaskOperationVerifiedApplied)})
	if err != nil {
		t.Fatal(err)
	}
	resume := f.input("继续新操作键")
	resume.TaskContinuation = &TaskContinuationInput{TaskID: legacy.TaskID, ExpectedRevision: resolved.Revision, RequestID: "after-legacy-review"}
	run = prepareTaskTestRun(t, f, resume)

	rejected, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationKey: "append-true", LegacyOperationKey: "shared-legacy", KeyVersion: 2,
		ToolName: "file_write", ToolIdentity: "builtin:file_write"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationID: rejected.ID, AttemptID: rejected.AttemptID, Status: TaskOperationFailed, Evidence: "invalid append", NotStarted: true, TargetPath: "a.txt"}); err != nil {
		t.Fatal(err)
	}
	corrected, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationKey: "append-false", LegacyOperationKey: "shared-legacy", KeyVersion: 2,
		ToolName: "file_write", ToolIdentity: "builtin:file_write"})
	if err != nil || corrected.ID == rejected.ID {
		t.Fatalf("new keys merged through legacy alias: %+v, %v", corrected, err)
	}
}

func TestOperationKeyCompatibilityAcrossRestart(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("重启后阻止重放"))
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationKey: "canonical", LegacyOperationKey: "legacy", KeyVersion: 2,
		ToolName: "file_write", ToolIdentity: "builtin:file_write"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationID: operation.ID, AttemptID: operation.AttemptID, Status: TaskOperationSucceeded, Evidence: "a.txt", TargetPath: "a.txt"}); err != nil {
		t.Fatal(err)
	}
	legacy, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationKey: "legacy", ToolName: "file_write", ToolIdentity: "builtin:file_write", ReviewRequired: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationID: legacy.ID, AttemptID: legacy.AttemptID, Status: TaskOperationUnknown, Evidence: "legacy"}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	items := NewWorkItemRepo(db, testTaskPolicy())
	for _, key := range []string{"canonical", "canonical-v2"} {
		input := TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: key, LegacyOperationKey: "legacy", KeyVersion: 2,
			ToolName: "file_write", ToolIdentity: "builtin:file_write"}
		if _, err := items.BeginOperation(ctx, input); !errors.Is(err, ErrTaskNeedsReview) {
			t.Fatalf("restart high-risk replay with %s key = %v", key, err)
		}
	}
}

func TestFileWriteOperationMigrationAddsRejectionColumns(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	rows, err := f.db.SQL.Query(`PRAGMA table_info(conversation_task_operations)`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	defaults := make(map[string]string)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType, defaultValue any
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			t.Fatal(err)
		}
		if defaultValue != nil {
			defaults[name.(string)] = defaultValue.(string)
		}
	}
	for column, want := range map[string]string{"not_started": "0", "target_path": "''", "key_version": "0"} {
		if got := defaults[column]; got != want {
			t.Fatalf("column %s default = %q, want %q", column, got, want)
		}
	}
}

func TestWriteConflictAllowsManagedRebaseButBlocksOverwrite(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("写冲突后局部重放"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "更新文件", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	base := TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "write-a",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID,
		Scope: f.conv.WorkspacePath, TargetPath: "a.txt",
	}
	conflict, err := f.items.BeginOperation(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: conflict.ID, AttemptID: conflict.AttemptID,
		Status: TaskOperationFailed, Evidence: "写入冲突", NotStarted: true, TargetPath: "a.txt",
		ConflictVersion: strings.Repeat("a", 64),
	}); err != nil {
		t.Fatal(err)
	}
	overwrite := base
	overwrite.OperationKey = "overwrite-a"
	overwriteOperation, err := f.items.BeginOperation(ctx, overwrite)
	if err != nil || !overwriteOperation.WriteConflict {
		t.Fatalf("full overwrite was not admitted for safe no-op/reject check: %+v, %v", overwriteOperation, err)
	}
	rebase := base
	rebase.OperationKey = "rebase-a"
	rebase.KeyVersion = 2
	replacement, err := f.items.BeginOperation(ctx, rebase)
	if err != nil || replacement.WriteConflict || replacement.RetryVersion != "" {
		t.Fatalf("managed rebase was not admitted without conflict flag: %+v, %v", replacement, err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: replacement.ID, AttemptID: replacement.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "局部重放完成", TargetPath: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUnverifiedWriteConflictLocalReplayAdmittedByJournal(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("版本不明写冲突"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "更新文件", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	input := TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "write-a",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID,
		Scope: f.conv.WorkspacePath, TargetPath: "a.txt",
	}
	conflict, err := f.items.BeginOperation(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: conflict.ID, AttemptID: conflict.AttemptID,
		Status: TaskOperationFailed, Evidence: "版本不可核验", NotStarted: true, TargetPath: "a.txt", ConflictVersion: "unverified",
	}); err != nil {
		t.Fatal(err)
	}
	// 登记层不再按 work_item_id 或旧冲突版本猜局部重放可行性，放行给 file_write 按当前磁盘可读性与唯一匹配自证。
	overwrite, err := f.items.BeginOperation(ctx, input)
	if err != nil || !overwrite.WriteConflict {
		t.Fatalf("full overwrite on unresolved conflict must keep conflict guard: %+v, %v", overwrite, err)
	}
	input.OperationKey = "rebase-a"
	input.KeyVersion = 2
	replacement, err := f.items.BeginOperation(ctx, input)
	if err != nil || replacement.WriteConflict {
		t.Fatalf("local replay admission = %+v, err = %v", replacement, err)
	}
}

func TestWriteConflictRebaseWithoutWorkItemIsAdmitted(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("无工作项写冲突"))
	input := TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "write-a",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: f.conv.WorkspacePath, TargetPath: "a.txt",
	}
	conflict, err := f.items.BeginOperation(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: conflict.ID, AttemptID: conflict.AttemptID,
		Status: TaskOperationFailed, Evidence: "写冲突", NotStarted: true, TargetPath: "a.txt", ConflictVersion: strings.Repeat("a", 64),
	}); err != nil {
		t.Fatal(err)
	}
	input.OperationKey = "rebase-a"
	input.KeyVersion = 2
	replacement, err := f.items.BeginOperation(ctx, input)
	if err != nil || replacement.WriteConflict || replacement.WorkItemID != "" {
		t.Fatalf("rebase without work item must be admitted: %+v, err = %v", replacement, err)
	}
}

func TestBeginOperationConflictGuardKeepsNonFileWriteAndMissingTargetRejected(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("非局部重放冲突守卫"))
	base := TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "write-a",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: f.conv.WorkspacePath, TargetPath: "a.txt",
	}
	conflict, err := f.items.BeginOperation(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: conflict.ID, AttemptID: conflict.AttemptID,
		Status: TaskOperationFailed, Evidence: "写冲突", NotStarted: true, TargetPath: "a.txt", ConflictVersion: strings.Repeat("a", 64),
	}); err != nil {
		t.Fatal(err)
	}
	// 同 operation_key 但缺少安全相对路径的 file_write 仍不得绕过未决冲突守卫（覆盖分支 2 的无路径拒绝）。
	noTarget := base
	noTarget.TargetPath = ""
	if _, err := f.items.BeginOperation(ctx, noTarget); !errors.Is(err, ErrTaskWriteConflict) {
		t.Fatalf("empty target on unresolved conflict error = %v, want ErrTaskWriteConflict", err)
	}
}

func TestValidateCompletionFilesReadVerifiedScope(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("写后读取交付防伪核验"))
	var taskID string
	writeOnce := func(key, receiptSHA string) string {
		t.Helper()
		op, err := f.items.BeginOperation(ctx, TaskOperationInput{
			ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: key, KeyVersion: 2,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: f.conv.WorkspacePath, TargetPath: "a.txt",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
			ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: op.ID, AttemptID: op.AttemptID,
			Status: TaskOperationSucceeded, Evidence: `{"path":"a.txt","sha256":"` + receiptSHA + `"}`, TargetPath: "a.txt",
		}); err != nil {
			t.Fatal(err)
		}
		taskID = op.TaskID
		return op.ID
	}
	firstID := writeOnce("write-1", strings.Repeat("c", 64))
	secondID := writeOnce("write-2", strings.Repeat("d", 64))

	tx, err := f.db.SQL.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	ops, err := listTaskOperations(ctx, tx, f.conv.ID, taskID)
	if err != nil {
		t.Fatal(err)
	}
	latest := LatestTaskWrites(ops)
	current, ok := latest["a.txt"]
	if !ok || current.ID != secondID {
		t.Fatalf("latest write = %+v, want %s", current, secondID)
	}
	task := &ConversationTask{ID: taskID, ConversationID: f.conv.ID}
	readSHA := strings.Repeat("e", 64)
	baseProof := TaskFileEvidence{
		OperationID: current.ID, ResultRevision: current.ResultRevision, Path: "a.txt", SHA256: readSHA, ReadVerified: true,
	}

	// 正例：服务端核验过写后读取指纹时，允许 SHA256 与旧写入回执不同。
	if err := validateCompletionFiles(ctx, tx, task, map[string]TaskFileEvidence{current.ID: baseProof}); err != nil {
		t.Fatalf("valid read-verified proof rejected: %v", err)
	}

	// 变体 1：ResultRevision 被篡改。
	badRev := baseProof
	badRev.ResultRevision++
	// 变体 2：Path 与最新写入路径不一致。
	badPath := baseProof
	badPath.Path = "b.txt"
	// 变体 3：OperationID 指向同路径较早的写入而非最新写入。
	firstOp := ops[0]
	for _, candidate := range ops {
		if candidate.ID == firstID {
			firstOp = candidate
		}
	}
	staleOpProof := TaskFileEvidence{
		OperationID: firstOp.ID, ResultRevision: firstOp.ResultRevision, Path: "a.txt", SHA256: readSHA, ReadVerified: true,
	}
	// 变体 4：未标记 ReadVerified 却给出不同于回执的哈希。
	notReadVerified := baseProof
	notReadVerified.ReadVerified = false

	for name, proofs := range map[string]map[string]TaskFileEvidence{
		"错误ResultRevision":    {badRev.OperationID: badRev},
		"错误Path":              {badPath.OperationID: badPath},
		"非最新写入OperationID":    {staleOpProof.OperationID: staleOpProof},
		"未标记ReadVerified哈希不同": {notReadVerified.OperationID: notReadVerified},
	} {
		if err := validateCompletionFiles(ctx, tx, task, proofs); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("%s: error = %v, want ErrTaskConflict", name, err)
		}
	}
}
