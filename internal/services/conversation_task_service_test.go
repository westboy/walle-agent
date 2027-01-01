package services

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"
)

func TestContinueConversationTaskUsesOneRunAndPreservesHistory(t *testing.T) {
	var calls atomic.Int32
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	original := seedInterruptedTask(t, fixture, conversation.ID, false)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 || tasks[0].Status != string(storage.ConversationTaskReady) {
		t.Fatalf("original task = %+v, err = %v", tasks, err)
	}
	request := TaskContinueRequest{
		ConversationID: conversation.ID, TaskID: tasks[0].ID, ExpectedRevision: tasks[0].Revision,
		RequestID: "continue-duplicate", Content: "继续", ModelRef: fixture.input.ModelRef, PresetID: "standard",
	}
	type attempt struct {
		result *TaskContinueResult
		err    error
	}
	responses := make(chan attempt, 2)
	for range 2 {
		go func() {
			result, err := fixture.chat.ContinueTask(request)
			responses <- attempt{result, err}
		}()
	}
	first, second := <-responses, <-responses
	if first.err != nil || second.err != nil || first.result.RunID != second.result.RunID || first.result.Existing == second.result.Existing {
		t.Fatalf("duplicate results = %+v, %+v", first, second)
	}
	waitTaskRunEnd(t, fixture, first.result.RunID)
	if calls.Load() != 1 {
		t.Fatalf("provider calls = %d, want 1", calls.Load())
	}
	resumed, err := fixture.result.GetRunDetail(conversation.ID, first.result.RunID)
	if err != nil || resumed.TaskID != tasks[0].ID || resumed.ContinuationOfRunID != original.Run.ID {
		t.Fatalf("resumed run = %+v, err = %v", resumed, err)
	}
	history, err := fixture.result.GetRunWorkItems(conversation.ID, original.Run.ID)
	if err != nil || len(history) != 1 || history[0].Subject != "原任务工作项" {
		t.Fatalf("original checklist = %+v, err = %v", history, err)
	}
	request.Content = "同一请求标识尝试提交不同内容"
	if _, err := fixture.chat.ContinueTask(request); !errors.Is(err, storage.ErrTaskConflict) {
		t.Fatalf("changed duplicate error = %v, want task conflict", err)
	}
	other := createUnboundTaskConversation(t, fixture)
	if _, err := fixture.result.GetRunDetail(other.ID, first.result.RunID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-conversation history error = %v, want not found", err)
	}
}

func TestConversationTaskDTOExposesRecoveryProjection(t *testing.T) {
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	seedInterruptedTask(t, fixture, conversation.ID, false)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	task := tasks[0]
	if task.Recovery.Kind != "continue_work" || task.Recovery.PrimaryAction != "continue" {
		t.Fatalf("recovery = %+v", task.Recovery)
	}
	if task.Progress.Total != 1 || task.Progress.Pending != 1 || task.LastAttempt == nil || task.LastAttempt.FailureCode != "iteration_limit" {
		t.Fatalf("task projection = %+v", task)
	}
	if task.Objective == "" || task.CompletionCriteria == "" || task.CheckpointSummary == "" {
		t.Fatalf("task context missing: %+v", task)
	}
}

