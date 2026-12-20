package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func TestTaskCompletionRequiresExplicitEvidence(t *testing.T) {
	ctx := context.Background()
	t.Run("done run without completion stays ready", func(t *testing.T) {
		f := newTaskRepositoryFixture(t)
		run := prepareTaskTestRun(t, f, f.input("完成任务"))
		item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "唯一工作项", Status: WorkItemCompleted}
		if err := f.items.CreateForExecution(ctx, item); err != nil {
			t.Fatal(err)
		}
		finishTaskTestRun(t, f, run, StatusDone, "", false)
		task, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
		if err != nil || task.State != ConversationTaskReady {
			t.Fatalf("task without explicit completion = %+v, %v", task, err)
		}
	})

	t.Run("explicit completion completes task", func(t *testing.T) {
		f := newTaskRepositoryFixture(t)
		run := prepareTaskTestRun(t, f, f.input("完成任务"))
		item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "唯一工作项", Status: WorkItemCompleted}
		if err := f.items.CreateForExecution(ctx, item); err != nil {
			t.Fatal(err)
		}
		if _, err := f.items.RecordCompletion(ctx, f.conv.ID, run.Run.ID, TaskCompletionInput{RequestID: "fixture-completion", ExpectedRevision: f.completionRevision(t, run.Run.ID), Summary: "已交付", Evidence: "文件存在"}); err != nil {
			t.Fatal(err)
		}
		finishTaskTestRun(t, f, run, StatusDone, "", false)
		task, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
		if err != nil || task.State != ConversationTaskCompleted {
			t.Fatalf("task with explicit completion = %+v, %v", task, err)
		}
	})

	t.Run("explicit completion survives a later run failure", func(t *testing.T) {
		f := newTaskRepositoryFixture(t)
		run := prepareTaskTestRun(t, f, f.input("完成任务"))
		item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "唯一工作项", Status: WorkItemCompleted}
		if err := f.items.CreateForExecution(ctx, item); err != nil {
			t.Fatal(err)
		}
		if _, err := f.items.RecordCompletion(ctx, f.conv.ID, run.Run.ID, TaskCompletionInput{RequestID: "fixture-completion", ExpectedRevision: f.completionRevision(t, run.Run.ID), Summary: "已交付", Evidence: "文件存在"}); err != nil {
			t.Fatal(err)
		}
		if err := f.runs.Finish(ctx, FinishRunInput{RunID: run.Run.ID, ConversationID: f.conv.ID,
			AssistantMessageID: run.AssistantMessage.ID, MessageStatus: StatusError, StopReason: RunStopTemporaryFailure,
			FailureCode: string(RunFailureProviderServer)}); err != nil {
			t.Fatal(err)
		}
		task, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
		if err != nil || task.State != ConversationTaskCompleted || task.ActiveRunID != "" || task.StopReason != "" {
			t.Fatalf("task with explicit completion after failure = %+v, %v", task, err)
		}
		finished, err := f.runs.Get(ctx, run.Run.ID)
		if err != nil || finished.Status != RunFailed || finished.FailureCode != string(RunFailureProviderServer) {
			t.Fatalf("run terminal evidence = %+v, %v", finished, err)
		}
	})
}

func TestTaskCompletionAllowsExplicitSimpleTask(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("完成简单任务"))
	if _, err := f.items.RecordCompletion(ctx, f.conv.ID, run.Run.ID, TaskCompletionInput{RequestID: "fixture-completion", ExpectedRevision: f.completionRevision(t, run.Run.ID), Summary: "简单任务已直接完成"}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, run, StatusDone, "", false)
	tasks, err := f.tasks.List(ctx, f.conv.ID)
	if err != nil || len(tasks) != 1 || tasks[0].State != ConversationTaskCompleted {
		t.Fatalf("simple task completion = %+v, %v", tasks, err)
	}
}

func TestEmptyOperationTaskEndsAfterSuccessfulRun(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("查询当前分支"))
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "branch-query",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", Scope: "git branch --show-current",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "main",
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, run, StatusDone, "", false)
	view, err := f.tasks.GetView(ctx, f.conv.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Task.State != ConversationTaskEnded || view.Task.ActiveRunID != "" || view.Task.StopReason != "" ||
		len(view.Items) != 0 || len(view.Operations) != 1 || view.Operations[0].Status != TaskOperationSucceeded ||
		view.Task.CheckpointID == "" {
		t.Fatalf("settled empty task = %+v", view)
	}
	if _, err := f.tasks.GetCompletion(ctx, f.conv.ID, operation.TaskID, run.Run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty task fabricated completion evidence: %v", err)
	}
}

