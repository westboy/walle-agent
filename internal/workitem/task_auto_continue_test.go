package workitem

import (
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func TestTaskAutoContinueDecision(t *testing.T) {
	now := time.Now().UTC()
	baseTask := storage.ConversationTask{
		ID: "task", ConversationID: "conv", Source: storage.ConversationTaskSourceChat,
		State: storage.ConversationTaskReady, LatestRunID: "run", MaxTurns: 3, MaxDurationMs: 60000,
		CreatedAt: now,
	}
	tests := []struct {
		name      string
		status    string
		stop      storage.RunStopReason
		failure   storage.RunFailureCode
		usage     storage.TaskBudgetUsage
		createdAt time.Time
		want      bool
		exhausted bool
	}{
		{name: "unfinished done", status: storage.RunDone, usage: storage.TaskBudgetUsage{Runs: 1}, want: true},
		{name: "iteration limit", status: storage.RunFailed, stop: storage.RunStopIterationLimit, failure: storage.RunFailureIterationLimit, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "iteration limit at budget boundary", status: storage.RunFailed, stop: storage.RunStopIterationLimit, failure: storage.RunFailureIterationLimit, usage: storage.TaskBudgetUsage{Runs: 3}},
		{name: "temporary provider failure", status: storage.RunFailed, stop: storage.RunStopTemporaryFailure, failure: storage.RunFailureProviderServer, usage: storage.TaskBudgetUsage{Runs: 1}, want: true},
		{name: "configuration failure", status: storage.RunFailed, stop: storage.RunStopTemporaryFailure, failure: storage.RunFailureProviderAuth, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "tool preparation failure", status: storage.RunFailed, stop: storage.RunStopTemporaryFailure, failure: storage.RunFailureToolFailed, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "internal execution failure", status: storage.RunFailed, stop: storage.RunStopTemporaryFailure, failure: storage.RunFailureInternal, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "tool batch execution failure", status: storage.RunFailed, stop: storage.RunStopTemporaryFailure, failure: storage.RunFailureToolBatchFailed, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "operation evidence failure", status: storage.RunFailed, stop: storage.RunStopTemporaryFailure, failure: storage.RunFailureOperationEvidence, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "usage persistence failure", status: storage.RunFailed, stop: storage.RunStopTemporaryFailure, failure: storage.RunFailureUsagePersistence, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "user stopped", status: storage.RunCancelled, stop: storage.RunStopUserCancelled, failure: storage.RunFailureUserCancelled, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "interrupted", status: storage.RunInterrupted, stop: storage.RunStopInterrupted, failure: storage.RunFailureInterrupted, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "unknown effect", status: storage.RunFailed, stop: storage.RunStopUnknownEffect, failure: storage.RunFailureOperationUnknown, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "scope changed", status: storage.RunFailed, stop: storage.RunStopScopeChanged, failure: storage.RunFailureWorkspaceChanged, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "run budget stop", status: storage.RunCancelled, stop: storage.RunStopBudgetExhausted, failure: storage.RunFailureBudgetExhausted, usage: storage.TaskBudgetUsage{Runs: 1}, exhausted: true},
		{name: "turn budget", status: storage.RunDone, usage: storage.TaskBudgetUsage{Runs: 3}, exhausted: true},
		{name: "duration budget", status: storage.RunDone, usage: storage.TaskBudgetUsage{Runs: 1, ActiveTime: time.Minute}, exhausted: true},
		{name: "idle time between runs", status: storage.RunDone, usage: storage.TaskBudgetUsage{Runs: 2, ActiveTime: time.Second}, createdAt: now.Add(-24 * time.Hour), want: true},
		{name: "no progress", status: storage.RunFailed, stop: storage.RunStopNoProgress, failure: storage.RunFailureNoProgress, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "workspace unbound", status: storage.RunDone, stop: storage.RunStopWorkspaceUnbound, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "capability unavailable", status: storage.RunDone, stop: storage.RunStopCapabilityUnavailable, usage: storage.TaskBudgetUsage{Runs: 1}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			task := baseTask
			if !test.createdAt.IsZero() {
				task.CreatedAt = test.createdAt
			}
			run := &storage.Run{ID: "run", ConversationTaskID: task.ID, Status: test.status, StopReason: test.stop, FailureCode: string(test.failure)}
			items := []storage.WorkItem{{Status: storage.WorkItemPending, CreatedByRunID: run.ID}}
			got := TaskAutoContinueDecision(&task, run, items, nil, test.usage)
			if got.Continue != test.want || got.BudgetExhausted != test.exhausted {
				t.Fatalf("decision = %+v, want %v/%v", got, test.want, test.exhausted)
			}
		})
	}
}

