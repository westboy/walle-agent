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

func TestRetryFinalizationComparesProgressTail(t *testing.T) {
	ctx := context.Background()
	f := newMessageProgressFixture(t)
	input := FinishRunInput{
		RunID: f.owner.RunID, ConversationID: f.owner.ConversationID, AssistantMessageID: f.owner.MessageID,
		MessageStatus: StatusError, FailurePhase: "run_error", FailureCode: string(RunFailureInternal), StopReason: RunStopTemporaryFailure,
		ProgressTail: &ProgressTextInput{PartID: "terminal-tail", Text: "保存的终态尾部"},
	}
	if err := f.runs.SaveFinalization(ctx, input); err != nil {
		t.Fatal(err)
	}
	changed := input
	changed.ProgressTail = &ProgressTextInput{PartID: "terminal-tail", Text: "不同的终态尾部"}
	if _, err := f.runs.RetryFinalization(ctx, f.owner.ConversationID, f.owner.RunID, &changed); !errors.Is(err, ErrFinalizationConflict) {
		t.Fatalf("changed tail error = %v", err)
	}
	stored, err := f.runs.GetFinalization(ctx, f.owner.ConversationID, f.owner.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Input.ProgressTail == nil || stored.Input.ProgressTail.Text != input.ProgressTail.Text {
		t.Fatalf("stored tail changed: %+v", stored.Input.ProgressTail)
	}
	if _, err := f.runs.RetryFinalization(ctx, f.owner.ConversationID, f.owner.RunID, &input); err != nil {
		t.Fatal(err)
	}
	snapshot := f.snapshot(t)
	if !snapshot.Finalized || len(snapshot.Parts) != 1 || snapshot.Parts[0].Text != input.ProgressTail.Text || !snapshot.Parts[0].Sealed {
		t.Fatalf("retried tail = %+v", snapshot)
	}
}

func TestFinishRunRetriesTransientSQLiteBusy(t *testing.T) {
	for _, code := range []int{5, 6} {
		t.Run(DatabaseErrorKind(code), func(t *testing.T) {
			f := newTaskRepositoryFixture(t)
			prepared := prepareTaskTestRun(t, f, f.input("终态锁重试"))
			attempts, _ := useTransientSQLiteErrors(t, f, code, 1)
			if err := f.runs.Finish(t.Context(), FinishRunInput{
				RunID: prepared.Run.ID, ConversationID: f.conv.ID,
				AssistantMessageID: prepared.AssistantMessage.ID, MessageStatus: StatusDone,
			}); err != nil {
				t.Fatalf("Finish() error = %v", err)
			}
			if got := attempts.Load(); got != 2 {
				t.Fatalf("transaction attempts = %d, want 2", got)
			}
			run, err := f.runs.Get(t.Context(), prepared.Run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if run.Status != RunDone || run.FinishedAt == nil {
				t.Fatalf("finished run = %+v", run)
			}
		})
	}
}