func TestEmptyOperationTaskWithSuccessfulFileWriteRemainsReady(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("写入结果文件"))
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "write-result",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: "required.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: TaskOperationSucceeded, Evidence: `{"path":"required.txt"}`, TargetPath: "required.txt",
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, run, StatusDone, "", false)
	task, err := f.tasks.Get(ctx, f.conv.ID, operation.TaskID)
	if err != nil || task.State != ConversationTaskReady || task.ActiveRunID != "" {
		t.Fatalf("file delivery task = %+v, %v", task, err)
	}
}

func TestEmptyOperationTaskWithFailedCommandRemainsRecoverable(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("查询当前分支"))
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "branch-query-failed",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", Scope: "git branch --show-current",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: TaskOperationFailed, Evidence: "退出码 1",
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, run, StatusDone, "", false)
	task, err := f.tasks.Get(ctx, f.conv.ID, operation.TaskID)
	if err != nil || task.State != ConversationTaskReady || task.ActiveRunID != "" {
		t.Fatalf("failed command task = %+v, %v", task, err)
	}
}

func TestTaskCompletionRejectsUnfinishedWork(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("完成任务"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "未完成工作项", Status: WorkItemPending}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.RecordCompletion(ctx, f.conv.ID, run.Run.ID, TaskCompletionInput{RequestID: "fixture-completion", ExpectedRevision: f.completionRevision(t, run.Run.ID), Summary: "提前完成"}); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("premature completion error = %v", err)
	}
}

func TestTaskCompletionSupersedesOnlyNamedFailuresWithEvidence(t *testing.T) {
	ctx := t.Context()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("生成并检查文档"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "文档验证", Status: WorkItemCompleted}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	record := func(key, name string, status TaskOperationStatus) string {
		op, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			ToolName: name, ToolIdentity: "builtin:" + name, OperationKey: key})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
			OperationID: op.ID, AttemptID: op.AttemptID, Status: status, Evidence: key}); err != nil {
			t.Fatal(err)
		}
		return op.ID
	}
	fail1 := record("command-unavailable", "shell_exec", TaskOperationFailed)
	fail2 := record("invalid-option", "shell_exec", TaskOperationFailed)
	record("written", "file_write", TaskOperationSucceeded)
	complete := func(evidence string, ids ...string) error {
		_, err := f.items.RecordCompletion(ctx, f.conv.ID, run.Run.ID, TaskCompletionInput{RequestID: "fixture-completion", ExpectedRevision: f.completionRevision(t, run.Run.ID),
			Summary: "文档已交付", Evidence: evidence, SupersededOperationIDs: ids})
		return err
	}
	const proof = "已改用可用的校验工具，确认本地链接有效"
	if err := complete(proof, fail1, fail2); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("file write alone waived failed commands: %v", err)
	}
	success := record("checked", "shell_exec", TaskOperationSucceeded)
	if err := complete(proof); !errors.Is(err, ErrTaskConflict) || !strings.Contains(err.Error(), fail1) || !strings.Contains(err.Error(), fail2) ||
		!strings.Contains(err.Error(), "supersededOperationIds") {
		t.Fatalf("missing actionable feedback: %v", err)
	}
	for _, err := range []error{complete("", fail1, fail2), complete(proof, fail1), complete(proof, fail1, fail2, "foreign"), complete(proof, fail1, fail2, success)} {
		if !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("invalid settlement accepted: %v", err)
		}
	}
	view, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil || view.Operations[0].Superseded || view.Operations[1].Superseded {
		t.Fatalf("partial settlement leaked: %+v %v", view, err)
	}
	if err := complete(proof, fail1, fail2); err != nil {
		t.Fatal(err)
	}
	if err := complete(proof, fail1, fail2); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, run, StatusDone, "", false)
	view, err = f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil || view.Task.State != ConversationTaskCompleted || !view.Operations[0].Superseded ||
		!view.Operations[1].Superseded || view.Operations[0].Status != TaskOperationFailed || view.Operations[0].Evidence != "command-unavailable" {
		t.Fatalf("lost completion or original receipts: %+v, %v", view, err)
	}
}

