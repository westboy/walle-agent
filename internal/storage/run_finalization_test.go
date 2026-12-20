package storage

import (
	"context"
	"errors"
	"testing"
)

func TestFinishRunPassesFailureCodeToTerminalPolicy(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	var captured TaskTerminalFacts
	policy := testTaskPolicy()
	policy.Terminal = func(facts TaskTerminalFacts) TaskTerminalDecision {
		captured = facts
		return TaskTerminalDecision{State: ConversationTaskReady, StopReason: facts.StopReason}
	}
	runs := NewRunRepo(f.db, policy)
	items := NewWorkItemRepo(f.db, policy)
	prepared, err := runs.Prepare(ctx, f.input("失败码进入终态"))
	if err != nil {
		t.Fatal(err)
	}
	item := &WorkItem{ConversationID: f.conv.ID, RunID: prepared.Run.ID, Subject: "保留任务", Status: WorkItemInProgress}
	if err := items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(ctx, FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusError, FailurePhase: "operation_evidence", FailureCode: string(RunFailureOperationEvidence), StopReason: RunStopTemporaryFailure,
	}); err != nil {
		t.Fatal(err)
	}
	if !captured.TaskLinked || captured.FailureCode != RunFailureOperationEvidence || captured.FailurePhase != "operation_evidence" {
		t.Fatalf("terminal facts = %+v", captured)
	}
}

func TestRetryFinalizationRejectsChangedExecutionIntent(t *testing.T) {
	ctx := context.Background()
	f := newTaskRepositoryFixture(t)
	prepared := prepareTaskTestRun(t, f, f.input("终态意图"))
	input := FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: f.conv.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: StatusError, FailurePhase: "run_error", FailureCode: string(RunFailureInternal), StopReason: RunStopTemporaryFailure,
	}
	if err := f.runs.SaveFinalization(ctx, input); err != nil {
		t.Fatal(err)
	}
	changed := input
	changed.FailureCode = string(RunFailureProviderServer)
	if _, err := f.runs.RetryFinalization(ctx, f.conv.ID, prepared.Run.ID, &changed); !errors.Is(err, ErrFinalizationConflict) {
		t.Fatalf("changed intent error = %v", err)
	}
	stored, err := f.runs.GetFinalization(ctx, f.conv.ID, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Input.FailureCode != input.FailureCode || stored.Input.FailurePhase != input.FailurePhase || stored.Input.StopReason != input.StopReason {
		t.Fatalf("stored intent changed: %+v", stored.Input)
	}
	if _, err := f.runs.RetryFinalization(ctx, f.conv.ID, prepared.Run.ID, &input); err != nil {
		t.Fatal(err)
	}
	run, err := f.runs.Get(ctx, prepared.Run.ID)
	if err != nil || run.Status != RunFailed || run.FailureCode != input.FailureCode {
		t.Fatalf("retried run = %+v, %v", run, err)
	}
}