func TestRecheckTaskWorkspaceEstablishesBaselineAfterFirstRunScopeChange(t *testing.T) {
	ctx := context.Background()
	var calls atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		sendMockFullAccessReply(w, r)
	})
	cid := f.input.ConversationID
	root, err := f.chat.resolver.Resolve(ctx, cid)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agent.TaskWorkspaceIdentity(root.Path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := f.runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: cid, ProjectID: root.ProjectID, Content: f.input.Content, ModelRef: f.input.ModelRef,
		WorkspaceMode: root.Mode, WorkspacePath: root.Path, WorkspaceIdentity: identity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Finish(ctx, storage.FinishRunInput{
		ConversationID: cid, RunID: first.Run.ID, AssistantMessageID: first.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopScopeChanged, FailureCode: string(storage.RunFailureWorkspaceChanged),
	}); err != nil {
		t.Fatal(err)
	}
	repo := f.chat.taskRepo
	blocked, err := repo.GetByRun(ctx, cid, first.Run.ID)
	if err != nil || blocked.State != storage.ConversationTaskNeedsReview || blocked.StopReason != storage.RunStopScopeChanged {
		t.Fatalf("first task = %+v, err = %v", blocked, err)
	}
	before, err := repo.GetCheckpoint(ctx, cid, blocked.ID, blocked.CheckpointID)
	if err != nil || before == nil || before.BaselineDigest != "" {
		t.Fatalf("first checkpoint = %+v, err = %v", before, err)
	}

	ready, err := f.chat.RecheckTaskWorkspace(cid, blocked.ID, blocked.Revision)
	if err != nil || ready.Status != string(storage.ConversationTaskReady) || ready.StopReason != "" ||
		ready.Recovery.PrimaryAction != "continue" || ready.Revision != blocked.Revision+1 || calls.Load() != 0 {
		t.Fatalf("recheck = %+v, err = %v, model calls = %d", ready, err, calls.Load())
	}
	if _, err := f.chat.RecheckTaskWorkspace(cid, blocked.ID, blocked.Revision); !errors.Is(err, storage.ErrTaskConflict) {
		t.Fatalf("stale recheck error = %v", err)
	}
	history, err := f.runs.Get(ctx, first.Run.ID)
	if err != nil || history.CheckpointID != first.Run.CheckpointID || history.TaskRevision != blocked.Revision {
		t.Fatalf("manual review changed the historical run: %+v, err = %v", history, err)
	}
	result, err := f.chat.ContinueTask(TaskContinueRequest{
		ConversationID: cid, TaskID: ready.ID, ExpectedRevision: ready.Revision, RequestID: "after-first-recheck",
		Content: "继续", ModelRef: f.input.ModelRef, PresetID: f.input.PresetID,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskRunEnd(t, f, result.RunID)
	run, err := f.runs.Get(ctx, result.RunID)
	if err != nil || run.ContinuationOfRunID != first.Run.ID || calls.Load() != 1 {
		t.Fatalf("continuation = %+v, err = %v, model calls = %d", run, err, calls.Load())
	}
	after, err := repo.GetCheckpoint(ctx, cid, ready.ID, run.CheckpointID)
	if err != nil || after == nil || after.Sequence != before.Sequence+1 || after.BaselineDigest == "" || after.RunID != first.Run.ID {
		t.Fatalf("continuation checkpoint = %+v, err = %v", after, err)
	}
}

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

func TestConversationTaskDTOExposesPersistedWorkspaceNotice(t *testing.T) {
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	original := seedInterruptedTask(t, fixture, conversation.ID, false)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	blocked, err := fixture.chat.taskRepo.MarkScopeChanged(context.Background(), conversation.ID, tasks[0].ID, tasks[0].Revision)
	if err != nil {
		t.Fatal(err)
	}
	const summary = "工作区已按当前现场重新同步"
	reconciled, err := fixture.chat.taskRepo.ReconcileWorkspace(context.Background(), storage.ReconcileTaskWorkspaceInput{
		ConversationID: conversation.ID, TaskID: blocked.ID, SourceRunID: original.Run.ID, ExpectedRevision: blocked.Revision,
		Changes:    []storage.TaskWorkspaceChange{{Kind: "file_modified", Path: "receipt.txt"}, {Kind: "git"}},
		Checkpoint: storage.TaskCheckpointInput{Step: "workspace_reconciled", Summary: summary},
	})
	if err != nil || reconciled.State != storage.ConversationTaskReady {
		t.Fatalf("reconciled task = %+v, err = %v", reconciled, err)
	}
	record, err := fixture.chat.taskRepo.GetWorkspaceReconciliation(context.Background(), conversation.ID, reconciled.ID, reconciled.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	tasks, err = fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks after reconciliation = %+v, %v", tasks, err)
	}
	notice := tasks[0].WorkspaceNotice
	if notice == nil {
		t.Fatal("missing persisted workspace notice")
	}
	if notice.Summary != summary || notice.ReconciledAt != record.CreatedAt.Format(time.RFC3339Nano) {
		t.Fatalf("notice metadata = %+v, record = %+v", notice, record)
	}
	if len(notice.Changes) != 2 || notice.Changes[0].Kind != "file_modified" || notice.Changes[0].Path != "receipt.txt" || notice.Changes[1].Kind != "git" || notice.Changes[1].Path != "" {
		t.Fatalf("notice changes = %+v", notice.Changes)
	}
}

func TestConversationTaskDTOExposesStaleEvidence(t *testing.T) {
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	seedInterruptedTask(t, fixture, conversation.ID, false)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	ctx := context.Background()
	active, err := fixture.runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, ModelRef: fixture.input.ModelRef, PresetID: "standard",
		Content: "同步过期回执", WorkspaceMode: storage.WorkspaceUnbound,
		TaskContinuation: &storage.TaskContinuationInput{TaskID: tasks[0].ID, ExpectedRevision: tasks[0].Revision, RequestID: "stale-evidence-dto"},
	})
	if err != nil {
		t.Fatal(err)
	}
	operation, err := fixture.workItems.BeginOperation(ctx, storage.TaskOperationInput{
		ConversationID: conversation.ID, RunID: active.Run.ID, OperationKey: "file:receipt.txt",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: "receipt.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.workItems.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: conversation.ID, RunID: active.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: storage.TaskOperationSucceeded, Evidence: `{"summary":"文件写入完成","path":"receipt.txt"}`,
	}); err != nil {
		t.Fatal(err)
	}
	task, err := fixture.chat.taskRepo.Get(ctx, conversation.ID, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.chat.taskRepo.ReconcileWorkspace(ctx, storage.ReconcileTaskWorkspaceInput{
		ConversationID: conversation.ID, TaskID: task.ID, SourceRunID: active.Run.ID, ExpectedActiveRunID: active.Run.ID, ExpectedRevision: task.Revision,
		Changes:           []storage.TaskWorkspaceChange{{Kind: "file_modified", Path: "receipt.txt", OperationID: operation.ID}},
		StaleOperationIDs: []string{operation.ID},
		Checkpoint:        storage.TaskCheckpointInput{Step: "workspace_reconciled", Summary: "回执已过期", OperationIDs: []string{operation.ID}},
	}); err != nil {
		t.Fatal(err)
	}
	tasks, err = fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 || len(tasks[0].Operations) != 1 {
		t.Fatalf("tasks after reconciliation = %+v, %v", tasks, err)
	}
	if !tasks[0].Operations[0].EvidenceStale {
		t.Fatalf("stale evidence missing from DTO: %+v", tasks[0].Operations[0])
	}
}

func TestConversationTaskDTOKeepsWorkspaceNoticeAfterRunFinish(t *testing.T) {
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	_, record, summary := seedReconciledTaskContinuation(t, fixture, conversation.ID)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks after finish = %+v, %v", tasks, err)
	}
	if tasks[0].CheckpointSummary != "续作执行完成检查点" {
		t.Fatalf("finish checkpoint = %q", tasks[0].CheckpointSummary)
	}
	notice := tasks[0].WorkspaceNotice
	if notice == nil {
		t.Fatal("workspace notice disappeared after run finish")
	}
	if notice.Summary != summary || notice.ReconciledAt != record.CreatedAt.Format(time.RFC3339Nano) {
		t.Fatalf("notice metadata = %+v, record = %+v", notice, record)
	}
	if len(notice.Changes) != 2 || notice.Changes[0].Kind != "file_modified" || notice.Changes[0].Path != "receipt.txt" || notice.Changes[1].Kind != "git" {
		t.Fatalf("notice changes = %+v", notice.Changes)
	}
}

