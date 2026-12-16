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
			ToolName: "shell_exec", ToolIdentity: "builtin:shell_exec", Scope: "隔离服务请求",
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
