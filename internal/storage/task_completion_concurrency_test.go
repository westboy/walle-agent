// Package storage 验证任务结算的事务边界、幂等性与旧请求隔离。
package storage

import (
	"errors"
	"strings"
	"testing"
)

func TestCompletionRevisionRequestAndRunOwnership(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := t.Context()
	first := prepareTaskTestRun(t, f, f.input("交付 report.txt"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "report.txt", Status: WorkItemCompleted}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	task := func() *ConversationTask {
		t.Helper()
		v, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	resume := func(id string) *PreparedRunRecord {
		t.Helper()
		in := f.input("继续")
		in.TaskContinuation = &TaskContinuationInput{TaskID: item.TaskID, ExpectedRevision: task().Revision, RequestID: id}
		return prepareTaskTestRun(t, f, in)
	}
	record := func(run *PreparedRunRecord, path string, status TaskOperationStatus) *TaskOperation {
		t.Helper()
		op, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID, OperationKey: path, ToolIdentity: "builtin:file_write", ToolName: "file_write", WorkItemID: item.ID})
		if err != nil {
			t.Fatal(err)
		}
		if err = f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: run.Run.ID, OperationID: op.ID, AttemptID: op.AttemptID, Status: status, TargetPath: path, NotStarted: status == TaskOperationFailed, Evidence: path, CommittedRevision: &op.ResultRevision}); err != nil {
			t.Fatal(err)
		}
		return op
	}
	a := record(first, "wrong.txt", TaskOperationFailed)
	finishTaskTestRun(t, f, first, StatusError, RunStopIterationLimit, false)
	second := resume("r2")
	b := record(second, "report.txt", TaskOperationSucceeded)
	finishTaskTestRun(t, f, second, StatusError, RunStopIterationLimit, false)
	third := resume("r3")
	before := task()
	input := TaskCompletionInput{RequestID: "finish", ExpectedRevision: before.Revision, Summary: "完成", Evidence: "已复核",
		CorrectedOperations: []TaskOperationCorrection{{RejectedOperationID: a.ID, RejectedResultRevision: a.ResultRevision, ReplacementOperationID: b.ID, ReplacementResultRevision: b.ResultRevision}},
		Files:               []TaskFileEvidence{{OperationID: b.ID, ResultRevision: b.ResultRevision, Path: "report.txt", SHA256: strings.Repeat("b", 64), ConfirmedTarget: true}}}
	submit := func(runID string, in TaskCompletionInput) (*TaskCompletion, error) {
		return f.items.RecordCompletion(ctx, f.conv.ID, runID, in)
	}
	if _, err := submit(first.Run.ID, input); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("late request: %v", err)
	}
	stale := input
	stale.ExpectedRevision--
	if _, err := submit(third.Run.ID, stale); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	if task().Revision != before.Revision {
		t.Fatal("rejected request changed revision")
	}
	type reply struct {
		c   *TaskCompletion
		err error
	}
	start := make(chan struct{})
	done := make(chan reply, 2)
	for range 2 {
		go func() { <-start; c, err := submit(third.Run.ID, input); done <- reply{c, err} }()
	}
	close(start)
	x, y := <-done, <-done
	if x.err != nil || y.err != nil || x.c.ID != y.c.ID || task().Revision != before.Revision+1 {
		t.Fatalf("duplicate completion: %+v %+v", x, y)
	}
	for _, key := range []string{"", "another"} {
		changed := input
		changed.RequestID = key
		if _, err := submit(third.Run.ID, changed); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("request %q: %v", key, err)
		}
	}
	changed := input
	changed.Files = append([]TaskFileEvidence(nil), input.Files...)
	changed.Files[0].SHA256 = strings.Repeat("c", 64)
	if _, err := submit(third.Run.ID, changed); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("changed proof: %v", err)
	}
	changed = input
	changed.CorrectedOperations = nil
	if _, err := submit(third.Run.ID, changed); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("removed correction: %v", err)
	}
	if _, err := submit(first.Run.ID, input); !errors.Is(err, ErrTaskConflict) {
		t.Fatal("late historical submission accepted")
	}
	if err := f.runs.Finish(ctx, FinishRunInput{ConversationID: f.conv.ID, RunID: third.Run.ID, AssistantMessageID: third.AssistantMessage.ID, MessageStatus: StatusDone,
		CompletionCheck: &TaskCompletionCheck{ID: x.c.ID, Revision: task().Revision}}); err != nil {
		t.Fatal(err)
	}
	if task().State != ConversationTaskCompleted {
		t.Fatal("valid correction did not complete task")
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM conversation_task_corrections c
 JOIN conversation_task_completions t ON t.id=c.completion_id
 JOIN conversation_task_operation_resolutions a ON a.operation_id=c.rejected_id AND a.task_revision=c.rejected_revision
 JOIN conversation_task_operation_resolutions b ON b.operation_id=c.replacement_id AND b.task_revision=c.replacement_revision
 WHERE t.run_id=? AND a.run_id=? AND b.run_id=? AND a.attempt_id=? AND b.attempt_id=?`, third.Run.ID, first.Run.ID, second.Run.ID, a.AttemptID, b.AttemptID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("correction history=%d, %v", count, err)
	}
}

func TestLateReceiptCannotSettleNewAttempt(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := t.Context()
	r := prepareTaskTestRun(t, f, f.input("重试"))
	in := TaskOperationInput{ConversationID: f.conv.ID, RunID: r.Run.ID, ToolName: "file_write", ToolIdentity: "builtin:file_write", OperationKey: "same"}
	first, err := f.items.BeginOperation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	receipt := FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: r.Run.ID, OperationID: first.ID, AttemptID: first.AttemptID, Status: TaskOperationFailed, NotStarted: true, Evidence: "拒绝"}
	if err := f.items.FinishOperation(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	second, err := f.items.BeginOperation(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.AttemptID, ""} {
		receipt.AttemptID = id
		if err := f.items.FinishOperation(ctx, receipt); !errors.Is(err, ErrTaskConflict) {
			t.Fatalf("stale attempt %q: %v", id, err)
		}
	}
	receipt.AttemptID = second.AttemptID
	receipt.Status = TaskOperationSucceeded
	receipt.NotStarted = false
	receipt.Evidence = "完成"
	if err := f.items.FinishOperation(ctx, receipt); err != nil {
		t.Fatal(err)
	}
}

func TestConflictAuthorizationHasSingleConsumer(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := t.Context()
	first := prepareTaskTestRun(t, f, f.input("更新 result.txt"))
	req := TaskOperationInput{ConversationID: f.conv.ID, RunID: first.Run.ID, OperationKey: "write-one", ToolName: "file_write", ToolIdentity: "builtin:file_write", TargetPath: "result.txt", Scope: f.conv.WorkspacePath, ReviewRequired: false}
	failed, err := f.items.BeginOperation(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	version := strings.Repeat("e", 64)
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: first.Run.ID, OperationID: failed.ID, AttemptID: failed.AttemptID,
		Status: TaskOperationFailed, NotStarted: true, TargetPath: req.TargetPath, ConflictVersion: version, Evidence: "写入冲突",
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopWriteConflict, false)
	task, err := f.tasks.GetByRun(ctx, f.conv.ID, first.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	authorized, err := f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{ConversationID: f.conv.ID, TaskID: task.ID, OperationID: failed.ID, ExpectedRevision: task.Revision, Decision: "retry_authorized"})
	if err != nil {
		t.Fatal(err)
	}
	in := f.input("继续")
	in.TaskContinuation = &TaskContinuationInput{TaskID: task.ID, RequestID: "after-conflict", ExpectedRevision: authorized.Revision}
	next := prepareTaskTestRun(t, f, in)
	req.RetryOf = failed.ID
	if _, err := f.items.BeginOperation(ctx, req); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("old Run claimed retry: %v", err)
	}
	req.RunID = next.Run.ID
	changed := req
	changed.OperationKey = "changed-key"
	changed.RetryOf = ""
	if _, err := f.items.BeginOperation(ctx, changed); !errors.Is(err, ErrTaskNeedsReview) {
		t.Fatalf("changed operation admitted: %v", err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() { <-start; _, err := f.items.BeginOperation(ctx, req); results <- err }()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrTaskOperationDuplicate) {
		t.Fatalf("retry consumers: %v / %v", a, b)
	}
	ops, err := f.tasks.ListOperations(ctx, f.conv.ID, task.ID)
	if err != nil || len(ops) != 2 {
		t.Fatalf("retry history: %+v, %v", ops, err)
	}
}
