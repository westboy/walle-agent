package workitem

import (
	"context"
	"errors"
	"testing"

	"walle-agent/internal/storage"
)

type settlementIntegrationFixture struct {
	db     *storage.DB
	conv   *storage.Conversation
	run    *storage.PreparedRunRecord
	items  *storage.WorkItemRepo
	tasks  *storage.ConversationTaskRepo
	policy storage.TaskPolicy
}

func newSettlementIntegrationFixture(t *testing.T) *settlementIntegrationFixture {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conv := &storage.Conversation{Title: "settlement", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := storage.NewConversationRepo(db).Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	policy := storage.TaskPolicy{Terminal: DecideTaskTerminal, Operation: DecideTaskOperation, Settlement: DecideTaskSettlement, Review: DecideTaskOperationReview, Reconciliation: DecideTaskWorkspaceReconciliation}
	runs := storage.NewRunRepo(db, policy)
	prepared, err := runs.Prepare(context.Background(), storage.PrepareRunInput{
		ConversationID: conv.ID, Content: "结算测试", WorkspacePath: conv.WorkspacePath, WorkspaceMode: storage.WorkspaceBound,
		WorkspaceIdentity: "integration-root", ModelRef: "fixture::local", PresetID: "standard",
	})
	if err != nil {
		t.Fatal(err)
	}
	return &settlementIntegrationFixture{db: db, conv: conv, run: prepared, items: storage.NewWorkItemRepo(db, policy), tasks: storage.NewConversationTaskRepo(db, policy), policy: policy}
}

func (f *settlementIntegrationFixture) createItem(t *testing.T) *storage.WorkItem {
	t.Helper()
	item := &storage.WorkItem{ConversationID: f.conv.ID, RunID: f.run.Run.ID, Subject: "写入文件", Status: storage.WorkItemInProgress}
	if err := f.items.CreateForExecution(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	return item
}

func (f *settlementIntegrationFixture) beginWrite(t *testing.T, item *storage.WorkItem, key string) *storage.TaskOperation {
	t.Helper()
	operation, err := f.items.BeginOperation(context.Background(), storage.TaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationKey: key, KeyVersion: 2,
		ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID, Scope: f.conv.WorkspacePath,
	})
	if err != nil {
		t.Fatal(err)
	}
	return operation
}

func TestBeginOperationDoesNotInheritPriorWorkItem(t *testing.T) {
	f := newSettlementIntegrationFixture(t)
	first := f.createItem(t)
	operation := f.beginWrite(t, first, "shared")
	if err := f.items.FinishOperation(context.Background(), storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: storage.TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.UpdateForExecution(context.Background(), f.run.Run.ID, first.ID, storage.WorkItemChanges{Status: storage.WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
	second := &storage.WorkItem{ConversationID: f.conv.ID, RunID: f.run.Run.ID, Subject: "第二个工作项", Status: storage.WorkItemInProgress}
	if err := f.items.CreateForExecution(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	retry, err := f.items.BeginOperation(context.Background(), storage.TaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationKey: "shared", KeyVersion: 2,
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: f.conv.WorkspacePath,
	})
	if err != nil {
		t.Fatal(err)
	}
	if retry.ID != operation.ID || retry.WorkItemID != second.ID {
		t.Fatalf("retry inherited prior work item: %+v", retry)
	}
}

func TestAutomaticSupersessionUsesSuccessReceiptRevision(t *testing.T) {
	f := newSettlementIntegrationFixture(t)
	item := f.createItem(t)
	rejected := f.beginWrite(t, item, "reject")
	if err := f.items.FinishOperation(context.Background(), storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: rejected.ID, AttemptID: rejected.AttemptID,
		Status: storage.TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
	success := f.beginWrite(t, item, "success")
	var committed int64
	if err := f.items.FinishOperation(context.Background(), storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: success.ID, AttemptID: success.AttemptID,
		Status: storage.TaskOperationSucceeded, Evidence: `{"path":"a.txt"}`, TargetPath: "a.txt", CommittedRevision: &committed,
	}); err != nil {
		t.Fatal(err)
	}
	view, err := f.tasks.GetView(context.Background(), f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if committed <= 0 || committed >= view.Task.Revision {
		t.Fatalf("committed revision=%d task revision=%d", committed, view.Task.Revision)
	}
	var rejectedSettled bool
	for _, operation := range view.Operations {
		if operation.ID == rejected.ID {
			rejectedSettled = operation.Superseded
		}
	}
	if !rejectedSettled {
		t.Fatal("rejected write was not automatically superseded")
	}
	var count int
	if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operation_supersessions`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("supersession count=%d err=%v", count, err)
	}
	rows, err := f.db.SQL.Query(`SELECT decision,task_revision FROM conversation_task_operation_resolutions WHERE operation_id=? ORDER BY task_revision`, rejected.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var decisions []string
	var revisions []int64
	for rows.Next() {
		var decision string
		var revision int64
		if err := rows.Scan(&decision, &revision); err != nil {
			t.Fatal(err)
		}
		decisions = append(decisions, decision)
		revisions = append(revisions, revision)
	}
	if len(decisions) != 2 || decisions[0] != "failed" || decisions[1] != "superseded" || revisions[0] >= revisions[1] {
		t.Fatalf("decisions=%v revisions=%v", decisions, revisions)
	}
}

func TestModelCanAcceptOnlyProvenNotStartedWriteRejection(t *testing.T) {
	f := newSettlementIntegrationFixture(t)
	item := f.createItem(t)
	rejected := f.beginWrite(t, item, "reject")
	if err := f.items.FinishOperation(context.Background(), storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: rejected.ID, AttemptID: rejected.AttemptID,
		Status: storage.TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.UpdateForExecution(context.Background(), f.run.Run.ID, item.ID, storage.WorkItemChanges{Status: storage.WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.GetByRun(context.Background(), f.conv.ID, f.run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.RecordCompletion(context.Background(), f.conv.ID, f.run.Run.ID, storage.TaskCompletionInput{
		Summary: "已放弃本次写入", Evidence: "该目标不再需要，原操作可证明未执行", RequestID: "accept-1",
		ExpectedRevision: task.Revision, AcceptedFailureOperationIDs: []string{rejected.ID},
	}); err != nil {
		t.Fatal(err)
	}
	view, err := f.tasks.GetView(context.Background(), f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range view.Operations {
		if operation.ID == rejected.ID && !operation.AcceptedFailure {
			t.Fatalf("accepted failure not recorded: %+v", operation)
		}
	}
}

func TestUserCannotAcceptOrdinaryFailedOperation(t *testing.T) {
	f := newSettlementIntegrationFixture(t)
	item := f.createItem(t)
	rejected := f.beginWrite(t, item, "reject")
	if err := f.items.FinishOperation(context.Background(), storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: rejected.ID, AttemptID: rejected.AttemptID,
		Status: storage.TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.NewRunRepo(f.db, f.policy).Finish(context.Background(), storage.FinishRunInput{
		RunID: f.run.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: f.run.AssistantMessage.ID,
		MessageStatus: storage.StatusError, FailurePhase: "run_error", FailureCode: string(storage.RunFailureInternal), StopReason: storage.RunStopTemporaryFailure,
	}); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.GetByRun(context.Background(), f.conv.ID, f.run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.tasks.ResolveOperation(context.Background(), storage.ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: task.ID, OperationID: rejected.ID, ExpectedRevision: task.Revision,
		Decision: string(storage.TaskOperationAcceptedFailure), Evidence: "用户接受",
	})
	if !errors.Is(err, storage.ErrTaskConflict) {
		t.Fatalf("ordinary user acceptance error = %v", err)
	}
}

func TestReusedWriteOperationCircuitBreakerUsesPersistedAttemptResults(t *testing.T) {
	f := newSettlementIntegrationFixture(t)
	item := f.createItem(t)
	var operationID string
	for i := 0; i < 3; i++ {
		operation, err := f.items.BeginOperation(context.Background(), storage.TaskOperationInput{
			ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationKey: "same-write", KeyVersion: 2,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID, Scope: f.conv.WorkspacePath,
		})
		if err != nil {
			t.Fatal(err)
		}
		operationID = operation.ID
		if err := f.items.FinishOperation(context.Background(), storage.FinishTaskOperationInput{
			ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
			Status: storage.TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt",
		}); err != nil {
			t.Fatal(err)
		}
	}
	view, err := f.tasks.GetView(context.Background(), f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	decision, err := f.tasks.ReviewOperations(context.Background(), view.Task.ConversationID, view.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if decision.CircuitBreaker != storage.RunFailureWriteRejectedRepeated {
		t.Fatalf("circuit = %+v, operations = %+v, attempts = %+v", decision, view.Operations, view.Attempts)
	}
	for _, attempt := range view.Attempts {
		if attempt.OperationID != operationID || !attempt.NotStarted {
			t.Fatalf("attempt result metadata not persisted: %+v", view.Attempts)
		}
	}
}

func TestWriteCircuitBreakerAllowsOnlyExplicitSupplement(t *testing.T) {
	f := newSettlementIntegrationFixture(t)
	item := f.createItem(t)
	for i := 0; i < 3; i++ {
		operation, err := f.items.BeginOperation(context.Background(), storage.TaskOperationInput{
			ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationKey: "same-write", KeyVersion: 2,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID, Scope: f.conv.WorkspacePath,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.items.FinishOperation(context.Background(), storage.FinishTaskOperationInput{
			ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
			Status: storage.TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt",
		}); err != nil {
			t.Fatal(err)
		}
	}
	runs := storage.NewRunRepo(f.db, f.policy)
	if err := runs.Finish(context.Background(), storage.FinishRunInput{
		RunID: f.run.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: f.run.AssistantMessage.ID,
		MessageStatus: storage.StatusDone, FailurePhase: "", FailureCode: "",
		StopReason: "",
	}); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.GetByRun(context.Background(), f.conv.ID, f.run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.State != storage.ConversationTaskReady || task.StopReason != storage.RunStopNoProgress {
		t.Fatalf("real circuit terminal task = %+v, want ready/no_progress", task)
	}
	prepare := func(action, content, requestID string) error {
		_, err := runs.Prepare(context.Background(), storage.PrepareRunInput{
			ConversationID: f.conv.ID, Content: content, WorkspacePath: f.conv.WorkspacePath,
			WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: "integration-root", ModelRef: "fixture::local", PresetID: "standard",
			TaskContinuation: &storage.TaskContinuationInput{
				TaskID: task.ID, ExpectedRevision: task.Revision, RequestID: requestID, Action: action,
			},
		})
		return err
	}
	if err := prepare(storage.TaskContinuationActionContinue, "普通继续", "circuit-continue"); !errors.Is(err, storage.ErrTaskNeedsReview) {
		t.Fatalf("ordinary continue error = %v", err)
	}
	for _, blank := range []string{"", "   \n\t "} {
		if err := prepare(storage.TaskContinuationActionSupplement, blank, "circuit-blank-supplement"); !errors.Is(err, storage.ErrTaskConflict) {
			t.Fatalf("blank supplement (%q) error = %v", blank, err)
		}
	}
	if err := prepare(storage.TaskContinuationActionSupplement, "补充信息", "circuit-supplement"); err != nil {
		t.Fatalf("supplement rejected: %v", err)
	}
}

func TestNoRetryRequiredPreservesVerifiedNotAppliedFact(t *testing.T) {
	f := newSettlementIntegrationFixture(t)
	item := f.createItem(t)
	operation, err := f.items.BeginOperation(context.Background(), storage.TaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationKey: "high-risk-unknown",
		ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", WorkItemID: item.ID,
		Scope: f.conv.WorkspacePath, ReviewRequired: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.items.FinishOperation(context.Background(), storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: storage.TaskOperationUnknown, Evidence: `{"summary":"结果未知"}`,
	}); err != nil {
		t.Fatal(err)
	}
	if err := storage.NewRunRepo(f.db, f.policy).Finish(context.Background(), storage.FinishRunInput{
		RunID: f.run.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: f.run.AssistantMessage.ID,
		MessageStatus: storage.StatusError, FailurePhase: "agent.run", FailureCode: string(storage.RunFailureOperationUnknown),
		StopReason: storage.RunStopUnknownEffect,
	}); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.GetByRun(context.Background(), f.conv.ID, f.run.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.ResolveOperation(context.Background(), storage.ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: task.ID, OperationID: operation.ID, ExpectedRevision: task.Revision,
		Decision: string(storage.TaskOperationVerifiedNotApplied), Evidence: "确认未生效",
	}); err != nil {
		t.Fatal(err)
	}
	task, err = f.tasks.Get(context.Background(), f.conv.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tasks.ResolveOperation(context.Background(), storage.ResolveTaskOperationInput{
		ConversationID: f.conv.ID, TaskID: task.ID, OperationID: operation.ID, ExpectedRevision: task.Revision,
		Decision: string(storage.TaskOperationNoRetryRequired), Evidence: "无需重做",
	}); err != nil {
		t.Fatal(err)
	}
	view, err := f.tasks.GetView(context.Background(), f.conv.ID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Operations[0].Status != storage.TaskOperationVerifiedNotApplied {
		t.Fatalf("operation status overwritten: %+v", view.Operations[0])
	}
	found := false
	for _, resolution := range view.Resolutions {
		if resolution.OperationID == operation.ID && resolution.Decision == string(storage.TaskOperationNoRetryRequired) {
			found = true
		}
	}
	if !found {
		t.Fatalf("no_retry_required resolution missing: %+v", view.Resolutions)
	}
	review, err := f.tasks.ReviewOperations(context.Background(), f.conv.ID, task.ID)
	if err != nil || !review.Settled || review.DispatchBlocked {
		t.Fatalf("review = %+v, err = %v", review, err)
	}
}

func TestRecoverInterruptedReconcilesAutomaticSupersessionsIdempotently(t *testing.T) {
	ctx := context.Background()
	f := newSettlementIntegrationFixture(t)
	item := f.createItem(t)

	// 模拟旧版本已写入失败和后续成功，但尚未执行自动结算。
	legacyPolicy := f.policy
	legacyPolicy.Settlement = nil
	legacyItems := storage.NewWorkItemRepo(f.db, legacyPolicy)
	begin := func(key string) *storage.TaskOperation {
		t.Helper()
		operation, err := legacyItems.BeginOperation(ctx, storage.TaskOperationInput{
			ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationKey: key, KeyVersion: 2,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", WorkItemID: item.ID, Scope: f.conv.WorkspacePath,
		})
		if err != nil {
			t.Fatal(err)
		}
		return operation
	}
	rejected := begin("rejected")
	if err := legacyItems.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: rejected.ID, AttemptID: rejected.AttemptID,
		Status: storage.TaskOperationFailed, Evidence: `{"reason":"old_text_not_found"}`, NotStarted: true, TargetPath: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
	success := begin("success")
	if err := legacyItems.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: f.conv.ID, RunID: f.run.Run.ID, OperationID: success.ID, AttemptID: success.AttemptID,
		Status: storage.TaskOperationSucceeded, Evidence: `{"path":"a.txt"}`, TargetPath: "a.txt",
	}); err != nil {
		t.Fatal(err)
	}
	before, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range before.Operations {
		if operation.ID == rejected.ID && operation.Superseded {
			t.Fatal("legacy fixture was settled before recovery")
		}
	}

	runs := storage.NewRunRepo(f.db, f.policy)
	if err := runs.Finish(ctx, storage.FinishRunInput{
		RunID: f.run.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: f.run.AssistantMessage.ID,
		MessageStatus: storage.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.tasks.RecoverInterrupted(ctx); n != 0 || err != nil {
		t.Fatalf("recovery count=%d err=%v", n, err)
	}
	after, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range after.Operations {
		if operation.ID == rejected.ID && !operation.Superseded {
			t.Fatalf("startup recovery did not settle historical rejection: %+v", operation)
		}
	}
	var count int
	if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operation_supersessions`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("supersession count=%d err=%v", count, err)
	}

	revision := after.Task.Revision
	if n, err := f.tasks.RecoverInterrupted(ctx); n != 0 || err != nil {
		t.Fatalf("second recovery count=%d err=%v", n, err)
	}
	replayed, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.Task.Revision != revision {
		t.Fatalf("recovery replay changed task revision: %d -> %d", revision, replayed.Task.Revision)
	}
	if err := f.db.SQL.QueryRow(`SELECT COUNT(*) FROM conversation_task_operation_supersessions`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("recovery replay duplicated supersession: count=%d err=%v", count, err)
	}
}