func TestTaskAutoContinueDecisionRejectsNonOrdinaryTasks(t *testing.T) {
	now := time.Now().UTC()
	for _, source := range []string{storage.ConversationTaskSourcePlan, storage.ConversationTaskSourceGoal} {
		task := &storage.ConversationTask{ID: "task", Source: source, State: storage.ConversationTaskReady, LatestRunID: "run", CreatedAt: now}
		run := &storage.Run{ID: "run", ConversationTaskID: task.ID, Status: storage.RunDone}
		if decision := TaskAutoContinueDecision(task, run, []storage.WorkItem{{Status: storage.WorkItemPending, CreatedByRunID: run.ID}}, nil, storage.TaskBudgetUsage{Runs: 1}); decision.Continue || decision.BudgetExhausted {
			t.Fatalf("source %s was auto-continued", source)
		}
	}
}

func TestAutoContinuationUsesSameTimeLimitForProjectAndChat(t *testing.T) {
	task := &storage.ConversationTask{ID: "t", Source: storage.ConversationTaskSourceChat, State: storage.ConversationTaskReady,
		LatestRunID: "r", MaxDurationMs: storage.DefaultTaskMaxDurationMs}
	run := &storage.Run{ID: "r", ConversationTaskID: task.ID, Status: storage.RunDone}
	items := []storage.WorkItem{{Status: storage.WorkItemPending, CreatedByRunID: run.ID}}
	for _, mode := range []string{storage.WorkspaceBound, storage.WorkspaceUnbound} {
		task.WorkspaceMode = mode
		usage := storage.TaskBudgetUsage{Runs: 1, ActiveTime: 20 * time.Minute}
		if d := TaskAutoContinueDecision(task, run, items, nil, usage); !d.Continue || d.RemainingTime != 10*time.Minute {
			t.Fatalf("%s remaining time = %+v", mode, d)
		}
		usage.ActiveTime = 30 * time.Minute
		if d := TaskAutoContinueDecision(task, run, items, nil, usage); !d.BudgetExhausted {
			t.Fatalf("%s should stop at duration limit: %+v", mode, d)
		}
	}
}

func TestSuccessfulRunNeedsActionableProgress(t *testing.T) {
	run := &storage.Run{ID: "r", Status: storage.RunDone}
	done := storage.WorkItem{Status: storage.WorkItemCompleted, UpdatedByRunID: run.ID}
	open := storage.WorkItem{Status: storage.WorkItemInProgress, CreatedByRunID: "old"}
	for _, items := range [][]storage.WorkItem{nil, {done}, {open}, {open, {Status: storage.WorkItemCompleted, NeedsReview: true, UpdatedByRunID: run.ID}}} {
		if taskAttemptMayAutoContinue(run, items, nil) {
			t.Fatalf("unexpected continuation: %+v", items)
		}
	}
	if !taskAttemptMayAutoContinue(run, []storage.WorkItem{done, open}, nil) {
		t.Fatal("genuine checklist progress did not continue")
	}
}

func TestSuccessfulRunCountsActualOperationProgress(t *testing.T) {
	run := &storage.Run{ID: "r", Status: storage.RunDone}
	open := storage.WorkItem{Status: storage.WorkItemInProgress, CreatedByRunID: "old"}
	for _, status := range []storage.TaskOperationStatus{
		storage.TaskOperationSucceeded, storage.TaskOperationFailed, storage.TaskOperationUnknown,
	} {
		operations := []storage.TaskOperation{{RunID: run.ID, Status: status}}
		if !taskAttemptMayAutoContinue(run, []storage.WorkItem{open}, operations) {
			t.Fatalf("actual %s operation must count as progress", status)
		}
	}
	blocked := []storage.TaskOperation{{RunID: run.ID, Status: storage.TaskOperationUnknown, ReviewRequired: true}}
	if taskAttemptMayAutoContinue(run, []storage.WorkItem{open}, blocked) {
		t.Fatal("explicit review operation must block automatic continuation")
	}
	notStarted := []storage.TaskOperation{{RunID: run.ID, Status: storage.TaskOperationFailed, NotStarted: true}}
	if taskAttemptMayAutoContinue(run, []storage.WorkItem{open}, notStarted) {
		t.Fatal("pre-launch rejection must not create automatic progress")
	}
}