func TestConversationTaskDTOClearsWorkspaceNoticeForNewerRun(t *testing.T) {
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	seedReconciledTaskContinuation(t, fixture, conversation.ID)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks before newer run = %+v, %v", tasks, err)
	}
	ctx := context.Background()
	newer, err := fixture.runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, ModelRef: fixture.input.ModelRef, PresetID: "standard",
		Content: "后续独立执行", WorkspaceMode: storage.WorkspaceUnbound,
		TaskContinuation: &storage.TaskContinuationInput{TaskID: tasks[0].ID, ExpectedRevision: tasks[0].Revision, RequestID: "newer-without-reconciliation"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.runs.Finish(ctx, storage.FinishRunInput{
		RunID: newer.Run.ID, ConversationID: conversation.ID, AssistantMessageID: newer.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopIterationLimit,
		Checkpoint: &storage.TaskCheckpointInput{Step: "attempt_finished", Summary: "后续独立执行检查点"},
	}); err != nil {
		t.Fatal(err)
	}
	tasks, err = fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 || tasks[0].LastRunID != newer.Run.ID {
		t.Fatalf("tasks after newer run = %+v, %v", tasks, err)
	}
	if tasks[0].WorkspaceNotice != nil {
		t.Fatalf("stale workspace notice = %+v", tasks[0].WorkspaceNotice)
	}
}

