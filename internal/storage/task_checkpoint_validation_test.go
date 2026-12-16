package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestValidateTaskCheckpointInputRejectsOversizedBaseline(t *testing.T) {
	err := ValidateTaskCheckpointInput(TaskCheckpointInput{
		Step: "attempt_finished", BaselineDigest: strings.Repeat("a", 64), BaselineJSON: strings.Repeat("x", 1<<20),
	})
	if !errors.Is(err, ErrTaskCheckpointValidation) || !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("oversized baseline validation error = %v", err)
	}
}

func TestWriteTaskCheckpointReturnsValidationSentinel(t *testing.T) {
	f := newTaskRepositoryFixture(t)
	ctx := context.Background()
	prepared := prepareTaskTestRun(t, f, f.input("检查点输入校验"))
	item := &WorkItem{ConversationID: f.conv.ID, RunID: prepared.Run.ID, Subject: "校验基线", Status: WorkItemPending}
	if err := f.items.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	task, err := f.tasks.Get(ctx, f.conv.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.tasks.ReconcileWorkspace(ctx, ReconcileTaskWorkspaceInput{
		ConversationID: f.conv.ID, TaskID: task.ID, SourceRunID: prepared.Run.ID,
		ExpectedActiveRunID: prepared.Run.ID, ExpectedRevision: task.Revision,
		Changes: []TaskWorkspaceChange{{Kind: "rechecked"}},
		Checkpoint: TaskCheckpointInput{
			Step: "workspace_rechecked", Summary: "超限基线", BaselineDigest: strings.Repeat("a", 64), BaselineJSON: strings.Repeat("x", 1<<20),
		},
	})
	if !errors.Is(err, ErrTaskCheckpointValidation) || !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("writeTaskCheckpoint validation error = %v", err)
	}
}

func TestValidateTaskCheckpointInputRejectsOversizedOperationIDs(t *testing.T) {
	err := ValidateTaskCheckpointInput(TaskCheckpointInput{
		Step: "attempt_finished", OperationIDs: []string{strings.Repeat("x", 1<<20)},
	})
	if !errors.Is(err, ErrTaskCheckpointValidation) || !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("oversized operation ID validation error = %v", err)
	}
}
