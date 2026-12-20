package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type taskRepositoryFixture struct {
	db    *DB
	conv  *Conversation
	runs  *RunRepo
	items *WorkItemRepo
	tasks *ConversationTaskRepo
}

func newTaskRepositoryFixture(t *testing.T) *taskRepositoryFixture {
	t.Helper()
	db := newTestDB(t)
	conv := &Conversation{Title: "工作会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	return &taskRepositoryFixture{db: db, conv: conv, runs: NewRunRepo(db, testTaskPolicy()), items: NewWorkItemRepo(db, testTaskPolicy()), tasks: NewConversationTaskRepo(db, testTaskPolicy())}
}

func testTaskOperationReview(facts TaskOperationReviewFacts) TaskOperationReviewDecision {
	var failedShell []string
	for _, operation := range facts.Operations {
		if operation.Superseded || operation.AcceptedFailure {
			continue
		}
		retried := false
		for _, candidate := range facts.Operations {
			if candidate.RetryOf == operation.ID {
				retried = true
				break
			}
		}
		if retried {
			continue
		}
		switch operation.Status {
		case TaskOperationPending, TaskOperationUnknown:
			if operation.ReviewRequired {
				return TaskOperationReviewDecision{Blocker: "仍有未解决的操作，请核对结果，勿重复提交完成或重放操作"}
			}
		case TaskOperationRetryAuthorized, TaskOperationVerifiedNotApplied:
			return TaskOperationReviewDecision{Blocker: "仍有未解决的操作，请核对结果，勿重复提交完成或重放操作"}
		case TaskOperationFailed:
			if operation.ToolName == "shell_exec" {
				failedShell = append(failedShell, operation.ID)
			} else {
				return TaskOperationReviewDecision{Blocker: "仍有未解决的操作，请核对结果，勿重复提交完成或重放操作"}
			}
		}
	}
	if len(failedShell) > 0 {
		return TaskOperationReviewDecision{Blocker: "尚有失败的命令，操作 ID 为 " + strings.Join(failedShell, ", ") + "。仅在已通过后续操作替代并验证时，重新调用 TaskComplete，在 supersededOperationIds 数组列出已替代的 ID 并在 evidence 中说明依据。否则说明阻塞并停止"}
	}
	return TaskOperationReviewDecision{Settled: true}
}

func testTaskPolicy() TaskPolicy {
	return TaskPolicy{Terminal: func(facts TaskTerminalFacts) TaskTerminalDecision {
		if !facts.TaskLinked && !facts.CanAdopt {
			return TaskTerminalDecision{}
		}
		if !facts.TaskLinked {
			switch facts.StopReason {
			case RunStopIterationLimit, RunStopTemporaryFailure, RunStopUserCancelled, RunStopInterrupted,
				RunStopScopeChanged, RunStopUnknownEffect, RunStopAuthorizationExpired, RunStopAuthorizationRevoked:
			default:
				return TaskTerminalDecision{}
			}
		}
		decision := TaskTerminalDecision{State: ConversationTaskReady, StopReason: facts.StopReason}
		if facts.CheckpointUnavailable && !facts.UnknownEffect {
			decision.StopReason = RunStopScopeChanged
		}
		if facts.UnknownEffect || decision.StopReason == RunStopScopeChanged {
			decision.State = ConversationTaskNeedsReview
			decision.ClearBaseline = true
			if facts.UnknownEffect && decision.StopReason != RunStopScopeChanged {
				decision.StopReason = RunStopUnknownEffect
			}
		} else if facts.RunSource == RunSourcePlanGeneration && facts.RunStatus == RunDone {
			decision.State = ConversationTaskAwaitingPlan
		} else if (facts.RunStatus == RunDone || facts.RunStatus == RunFailed) && facts.CompletionRecorded && facts.CompletionEvidenceReady {
			decision.State = ConversationTaskCompleted
			decision.StopReason = ""
		} else if facts.RunStatus == RunDone && facts.StopReason == "" && facts.ChecklistEmpty && facts.OperationsSettled && !facts.HasSuccessfulFileWrite && !facts.CompletionRecorded {
			decision.State = ConversationTaskEnded
		}
		return decision
	}, Operation: func(transition TaskOperationTransition) TaskOperationDecision {
		if !transition.UserResolution {
			if transition.To == TaskOperationPending && transition.From == TaskOperationFailed && transition.NotStarted {
				return TaskOperationDecision{Allowed: true, RetryRejected: true}
			}
			if transition.From == transition.To && transition.SameEvidence {
				return TaskOperationDecision{Allowed: true, Idempotent: true}
			}
			allowed := transition.From == TaskOperationPending &&
				(transition.To == TaskOperationSucceeded || transition.To == TaskOperationFailed || transition.To == TaskOperationUnknown)
			return TaskOperationDecision{Allowed: allowed}
		}
		decision := TaskOperationDecision{}
		switch transition.To {
		case TaskOperationVerifiedApplied, TaskOperationVerifiedNotApplied:
			decision.Allowed = transition.From == TaskOperationUnknown
		case TaskOperationRetryAuthorized:
			decision.Allowed = transition.From == TaskOperationUnknown || transition.From == TaskOperationVerifiedNotApplied || transition.From == TaskOperationFailed
		case TaskOperationAcceptedFailure, TaskOperationSuperseded:
			decision.Allowed = transition.From == TaskOperationFailed && !transition.AcceptedFailure && !transition.Superseded
			decision.AcceptFailure = transition.To == TaskOperationAcceptedFailure && decision.Allowed
			decision.Supersede = transition.To == TaskOperationSuperseded && decision.Allowed
		}
		decision.ResumeTask = decision.Allowed && !transition.UnknownEffect && transition.TaskStopReason != RunStopScopeChanged
		return decision
	}, Settlement: func(facts TaskSettlementFacts) TaskSettlementDecision {
		// 存储单测只验证显式结算的事务与引用约束；自动替代由 workitem 领域测试和外部集成测试覆盖。
		if facts.Request.Kind == TaskSettlementAutoSupersede || facts.Request.RejectedOperationID == "" {
			return TaskSettlementDecision{}
		}
		return TaskSettlementDecision{Allowed: true}
	}, Review: testTaskOperationReview, Reconciliation: func(facts TaskWorkspaceReconciliationFacts) TaskWorkspaceReconciliationDecision {
		decision := TaskWorkspaceReconciliationDecision{}
		if facts.Revision != facts.ExpectedRevision {
			return decision
		}
		if facts.ExpectedActiveRunID != "" {
			decision.Allowed = facts.ActiveRunID == facts.ExpectedActiveRunID &&
				(facts.State == ConversationTaskRunning || facts.State == ConversationTaskWaitingApproval)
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
	}}
}

func TestTaskFinishRequiresInjectedPolicy(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	runs := NewRunRepo(f.db)
	prepared, err := runs.Prepare(context.Background(), f.input("缺少领域策略"))
	if err != nil {
		t.Fatal(err)
	}
	item := &WorkItem{ConversationID: f.conv.ID, RunID: prepared.Run.ID, Subject: "保留活动任务", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	err = runs.Finish(context.Background(), FinishRunInput{RunID: prepared.Run.ID, ConversationID: f.conv.ID,
		AssistantMessageID: prepared.AssistantMessage.ID, MessageStatus: StatusCancelled, StopReason: RunStopUserCancelled})
	if !errors.Is(err, ErrTaskPolicyRequired) {
		t.Fatalf("missing policy error = %v", err)
	}
	run, err := runs.Get(context.Background(), prepared.Run.ID)
	if err != nil || run.Status != RunRunning {
		t.Fatalf("missing policy must roll back the run: %+v, %v", run, err)
	}
	task, err := f.tasks.Get(context.Background(), f.conv.ID, item.TaskID)
	if err != nil || task.ActiveRunID != prepared.Run.ID {
		t.Fatalf("missing policy must preserve the active task: %+v, %v", task, err)
	}
}

func (f *taskRepositoryFixture) input(content string) PrepareRunInput {
	return PrepareRunInput{ConversationID: f.conv.ID, Content: content, WorkspacePath: f.conv.WorkspacePath,
		WorkspaceMode: WorkspaceBound, WorkspaceIdentity: "fixture-directory", ModelRef: "fixture::local", PresetID: "standard"}
}

func prepareTaskTestRun(t *testing.T, f *taskRepositoryFixture, input PrepareRunInput) *PreparedRunRecord {
	t.Helper()
	run, err := f.runs.Prepare(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (f *taskRepositoryFixture) completionRevision(t *testing.T, runID string) int64 {
	t.Helper()
	task, err := f.tasks.GetByRun(t.Context(), f.conv.ID, runID)
	if errors.Is(err, ErrNotFound) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	existing, err := f.tasks.GetCompletion(t.Context(), f.conv.ID, task.ID, runID)
	if err == nil {
		return existing.ExpectedRevision
	}
	if !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	return task.Revision
}

func finishTaskTestRun(t *testing.T, f *taskRepositoryFixture, run *PreparedRunRecord, status string, reason RunStopReason, completed bool) {
	t.Helper()
	if completed {
		if _, err := f.items.RecordCompletion(context.Background(), f.conv.ID, run.Run.ID, TaskCompletionInput{RequestID: "fixture-completion", ExpectedRevision: f.completionRevision(t, run.Run.ID), Summary: "测试任务已完成"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.runs.Finish(context.Background(), FinishRunInput{RunID: run.Run.ID, ConversationID: f.conv.ID,
		AssistantMessageID: run.AssistantMessage.ID, MessageStatus: status, StopReason: reason}); err != nil {
		t.Fatal(err)
	}
}

func TestConversationTaskContinuationIsAtomicAndKeepsRunSnapshots(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("原始工作请求"))
	if tasks, err := f.tasks.List(ctx, f.conv.ID); err != nil || len(tasks) != 0 {
		t.Fatalf("ordinary send created an empty task: %+v, %v", tasks, err)
	}
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "完成第一项", Status: WorkItemPending}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	secondItem := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "历史需要保留的第二项", Status: WorkItemPending}
	if err := f.items.CreateForExecution(ctx, secondItem); err != nil {
		t.Fatal(err)
	}
	if item.TaskID == "" || secondItem.TaskID != item.TaskID {
		t.Fatalf("one Run did not persist one task: %+v / %+v", item, secondItem)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopIterationLimit, false)
	old, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil || old.Task.State != ConversationTaskReady || old.Task.StopReason != RunStopIterationLimit || old.Task.CheckpointID == "" || len(old.Items) != 2 ||
		old.Task.OriginalRequest != "原始工作请求" {
		t.Fatalf("bad checkpoint and task view: %+v, %v", old, err)
	}
	resume := f.input("继续")
	resume.TaskContinuation = &TaskContinuationInput{TaskID: item.TaskID, ExpectedRevision: old.Task.Revision, RequestID: "request-1"}
	type attempt struct {
		run *PreparedRunRecord
		err error
	}
	requests := make(chan attempt, 2)
	for range 2 {
		go func() {
			prepared, err := f.runs.Prepare(ctx, resume)
			requests <- attempt{prepared, err}
		}()
	}
	one, two := <-requests, <-requests
	if one.err != nil || two.err != nil || one.run == nil || two.run == nil || one.run.Replayed == two.run.Replayed ||
		one.run.Run.ID != two.run.Run.ID || one.run.AssistantMessage.ID != two.run.AssistantMessage.ID {
		t.Fatalf("same request did not converge: %+v / %+v", one, two)
	}
	next := one.run
	if next.Replayed {
		next = two.run
	}
	if next.Run.ID == first.Run.ID || next.Run.ContinuationOfRunID != first.Run.ID || next.Run.ParentRunID != "" ||
		next.Run.ConversationTaskID != item.TaskID || next.Checkpoint == nil || next.Checkpoint.ID != old.Task.CheckpointID {
		t.Fatalf("incorrect continuation evidence: %+v", next.Run)
	}
	changed := resume
	changed.Content = "另一个请求"
	if _, err := f.runs.Prepare(ctx, changed); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("same key accepted different request content: %v", err)
	}
	stale := resume
	stale.TaskContinuation = &TaskContinuationInput{TaskID: item.TaskID, ExpectedRevision: old.Task.Revision, RequestID: "request-2"}
	if _, err := f.runs.Prepare(ctx, stale); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("stale request claimed active task: %v", err)
	}
	if _, err := f.items.UpdateForExecution(ctx, first.Run.ID, item.ID, WorkItemChanges{Status: WorkItemCompleted}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("terminal Run updated current task: %v", err)
	}
	if _, err := f.items.UpdateForExecution(ctx, next.Run.ID, item.ID, WorkItemChanges{Status: WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.DeleteForExecution(ctx, next.Run.ID, secondItem.ID); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, next, StatusDone, "", true)
	view, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil || view.Task.State != ConversationTaskCompleted || len(view.Items) != 1 || view.Items[0].ID != item.ID ||
		view.Items[0].CreatedByRunID != first.Run.ID || view.Items[0].UpdatedByRunID != next.Run.ID {
		t.Fatalf("unexpected current view: %+v, %v", view, err)
	}
	history, err := f.items.ListByConversationRun(ctx, f.conv.ID, first.Run.ID)
	if err != nil || len(history) != 2 || history[0].Status != WorkItemPending || history[1].ID != secondItem.ID {
		t.Fatalf("historical snapshot changed: %+v, %v", history, err)
	}
	all, err := f.runs.ListByConversation(ctx, f.conv.ID)
	if err != nil || len(all) != 2 {
		t.Fatalf("expected one continuation Run: %+v, %v", all, err)
	}
	if _, err := f.tasks.GetView(ctx, "wrong-conversation", item.TaskID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-conversation task read: %v", err)
	}
}

func TestConversationTaskContinuationClaimsWorkspaceDriftForAdmission(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("原始工作请求"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "等待目录复核", Status: WorkItemPending}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopIterationLimit, false)
	old, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	resume := f.input("继续")
	resume.WorkspaceIdentity = "another-directory"
	resume.TaskContinuation = &TaskContinuationInput{TaskID: item.TaskID, ExpectedRevision: old.Task.Revision, RequestID: "workspace-drift"}
	drifted, err := f.runs.Prepare(ctx, resume)
	if err != nil {
		t.Fatalf("workspace drift was rejected before admission: %v", err)
	}
	task, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
	if err != nil || task.State != ConversationTaskRunning || task.ActiveRunID != drifted.Run.ID {
		t.Fatalf("workspace drift did not claim the task: %+v, %v", task, err)
	}
	if task.WorkspaceMode != old.Task.WorkspaceMode || task.WorkspacePath != old.Task.WorkspacePath || task.WorkspaceIdentity != old.Task.WorkspaceIdentity {
		t.Fatalf("workspace drift replaced the saved task scope: %+v", task)
	}
	if drifted.Run.WorkspaceIdentity != resume.WorkspaceIdentity {
		t.Fatalf("run did not retain the observed workspace identity: %+v", drifted.Run)
	}
	finishTaskTestRun(t, f, drifted, StatusError, RunStopScopeChanged, false)
	task, err = f.tasks.Get(ctx, f.conv.ID, item.TaskID)
	if err != nil || task.State != ConversationTaskNeedsReview || task.StopReason != RunStopScopeChanged || task.ActiveRunID != "" {
		t.Fatalf("workspace drift did not persist scope review: %+v, %v", task, err)
	}
}

func TestConversationTaskRequiresReviewAndExplicitRetryAfterInterruptedOperation(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("记录一次副作用"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "核对操作", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	input := TaskOperationInput{ConversationID: f.conv.ID, RunID: first.Run.ID, OperationKey: "equivalent-operation",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: "fixture.txt", ReviewRequired: true}
	operation, err := f.items.BeginOperation(ctx, input)
	if err != nil || operation.Status != TaskOperationPending || operation.WorkItemID != item.ID {
		t.Fatalf("operation was not recorded before execution: %+v, %v", operation, err)
	}
	if n, err := f.runs.RecoverInterrupted(ctx); n != 1 || err != nil {
		t.Fatalf("wrong recovered count: %d, %v", n, err)
	}
	if n, err := f.tasks.RecoverInterrupted(ctx); n != 0 || err != nil {
		t.Fatalf("recovery replay changed the task: %d, %v", n, err)
	}
	view, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil || view.Task.State != ConversationTaskNeedsReview || view.Task.ActiveRunID != "" || view.Operations[0].Status != TaskOperationUnknown ||
		!view.Items[0].NeedsReview || view.Task.StopReason != RunStopUnknownEffect {
		t.Fatalf("unknown effect not preserved: %+v, %v", view, err)
	}
	resume := f.input("继续")
	resume.TaskContinuation = &TaskContinuationInput{TaskID: item.TaskID, ExpectedRevision: view.Task.Revision, RequestID: "resume-after-review"}
	if _, err := f.runs.Prepare(ctx, resume); !errors.Is(err, ErrTaskNeedsReview) {
		t.Fatalf("unknown effect did not block continuation: %v", err)
	}
	reviewed, err := f.tasks.ResolveOperation(ctx, ResolveTaskOperationInput{ConversationID: f.conv.ID, TaskID: item.TaskID, OperationID: operation.ID,
		ExpectedRevision: view.Task.Revision, Decision: string(TaskOperationRetryAuthorized), Evidence: "用户根据临时文件状态确认重做一次"})
	if err != nil || reviewed.State != ConversationTaskReady {
		t.Fatalf("retry decision did not release continuation: %+v, %v", reviewed, err)
	}
	resume.TaskContinuation.ExpectedRevision = reviewed.Revision
	second := prepareTaskTestRun(t, f, resume)
	input.RunID = second.Run.ID
	if _, err := f.items.BeginOperation(ctx, input); !errors.Is(err, ErrTaskOperationDuplicate) {
		t.Fatalf("same operation permitted without selected authorization: %v", err)
	}
	input.RetryOf = operation.ID
	retry, err := f.items.BeginOperation(ctx, input)
	if err != nil || retry.RetryOf != operation.ID {
		t.Fatalf("authorized retry missing original operation: %+v, %v", retry, err)
	}
	if _, err := f.items.BeginOperation(ctx, input); !errors.Is(err, ErrTaskOperationDuplicate) {
		t.Fatalf("retry authorization used twice: %v", err)
	}
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: second.Run.ID, OperationID: retry.ID, AttemptID: retry.AttemptID,
		Status: TaskOperationSucceeded, Evidence: "临时文件写入结果已确认"}); err != nil {
		t.Fatal(err)
	}
	active, err := f.items.GetForExecution(ctx, second.Run.ID, item.ID)
	if err != nil || active.NeedsReview {
		t.Fatalf("verified retry did not reconcile item: %+v, %v", active, err)
	}
	historical, err := f.items.ListByConversationRun(ctx, f.conv.ID, first.Run.ID)
	if err != nil || len(historical) != 1 || !historical[0].NeedsReview {
		t.Fatalf("prior run lost its historical unknown state: %+v, %v", historical, err)
	}
}

func TestReadOnlyUnknownOperationDoesNotBlockContinuation(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("读取网页"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "读取职位详情", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.BeginOperation(ctx, TaskOperationInput{
		ConversationID: f.conv.ID, RunID: first.Run.ID, OperationKey: "read-only-web-fetch",
		ToolName: "web_fetch", ToolIdentity: "builtin:web_fetch", Scope: "https://example.com",
	}); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopIterationLimit, false)
	view, err := f.tasks.GetView(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Task.State != ConversationTaskReady || view.Items[0].NeedsReview {
		t.Fatalf("read-only unknown result blocked the task: %+v", view)
	}
	resume := f.input("继续")
	resume.TaskContinuation = &TaskContinuationInput{TaskID: item.TaskID, ExpectedRevision: view.Task.Revision, RequestID: "continue-after-read-only"}
	second := prepareTaskTestRun(t, f, resume)
	if second.Run.ID == first.Run.ID {
		t.Fatal("read-only unknown result prevented a new continuation Run")
	}
}

func TestConversationTaskGetByRunFindsActiveAndLatest(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("执行任务"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: first.Run.ID, Subject: "任务工作项", Status: WorkItemInProgress}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.GetByRun(ctx, f.conv.ID, first.Run.ID)
	if err != nil || task.ID != item.TaskID || task.ActiveRunID != first.Run.ID {
		t.Fatalf("active task lookup = %+v, %v", task, err)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopIterationLimit, false)
	task, err = f.tasks.GetByRun(ctx, f.conv.ID, first.Run.ID)
	if err != nil || task.ID != item.TaskID || task.LatestRunID != first.Run.ID {
		t.Fatalf("latest task lookup = %+v, %v", task, err)
	}
}

func TestConversationTaskAdoptsVerifiedLegacyOriginWithoutChangingOldRows(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	old := prepareTaskTestRun(t, f, f.input("旧版原始请求"))
	legacyItem := &WorkItem{ID: "legacy-item", ConversationID: f.conv.ID, RunID: old.Run.ID, Subject: "有待继续的旧项", Status: WorkItemInProgress}
	if err := f.items.Create(ctx, legacyItem); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, old, StatusError, "", false)
	if _, err := f.db.SQL.ExecContext(ctx, `UPDATE runs SET user_message_id = NULL, assistant_message_id = NULL WHERE id = ?`, old.Run.ID); err != nil {
		t.Fatal(err)
	}
	allowed, err := f.tasks.CanAdoptLegacyRun(ctx, f.conv.ID, old.Run.ID)
	if err != nil || !allowed {
		t.Fatalf("compatible original message pair was not recognized: %v, %v", allowed, err)
	}
	if allowed, err := f.tasks.CanAdoptLegacyRun(ctx, "other-source", old.Run.ID); err != nil || allowed {
		t.Fatalf("unowned attempt is adoptable: %v, %v", allowed, err)
	}
	resume := f.input("继续旧执行")
	resume.TaskContinuation = &TaskContinuationInput{LegacyRunID: old.Run.ID, RequestID: "legacy-adopt"}
	if _, err := f.runs.Prepare(ctx, resume); !errors.Is(err, ErrTaskNeedsReview) {
		t.Fatalf("legacy in-progress task did not stop for review: %v", err)
	}
	if _, err := f.runs.Prepare(ctx, resume); !errors.Is(err, ErrTaskNeedsReview) {
		t.Fatalf("repeat adoption did not retain review state: %v", err)
	}
	task, err := f.tasks.GetByLegacyRun(ctx, f.conv.ID, old.Run.ID)
	if err != nil || task.OriginalRequest != "旧版原始请求" || task.LatestRunID != old.Run.ID {
		t.Fatalf("incorrect adoption provenance: %+v, %v", task, err)
	}
	items, err := f.tasks.ListItems(ctx, f.conv.ID, task.ID)
	if err != nil || len(items) != 1 || items[0].ID == legacyItem.ID || items[0].LegacyItemID != legacyItem.ID || !items[0].NeedsReview {
		t.Fatalf("incorrect adopted checklist: %+v, %v", items, err)
	}
	legacy, err := f.items.ListByConversationRun(ctx, f.conv.ID, old.Run.ID)
	if err != nil || len(legacy) != 1 || legacy[0].ID != legacyItem.ID || legacy[0].NeedsReview {
		t.Fatalf("old checklist rewritten: %+v, %v", legacy, err)
	}
	all, err := f.runs.ListByConversation(ctx, f.conv.ID)
	if err != nil || len(all) != 1 {
		t.Fatalf("legacy review mistakenly launched another Run: %+v, %v", all, err)
	}
}

func TestConversationTaskTerminalPreservesLastVerifiedBaselineWhenScopeChanged(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	first := prepareTaskTestRun(t, f, f.input("保存检查点"))
	operation, err := f.items.BeginOperation(ctx, TaskOperationInput{ConversationID: f.conv.ID, RunID: first.Run.ID,
		OperationKey: "fixture-applied", ToolName: "file_write", ToolIdentity: "builtin:file_write"})
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("1", 64)
	if err := f.items.FinishOperation(ctx, FinishTaskOperationInput{ConversationID: f.conv.ID, RunID: first.Run.ID,
		OperationID: operation.ID, AttemptID: operation.AttemptID, Status: TaskOperationSucceeded, Evidence: "写入已确认", Checkpoint: &TaskCheckpointInput{
			Step: "known_effect", BaselineDigest: digest, OperationIDs: []string{operation.ID},
		}}); err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Finish(ctx, FinishRunInput{RunID: first.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: first.AssistantMessage.ID,
		MessageStatus: StatusError, StopReason: RunStopIterationLimit, TaskCheckpointUnavailable: true,
		Checkpoint: &TaskCheckpointInput{Step: "drift", BaselineDigest: strings.Repeat("2", 64)}}); err != nil {
		t.Fatal(err)
	}
	run, err := f.runs.Get(ctx, first.Run.ID)
	if err != nil || run.StopReason != RunStopIterationLimit || run.Status != RunFailed {
		t.Fatalf("checkpoint unavailability replaced the actual attempt stop: %+v, %v", run, err)
	}
	view, err := f.tasks.GetView(ctx, f.conv.ID, operation.TaskID)
	if err != nil || view.Task.State != ConversationTaskNeedsReview || view.Task.StopReason != RunStopScopeChanged {
		t.Fatalf("guard did not preserve scope review: %+v, %v", view, err)
	}
	checkpoint, err := f.tasks.GetCheckpoint(ctx, f.conv.ID, operation.TaskID, view.Task.CheckpointID)
	if err != nil || checkpoint.BaselineDigest != digest || len(checkpoint.OperationIDs) != 1 || checkpoint.OperationIDs[0] != operation.ID {
		t.Fatalf("unverified baseline replaced verified scope: %+v, %v", checkpoint, err)
	}
}

func TestConversationTaskApprovalWaitUsesOnlyTheActiveOwnedTask(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	run := prepareTaskTestRun(t, f, f.input("等待审批"))
	if task, err := f.items.SetApprovalWaiting(ctx, f.conv.ID, run.Run.ID, true); task != nil || err != nil {
		t.Fatalf("approval alone created a task: %+v, %v", task, err)
	}
	item := &WorkItem{ConversationID: f.conv.ID, RunID: run.Run.ID, Subject: "待开始", Status: WorkItemPending}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	before, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.items.SetApprovalWaiting(ctx, "foreign", run.Run.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("different conversation can update approval phase: %v", err)
	}
	waiting, err := f.items.SetApprovalWaiting(ctx, f.conv.ID, run.Run.ID, true)
	if err != nil || waiting == nil || waiting.State != ConversationTaskWaitingApproval || waiting.Revision != before.Revision+1 {
		t.Fatalf("approval wait was not persisted: %+v, %v", waiting, err)
	}
	if task, err := f.items.SetApprovalWaiting(ctx, f.conv.ID, run.Run.ID, true); task != nil || err != nil {
		t.Fatalf("duplicate approval wait wrote another revision: %+v, %v", task, err)
	}
	finishTaskTestRun(t, f, run, StatusCancelled, RunStopUserCancelled, false)
	if task, err := f.items.SetApprovalWaiting(ctx, f.conv.ID, run.Run.ID, false); task != nil || err != nil {
		t.Fatalf("late approval overwrote terminal attempt: %+v, %v", task, err)
	}
	finished, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
	if err != nil || finished.State != ConversationTaskReady || finished.ActiveRunID != "" || finished.Revision != waiting.Revision+1 {
		t.Fatalf("incorrect state after Stop: %+v, %v", finished, err)
	}
}

func TestConversationTaskMigrationKeepsPreRunTableChecklist(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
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
	for _, migration := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(migration), "%d_", &version); err != nil {
			t.Fatal(err)
		}
		if version >= 17 {
			break
		}
		script, err := migrationsFS.ReadFile(migration)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(string(script)); err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(`INSERT INTO schema_migrations (version,applied_at) VALUES (?,CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}
	old := &DB{SQL: legacy}
	conversations, messages := NewConversationRepo(old), NewMessageRepo(old)
	conv := &Conversation{Title: "旧会话"}
	if err := conversations.Create(ctx, conv); err != nil {
		t.Fatal(err)
	}
	oldUser := &Message{ConversationID: conv.ID, Role: RoleUser, Status: StatusDone, CreatedAt: time.Now().Add(-time.Minute)}
	if err := messages.Create(ctx, oldUser); err != nil {
		t.Fatal(err)
	}
	if err := messages.AppendPart(ctx, &MessagePart{MessageID: oldUser.ID, Type: PartText, Content: "旧版历史工作"}); err != nil {
		t.Fatal(err)
	}
	oldAssistant := &Message{ConversationID: conv.ID, Role: RoleAssistant, Status: StatusError, RunID: "pre-run-table", ParentID: &oldUser.ID}
	if err := messages.Create(ctx, oldAssistant); err != nil {
		t.Fatal(err)
	}
	if err := NewWorkItemRepo(old, testTaskPolicy()).Create(ctx, &WorkItem{ID: "historical-item", ConversationID: conv.ID, RunID: oldAssistant.RunID,
		Subject: "历史工作项", Status: WorkItemPending}); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	f := &taskRepositoryFixture{db: db, conv: conv, runs: NewRunRepo(db, testTaskPolicy()), items: NewWorkItemRepo(db, testTaskPolicy()), tasks: NewConversationTaskRepo(db, testTaskPolicy())}
	if tasks, err := f.tasks.List(ctx, conv.ID); err != nil || len(tasks) != 0 {
		t.Fatalf("migration guessed an active task: %+v, %v", tasks, err)
	}
	if oldItems, err := f.items.ListByConversationRun(ctx, conv.ID, oldAssistant.RunID); err != nil || len(oldItems) != 1 || oldItems[0].ID != "historical-item" {
		t.Fatalf("migration lost historical work item: %+v, %v", oldItems, err)
	}
	verified, err := f.tasks.CanAdoptLegacyRun(ctx, conv.ID, oldAssistant.RunID)
	if err != nil || !verified {
		t.Fatalf("direct message-to-origin link was not recognized: %v, %v", verified, err)
	}
	resume := PrepareRunInput{ConversationID: conv.ID, Content: "继续", TaskContinuation: &TaskContinuationInput{LegacyRunID: oldAssistant.RunID, RequestID: "adopt-old-origin"}}
	first := prepareTaskTestRun(t, f, resume)
	resume.TaskContinuation.RequestID = "repeat-adoption"
	repeat := prepareTaskTestRun(t, f, resume)
	if !repeat.Replayed || repeat.Run.ID != first.Run.ID || repeat.Run.ConversationTaskID != first.Run.ConversationTaskID {
		t.Fatalf("repeated legacy adoption forked the task: %+v, %+v", first, repeat)
	}
}

func TestConversationTaskPlanConfirmationReservesItsNamedScope(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	plans := NewPlanRepo(f.db, testTaskPolicy())
	chain := &Plan{ConversationID: f.conv.ID, Status: PlanDraft}
	if err := plans.Create(ctx, chain); err != nil {
		t.Fatal(err)
	}
	input := f.input("请先生成计划")
	input.Source, input.PlanID = RunSourcePlanGeneration, chain.ID
	generation := prepareTaskTestRun(t, f, input)
	if generation.Run.ConversationTaskID == "" {
		t.Fatal("the plan did not receive stable association at its original request")
	}
	if err := f.items.CreateForExecution(ctx, &WorkItem{ConversationID: f.conv.ID, RunID: generation.Run.ID, Subject: "禁止写入"}); !errors.Is(err, ErrTaskNotApplicable) {
		t.Fatalf("read-only planning could change the task checklist: %v", err)
	}
	finishTaskTestRun(t, f, generation, StatusDone, "", false)
	if err := plans.PublishVersion(ctx, PublishVersionInput{PlanID: chain.ID, ExpectedVersion: 0, FromStatus: PlanDraft,
		ToStatus: PlanAwaiting, GenerationRunID: generation.Run.ID, Version: PlanVersion{PlanID: chain.ID, Version: 1, Body: "待批准方案"}}); err != nil {
		t.Fatal(err)
	}
	const implementationID = "plan-implementation-fixture"
	if err := plans.ConfirmVersion(ctx, ConfirmPlanInput{ConversationID: f.conv.ID, PlanID: chain.ID, ExpectedVersion: 1,
		RunID: implementationID, WorkspacePath: input.WorkspacePath, WorkspaceMode: input.WorkspaceMode,
		WorkspaceIdentity: "replacement-directory"}); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("plan confirmation allowed workspace drift: %v", err)
	}
	if err := plans.ConfirmVersion(ctx, ConfirmPlanInput{ConversationID: f.conv.ID, PlanID: chain.ID, ExpectedVersion: 1,
		RunID: implementationID, WorkspacePath: input.WorkspacePath, WorkspaceMode: input.WorkspaceMode}); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.Get(ctx, f.conv.ID, generation.Run.ConversationTaskID)
	if err != nil || task.State != ConversationTaskPending || task.ActiveRunID != implementationID {
		t.Fatalf("pending implementation was not attached to plan task: %+v, %v", task, err)
	}
	if _, err := f.runs.ClaimPendingWithMessages(ctx, ClaimPendingInput{RunID: implementationID, ConversationID: f.conv.ID,
		Content: "开始实施", WorkspaceIdentity: "different-native-directory"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("implementation claimed despite identity drift: %v", err)
	}
	claimed, err := f.runs.ClaimPendingWithMessages(ctx, ClaimPendingInput{RunID: implementationID, ConversationID: f.conv.ID,
		Content: "开始实施", WorkspaceIdentity: input.WorkspaceIdentity})
	if err != nil || claimed.Run.ConversationTaskID != generation.Run.ConversationTaskID || claimed.Run.ContinuationOfRunID != generation.Run.ID {
		t.Fatalf("implementation lost plan lineage: %+v, %v", claimed, err)
	}
	if interrupted, err := f.runs.MarkInterrupted(ctx, implementationID, f.conv.ID, "app shutdown"); err != nil || !interrupted {
		t.Fatalf("interruption not persisted: %v, %v", interrupted, err)
	}
	task, err = f.tasks.Get(ctx, f.conv.ID, generation.Run.ConversationTaskID)
	if err != nil || task.State != ConversationTaskReady || task.ActiveRunID != "" || task.StopReason != RunStopInterrupted {
		t.Fatalf("plan task survived as active after interruption: %+v, %v", task, err)
	}
}

func TestConversationTaskFirstBindingRequiresExplicitPersistedConversationScope(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	unbound := &Conversation{Title: "未绑定的会话"}
	if err := NewConversationRepo(f.db).Create(ctx, unbound); err != nil {
		t.Fatal(err)
	}
	f.conv = unbound
	first := prepareTaskTestRun(t, f, PrepareRunInput{ConversationID: unbound.ID, Content: "无目录步骤", WorkspaceMode: WorkspaceUnbound})
	item := &WorkItem{ConversationID: unbound.ID, RunID: first.Run.ID, Subject: "后续需要目录", Status: WorkItemPending}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	finishTaskTestRun(t, f, first, StatusError, RunStopIterationLimit, false)
	task, err := f.tasks.Get(ctx, unbound.ID, item.TaskID)
	if err != nil || task.WorkspaceMode != WorkspaceUnbound || task.WorkspaceIdentity != "" {
		t.Fatalf("initial unbound task scope: %+v, %v", task, err)
	}
	root := t.TempDir()
	resume := PrepareRunInput{ConversationID: unbound.ID, Content: "继续", WorkspaceMode: WorkspaceBound,
		WorkspacePath: root, WorkspaceIdentity: "native-identity-verified-by-engine",
		TaskContinuation: &TaskContinuationInput{TaskID: task.ID, ExpectedRevision: task.Revision, RequestID: "first-bound-attempt"}}
	if _, err := f.runs.Prepare(ctx, resume); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("request override bound the task without conversation binding: %v", err)
	}
	if err := NewProjectRepo(f.db).BindWorkspace(ctx, unbound.ID, root); err != nil {
		t.Fatal(err)
	}
	override := resume
	override.WorkspacePath = t.TempDir()
	if _, err := f.runs.Prepare(ctx, override); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("override substituted different bound path: %v", err)
	}
	next := prepareTaskTestRun(t, f, resume)
	task, err = f.tasks.Get(ctx, unbound.ID, item.TaskID)
	if err != nil || task.WorkspaceMode != WorkspaceBound || task.WorkspacePath != root || task.WorkspaceIdentity != resume.WorkspaceIdentity ||
		task.ActiveRunID != next.Run.ID || next.Run.ContinuationOfRunID != first.Run.ID {
		t.Fatalf("first valid binding was not atomically captured: %+v, %v", task, err)
	}
	finishTaskTestRun(t, f, next, StatusCancelled, RunStopUserCancelled, false)
	task, err = f.tasks.Get(ctx, unbound.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	originalIdentity := task.WorkspaceIdentity
	resume.WorkspaceIdentity = "different-object-at-original-path"
	resume.TaskContinuation = &TaskContinuationInput{TaskID: task.ID, ExpectedRevision: task.Revision, RequestID: "rebind-established"}
	drifted := prepareTaskTestRun(t, f, resume)
	task, err = f.tasks.Get(ctx, unbound.ID, item.TaskID)
	if err != nil || task.WorkspaceIdentity != originalIdentity || task.ActiveRunID != drifted.Run.ID {
		t.Fatalf("established workspace scope was replaced during claim: %+v, %v", task, err)
	}
	if drifted.Run.WorkspaceIdentity != resume.WorkspaceIdentity {
		t.Fatalf("run did not retain the observed directory identity: %+v", drifted.Run)
	}
}