func seedReconciledTaskContinuation(t *testing.T, fixture *fullAccessFixture, conversationID string) (*storage.PreparedRunRecord, *storage.TaskWorkspaceReconciliation, string) {
	t.Helper()
	ctx := context.Background()
	seedInterruptedTask(t, fixture, conversationID, false)
	tasks, err := fixture.chat.ListConversationTasks(conversationID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks before continuation = %+v, %v", tasks, err)
	}
	active, err := fixture.runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversationID, ModelRef: fixture.input.ModelRef, PresetID: "standard",
		Content: "继续并同步工作区", WorkspaceMode: storage.WorkspaceUnbound,
		TaskContinuation: &storage.TaskContinuationInput{TaskID: tasks[0].ID, ExpectedRevision: tasks[0].Revision, RequestID: "reconciled-continuation"},
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := fixture.chat.taskRepo.Get(ctx, conversationID, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	const summary = "续作执行前已同步工作区"
	reconciled, err := fixture.chat.taskRepo.ReconcileWorkspace(ctx, storage.ReconcileTaskWorkspaceInput{
		ConversationID: conversationID, TaskID: task.ID, SourceRunID: active.Run.ID, ExpectedActiveRunID: active.Run.ID, ExpectedRevision: task.Revision,
		Changes:    []storage.TaskWorkspaceChange{{Kind: "file_modified", Path: "receipt.txt"}, {Kind: "git"}},
		Checkpoint: storage.TaskCheckpointInput{Step: "workspace_reconciled", Summary: summary},
	})
	if err != nil {
		t.Fatal(err)
	}
	record, err := fixture.chat.taskRepo.GetWorkspaceReconciliation(ctx, conversationID, task.ID, reconciled.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.runs.Finish(ctx, storage.FinishRunInput{
		RunID: active.Run.ID, ConversationID: conversationID, AssistantMessageID: active.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopIterationLimit,
		Checkpoint: &storage.TaskCheckpointInput{Step: "attempt_finished", Summary: "续作执行完成检查点"},
	}); err != nil {
		t.Fatal(err)
	}
	return active, record, summary
}

func TestConversationTaskBlocksNextRunUntilUnknownOperationIsReviewed(t *testing.T) {
	var calls atomic.Int32
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	original := seedInterruptedTask(t, fixture, conversation.ID, true)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 || tasks[0].Status != string(storage.ConversationTaskNeedsReview) || len(tasks[0].Operations) != 1 {
		t.Fatalf("task with unknown effect = %+v, err = %v", tasks, err)
	}
	task := tasks[0]
	request := TaskContinueRequest{
		ConversationID: conversation.ID, TaskID: task.ID, ExpectedRevision: task.Revision,
		RequestID: "continue-after-review", Content: "继续", ModelRef: fixture.input.ModelRef, PresetID: "standard",
	}
	if _, err := fixture.chat.ContinueTask(request); !errors.Is(err, storage.ErrTaskNeedsReview) {
		t.Fatalf("continuation error = %v, want needs review", err)
	}
	if calls.Load() != 0 {
		t.Fatal("unknown effect dispatched a new provider call")
	}
	operation := task.Operations[0]
	if operation.RunID != original.Run.ID || operation.Status != string(storage.TaskOperationUnknown) || !operation.ReviewRequired {
		t.Fatalf("operation = %+v", operation)
	}
	reviewed, err := fixture.chat.ResolveTaskOperation(conversation.ID, task.ID, operation.ID, task.Revision,
		"verified_applied", "隔离服务的请求日志确认该操作已经生效")
	if err != nil || reviewed.Status != string(storage.ConversationTaskReady) {
		t.Fatalf("reviewed task = %+v, err = %v", reviewed, err)
	}
	request.ExpectedRevision = reviewed.Revision
	result, err := fixture.chat.ContinueTask(request)
	if err != nil {
		t.Fatal(err)
	}
	waitTaskRunEnd(t, fixture, result.RunID)
	if calls.Load() != 1 {
		t.Fatalf("provider calls after review = %d, want 1", calls.Load())
	}
}

func TestContinueBoundLegacyRunInitializesWorkspaceBeforeModel(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	f := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); sendMockFullAccessReply(w, r) })
	cid := f.input.ConversationID
	root, err := f.chat.resolver.Resolve(ctx, cid)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agent.TaskWorkspaceIdentity(root.Path)
	if err != nil {
		t.Fatal(err)
	}
	old, err := f.runs.Prepare(ctx, storage.PrepareRunInput{ConversationID: cid, Content: "历史请求", ProjectID: root.ProjectID,
		WorkspaceMode: root.Mode, WorkspacePath: root.Path, WorkspaceIdentity: identity, ModelRef: f.input.ModelRef, PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.runs.Finish(ctx, storage.FinishRunInput{RunID: old.Run.ID, ConversationID: cid, AssistantMessageID: old.AssistantMessage.ID, MessageStatus: storage.StatusDone}); err != nil {
		t.Fatal(err)
	}
	result, err := f.chat.ContinueLegacyTask(LegacyTaskContinueRequest{ConversationID: cid, RunID: old.Run.ID, RequestID: "bound-adopt", Content: "继续", ModelRef: f.input.ModelRef, PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskRunEnd(t, f, result.RunID)
	run, err := f.runs.Get(ctx, result.RunID)
	if err != nil {
		t.Fatal(err)
	}
	cp, err := f.chat.taskRepo.GetCheckpoint(ctx, cid, run.ConversationTaskID, run.CheckpointID)
	if err != nil || cp == nil || cp.BaselineDigest == "" || run.ContinuationOfRunID != old.Run.ID || calls.Load() != 1 {
		t.Fatalf("bound legacy cp=%+v, err=%v calls=%d", cp, err, calls.Load())
	}
}

func TestContinueLegacyTaskAdoptsHistoricalRun(t *testing.T) {
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	ctx := context.Background()
	original, err := fixture.runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, ModelRef: fixture.input.ModelRef, PresetID: "standard",
		Content: "历史执行请求", WorkspaceMode: storage.WorkspaceUnbound,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.runs.Finish(ctx, storage.FinishRunInput{
		RunID: original.Run.ID, ConversationID: conversation.ID, AssistantMessageID: original.AssistantMessage.ID,
		MessageStatus: storage.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	result, err := fixture.chat.ContinueLegacyTask(LegacyTaskContinueRequest{
		ConversationID: conversation.ID, RunID: original.Run.ID, RequestID: "legacy-service-continue",
		Content: "继续", ModelRef: fixture.input.ModelRef, PresetID: "standard",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitTaskRunEnd(t, fixture, result.RunID)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 || tasks[0].Source != "legacy" || tasks[0].LastRunID != result.RunID {
		t.Fatalf("legacy adoption = %+v, %v", tasks, err)
	}
	detail, err := fixture.result.GetRunDetail(conversation.ID, result.RunID)
	if err != nil || detail.ContinuationOfRunID != original.Run.ID {
		t.Fatalf("legacy continuation detail = %+v, %v", detail, err)
	}
}

func TestEndTaskPreservesHistoryAndMakesTerminal(t *testing.T) {
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	seedInterruptedTask(t, fixture, conversation.ID, false)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	ended, err := fixture.chat.EndTask(conversation.ID, tasks[0].ID, tasks[0].Revision)
	if err != nil || ended.Status != "ended" {
		t.Fatalf("ended task = %+v, %v", ended, err)
	}
	again, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(again) != 1 || again[0].Status != "ended" || again[0].LastRunID != tasks[0].LastRunID {
		t.Fatalf("terminal task history = %+v, %v", again, err)
	}
}

func createUnboundTaskConversation(t *testing.T, fixture *fullAccessFixture) *ConversationDTO {
	t.Helper()
	conversation, err := fixture.chat.CreateConversation(fixture.input.ModelRef, "standard")
	if err != nil {
		t.Fatal(err)
	}
	return conversation
}

func seedInterruptedTask(t *testing.T, fixture *fullAccessFixture, conversationID string, recordUnknown bool) *storage.PreparedRunRecord {
	t.Helper()
	ctx := context.Background()
	record, err := fixture.runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversationID, ModelRef: fixture.input.ModelRef, PresetID: "standard",
		Content: "保持原任务的持续进度", WorkspaceMode: storage.WorkspaceUnbound,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.workItems.CreateForExecution(ctx, &storage.WorkItem{
		ConversationID: conversationID, RunID: record.Run.ID, Subject: "原任务工作项", Status: storage.WorkItemPending,
	}); err != nil {
		t.Fatal(err)
	}
	if recordUnknown {
		if _, err := fixture.workItems.BeginOperation(ctx, storage.TaskOperationInput{
			ConversationID: conversationID, RunID: record.Run.ID, OperationKey: "effect-test-key",
			ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", Scope: "隔离服务请求", ReviewRequired: recordUnknown,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := fixture.runs.Finish(ctx, storage.FinishRunInput{
		RunID: record.Run.ID, ConversationID: conversationID, AssistantMessageID: record.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopIterationLimit,
		FailureCode: string(storage.RunFailureIterationLimit),
	}); err != nil {
		t.Fatal(err)
	}
	return record
}

func waitTaskRunEnd(t *testing.T, fixture *fullAccessFixture, runID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		run, err := fixture.runs.Get(context.Background(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status == storage.RunDone {
			return
		}
		if run.Status != storage.RunRunning {
			t.Fatalf("Run %s unexpectedly ended: %+v", runID, run)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("Run %s did not complete", runID)
}

func TestContinueConversationTaskCarriesOrderedAttachmentsAndRejectsReorderedReplay(t *testing.T) {
	var calls atomic.Int32
	fixture := newFullAccessFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		sendMockFullAccessReply(w, r)
	})
	conversation := createUnboundTaskConversation(t, fixture)
	seedInterruptedTask(t, fixture, conversation.ID, false)
	tasks, err := fixture.chat.ListConversationTasks(conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, %v", tasks, err)
	}
	firstAttachment, err := fixture.messages.StageAttachment(t.Context(), conversation.ID, storage.AttachmentInfo{Name: "first.txt", MediaType: "text/plain"}, []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	secondAttachment, err := fixture.messages.StageAttachment(t.Context(), conversation.ID, storage.AttachmentInfo{Name: "second.txt", MediaType: "text/plain"}, []byte("second"))
	if err != nil {
		t.Fatal(err)
	}
	request := TaskContinueRequest{
		ConversationID: conversation.ID, TaskID: tasks[0].ID, ExpectedRevision: tasks[0].Revision,
		RequestID: "continue-with-attachments", Content: "继续", ModelRef: fixture.input.ModelRef, PresetID: "standard",
		AttachmentIDs: []string{firstAttachment.ID, secondAttachment.ID},
	}
	result, err := fixture.chat.ContinueTask(request)
	if err != nil {
		t.Fatal(err)
	}
	waitTaskRunEnd(t, fixture, result.RunID)
	refs, err := fixture.runs.ListAttachmentRefs(t.Context(), conversation.ID, result.RunID)
	if err != nil || len(refs) != 2 || refs[0].AttachmentID != firstAttachment.ID || refs[1].AttachmentID != secondAttachment.ID ||
		refs[0].Source != storage.AttachmentRefNew || refs[1].Source != storage.AttachmentRefNew || refs[0].Ordinal != 0 || refs[1].Ordinal != 1 {
		t.Fatalf("continuation attachment refs = %+v, %v", refs, err)
	}
	replayed, err := fixture.chat.ContinueTask(request)
	if err != nil || replayed == nil || !replayed.Existing || replayed.RunID != result.RunID {
		t.Fatalf("same attachment replay = %+v, %v", replayed, err)
	}
	request.AttachmentIDs = []string{secondAttachment.ID, firstAttachment.ID}
	if _, err := fixture.chat.ContinueTask(request); !errors.Is(err, storage.ErrTaskConflict) {
		t.Fatalf("reordered attachment replay error = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("provider calls = %d, want 1", calls.Load())
	}
}
