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
		State: storage.ConversationTaskReady, LatestRunID: "run", MaxTurns: 3, MaxTokens: 100, MaxDurationMs: 60000,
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
		{name: "iteration limit", status: storage.RunFailed, stop: storage.RunStopIterationLimit, failure: storage.RunFailureIterationLimit, usage: storage.TaskBudgetUsage{Runs: 1}, want: true},
		{name: "temporary provider failure", status: storage.RunFailed, stop: storage.RunStopTemporaryFailure, failure: storage.RunFailureProviderServer, usage: storage.TaskBudgetUsage{Runs: 1}, want: true},
		{name: "configuration failure", status: storage.RunFailed, stop: storage.RunStopTemporaryFailure, failure: storage.RunFailureProviderAuth, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "user stopped", status: storage.RunCancelled, stop: storage.RunStopUserCancelled, failure: storage.RunFailureUserCancelled, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "interrupted", status: storage.RunInterrupted, stop: storage.RunStopInterrupted, failure: storage.RunFailureInterrupted, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "unknown effect", status: storage.RunFailed, stop: storage.RunStopUnknownEffect, failure: storage.RunFailureOperationUnknown, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "scope changed", status: storage.RunFailed, stop: storage.RunStopScopeChanged, failure: storage.RunFailureWorkspaceChanged, usage: storage.TaskBudgetUsage{Runs: 1}},
		{name: "run budget stop", status: storage.RunCancelled, stop: storage.RunStopBudgetExhausted, failure: storage.RunFailureBudgetExhausted, usage: storage.TaskBudgetUsage{Runs: 1}, exhausted: true},
		{name: "turn budget", status: storage.RunDone, usage: storage.TaskBudgetUsage{Runs: 3}, exhausted: true},
		{name: "token budget", status: storage.RunDone, usage: storage.TaskBudgetUsage{Runs: 1, Tokens: 100}, exhausted: true},
		{name: "duration budget", status: storage.RunDone, usage: storage.TaskBudgetUsage{Runs: 1}, createdAt: now.Add(-time.Minute), exhausted: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			task := baseTask
			if !test.createdAt.IsZero() {
				task.CreatedAt = test.createdAt
			}
			run := &storage.Run{ID: "run", ConversationTaskID: task.ID, Status: test.status, StopReason: test.stop, FailureCode: string(test.failure)}
			got, exhausted := TaskAutoContinueDecision(&task, run, test.usage, now)
			if got != test.want || exhausted != test.exhausted {
				t.Fatalf("decision = %v/%v, want %v/%v", got, exhausted, test.want, test.exhausted)
			}
		})
	}
}

func TestTaskAutoContinueDecisionRejectsNonOrdinaryTasks(t *testing.T) {
	now := time.Now().UTC()
	for _, source := range []string{storage.ConversationTaskSourcePlan, storage.ConversationTaskSourceGoal} {
		task := &storage.ConversationTask{ID: "task", Source: source, State: storage.ConversationTaskReady, LatestRunID: "run", CreatedAt: now}
		run := &storage.Run{ID: "run", ConversationTaskID: task.ID, Status: storage.RunDone}
		if continueTask, exhausted := TaskAutoContinueDecision(task, run, storage.TaskBudgetUsage{Runs: 1}, now); continueTask || exhausted {
			t.Fatalf("source %s was auto-continued", source)
		}
	}
}