func TestFailedOperationCanBeAcceptedBeforeCompletion(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("执行可能失败的操作"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "处理失败步骤", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: first.Run.ID, OperationKey: "failed-operation",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: first.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: TaskOperationFailed, Evidence: "退出码 1",
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopTemporaryFailure, false)
	view, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: item.TaskID, OperationID: operation.ID,
		ExpectedRevision: view.Task.Revision, Decision: string(TaskOperationAcceptedFailure), Evidence: "已知失败，采用替代方案",
	}); err != nil {
		t.Fatal(err)
	}
	resolved, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil || !resolved.Operations[0].AcceptedFailure {
		t.Fatalf("accepted failure = %+v, %v", resolved, err)
	}
	resume := f.input("继续完成任务")
	resume.TaskContinuation = &TaskContinuationInput{TaskID: item.TaskID, ExpectedRevision: resolved.Task.Revision, RequestID: "continue-after-accepted-failure"}
	second := prepareTaskTestRun(t, f, resume)
	if _, err := f.items.UpdateForExecution(ctx, second.Run.ID, item.ID, WorkItemChanges{Status: WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.RecordCompletion(ctx, f.conv.ID, second.Run.ID, TaskCompletionInput{RequestID: "fixture-completion", ExpectedRevision: f.completionRevision(t, second.Run.ID), Summary: "替代方案已完成"}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, second, StatusDone, "", false)
	task, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
	if err != nil || task.State != ConversationTaskCompleted {
		t.Fatalf("task after accepted failure = %+v, %v", task, err)
	}
}

func TestFailedOperationCanBeRetriedOnce(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("执行失败操作"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "重试失败步骤", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: first.Run.ID, OperationKey: "retry-failed-operation",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", ReviewRequired: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: first.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: TaskOperationFailed, Evidence: "退出码 1",
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopTemporaryFailure, false)
	view, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: item.TaskID, OperationID: operation.ID,
		ExpectedRevision: view.Task.Revision, Decision: string(TaskOperationRetryAuthorized), Evidence: "确认重试一次",
	}); err != nil {
		t.Fatal(err)
	}
	ready, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	resume := f.input("重试完成任务")
	resume.TaskContinuation = &TaskContinuationInput{TaskID: item.TaskID, ExpectedRevision: ready.Revision, RequestID: "retry-failed-once"}
	second := prepareTaskTestRun(t, f, resume)
	retry, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: second.Run.ID, OperationKey: "retry-failed-operation",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", ReviewRequired: true, RetryOf: operation.ID,
	})
	if err != nil || retry.RetryOf != operation.ID {
		t.Fatalf("authorized retry = %+v, %v", retry, err)
	}
	if _, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: second.Run.ID, OperationKey: "retry-failed-operation",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", ReviewRequired: true, RetryOf: operation.ID,
	}); !errors.Is(err, ErrTaskOperationDuplicate) {
		t.Fatalf("retry authorization reused: %v", err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: second.Run.ID, OperationID: retry.ID, AttemptID: retry.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "重试成功",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.UpdateForExecution(ctx, second.Run.ID, item.ID, WorkItemChanges{Status: WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.RecordCompletion(ctx, f.conv.ID, second.Run.ID, TaskCompletionInput{RequestID: "fixture-completion", ExpectedRevision: f.completionRevision(t, second.Run.ID), Summary: "重试后完成"}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, second, StatusDone, "", false)
	task, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
	if err != nil || task.State != ConversationTaskCompleted {
		t.Fatalf("task after retry = %+v, %v", task, err)
	}
}

func TestOperationResolutionGeneratesAuditEvidence(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("执行外部操作"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "确认外部操作", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: first.Run.ID, OperationKey: "unknown-external-operation",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec",
	})
	if err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopIterationLimit, false)
	view, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: item.TaskID, OperationID: operation.ID,
		ExpectedRevision: view.Task.Revision, Decision: string(TaskOperationVerifiedApplied),
	}); err != nil {
		t.Fatal(err)
	}
	resolved, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Operations[0].Evidence != "用户确认操作已生效" {
		t.Fatalf("missing generated audit evidence: %+v", resolved.Operations[0])
	}
}

func TestTaskRecoveryMigrationAddsColumnsAndBackfillsCriteria(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE runs (id TEXT PRIMARY KEY);
		CREATE TABLE conversation_tasks (id TEXT PRIMARY KEY, source TEXT NOT NULL, completion_criteria TEXT NOT NULL DEFAULT '');
		CREATE TABLE conversation_task_operations (id TEXT PRIMARY KEY);
		INSERT INTO conversation_tasks (id,source,completion_criteria) VALUES ('chat','chat',''),('legacy','legacy',''),('plan','plan','');`); err != nil {
		t.Fatal(err)
	}
	script, err := migrationsFS.ReadFile("migrations/0023_task_recovery.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(script)); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"runs", "conversation_task_operations"} {
		rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			t.Fatal(err)
		}
		columns := map[string]bool{}
		for rows.Next() {
			var cid, ordinal int
			var name, columnType string
			var notNull int
			var defaultValue any
			if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &ordinal); err != nil {
				t.Fatal(err)
			}
			columns[name] = true
		}
		rows.Close()
		if table == "runs" && !columns["failure_code"] {
			t.Fatal("runs.failure_code missing")
		}
		if table == "conversation_task_operations" && (!columns["accepted_failure"] || !columns["superseded"]) {
			t.Fatal("operation settlement columns missing")
		}
	}
	var chatCriteria, legacyCriteria, planCriteria string
	if err := db.QueryRow(`SELECT completion_criteria FROM conversation_tasks WHERE id = 'chat'`).Scan(&chatCriteria); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT completion_criteria FROM conversation_tasks WHERE id = 'legacy'`).Scan(&legacyCriteria); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT completion_criteria FROM conversation_tasks WHERE id = 'plan'`).Scan(&planCriteria); err != nil {
		t.Fatal(err)
	}
	if chatCriteria == "" || legacyCriteria == "" || planCriteria != "" {
		t.Fatalf("criteria backfill = %q / %q / %q", chatCriteria, legacyCriteria, planCriteria)
	}
}

func TestModelDrivenAttemptsMayReuseSettledOperationKey(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("重复运行测试"))
	input := TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID,
		OperationKey: "same-command", ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec"}
	first, err := f.items.BeginOperation(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(t.Context(), FinishTaskOperationInput{ConversationID: f.conv.ID,
		RunID: run.Run.ID, OperationID: first.ID, AttemptID: first.AttemptID, Status: TaskOperationSucceeded}); err != nil {
		t.Fatal(err)
	}
	second, err := f.items.BeginOperation(t.Context(), input)
	if err != nil {
		t.Fatalf("known success blocked a new model-driven attempt: %v", err)
	}
	if err := f.items.FinishOperation(t.Context(), FinishTaskOperationInput{ConversationID: f.conv.ID,
		RunID: run.Run.ID, OperationID: second.ID, AttemptID: second.AttemptID, Status: TaskOperationUnknown}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.BeginOperation(t.Context(), input); err != nil {
		t.Fatalf("ordinary unknown result blocked a new model-driven attempt: %v", err)
	}
}

func TestNoOpWorkItemUpdateDoesNotAdvanceRevision(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("避免空转"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "保持不变", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	before, err := f.tasks.Get(t.Context(), f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.UpdateForExecution(t.Context(), run.Run.ID, item.ID, WorkItemChanges{Status: WorkItemInProgress}); err != nil {
		t.Fatal(err)
	}
	after, err := f.tasks.Get(t.Context(), f.conv.ID, item.TaskID)
	if err != nil || after.Revision != before.Revision {
		t.Fatalf("before = %d, after = %d, err = %v", before.Revision, after.Revision, err)
	}
}

func TestEmptyOperationTaskUnknownResultStates(t *testing.T) {
	for _, tc := range []struct {
		name   string
		review bool
		want   ConversationTaskState
	}{{"ordinary unknown ends", false, ConversationTaskEnded}, {"explicit unknown needs review", true, ConversationTaskNeedsReview}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			run := prepareTaskTestRun(t, f, f.input("执行一次超时命令"))
			operation, err := f.items.BeginOperation(t.Context(), TaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: tc.name,
				ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", ReviewRequired: tc.review,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := f.items.FinishOperation(t.Context(), FinishTaskOperationInput{
				ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: operation.ID,
				AttemptID: operation.AttemptID, Status: TaskOperationUnknown,
			}); err != nil {
				t.Fatal(err)
			}
			finishTaskTestRun(t, f, run, StatusDone, "", false)
			task, err := f.tasks.Get(t.Context(), f.conv.ID, operation.TaskID)
			if err != nil || task.State != tc.want {
				t.Fatalf("task = %+v, err = %v", task, err)
			}
		})
	}
}

func TestUnverifiableWriteTargetCannotBypassExistingConflict(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("写冲突目标"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "写入", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	conflict, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "conflict-key",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID,
		Scope: f.conv.WorkspacePath, TargetPath: "a.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: conflict.ID, AttemptID: conflict.AttemptID,
		Status: TaskOperationFailed, Evidence: `{"reason":"write_conflict"}`, NotStarted: true,
		TargetPath: "a.txt", ConflictVersion: "version-1",
	}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"conflict-key", "different-key"} {
		if _, err := f.items.BeginOperation(ctx, TaskOperationInput{
			ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: key,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID,
			Scope: f.conv.WorkspacePath,
		}); !errors.Is(err, ErrTaskNeedsReview) {
			t.Fatalf("unverifiable target %s error = %v", key, err)
		}
	}
	if _, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: "different-key",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID,
		Scope: f.conv.WorkspacePath, TargetPath: "b.txt",
	}); err != nil {
		t.Fatalf("verified different target rejected: %v", err)
	}
}
