package services

import (
	"errors"
	"testing"

	"walle-agent/internal/storage"
)

func TestGoalOperationsRejectCrossConversationIDs(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-a")
	if err := fixture.service.Pause("conversation-b", goal.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross conversation pause error = %v", err)
	}
	got := fixture.loadGoal(goal.ID)
	if got.Status != storage.GoalActive {
		t.Fatalf("cross conversation pause mutated goal: %s", got.Status)
	}
}

func TestGoalStartReturnsSameGoalForSameRequest(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	input := fixture.startInput(fixture.conversation.ID, "request-a")
	first := fixture.start(input)
	second := fixture.start(input)
	if first.ID != second.ID || fixture.goalCount(fixture.conversation.ID) != 1 {
		t.Fatalf("duplicate start created another goal: %s != %s", first.ID, second.ID)
	}
	if first.SchemaVersion != 2 || first.CriterionRevision != 1 || first.ExecutionRevision != 1 {
		t.Fatalf("unexpected v2 goal metadata: %+v", first)
	}
}

func TestGoalStartRequiresRequestID(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	input := fixture.startInput(fixture.conversation.ID, "")
	if _, err := fixture.service.Start(input); err == nil {
		t.Fatal("expected missing request id to fail")
	}
	if got := fixture.goalCount(fixture.conversation.ID); got != 0 {
		t.Fatalf("invalid start created %d goals", got)
	}
}

func TestGoalConfirmRejectsStaleRevision(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-confirm")
	if err := fixture.service.Confirm(fixture.conversation.ID, goal.ID, goal.Revision+1); !errors.Is(err, storage.ErrGoalConflict) {
		t.Fatalf("stale confirm error = %v", err)
	}
	if got := fixture.loadGoal(goal.ID); got.Status != storage.GoalActive {
		t.Fatalf("stale confirm mutated goal: %s", got.Status)
	}
}

func TestGoalOperationsUseOwnedGoal(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-owned")
	if err := fixture.service.Resume("other", goal.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross conversation resume error = %v", err)
	}
	if err := fixture.service.Cancel("other", goal.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross conversation cancel error = %v", err)
	}
	if err := fixture.service.Confirm("other", goal.ID, goal.Revision); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross conversation confirm error = %v", err)
	}
	if got := fixture.loadGoal(goal.ID); got.Status != storage.GoalActive {
		t.Fatalf("cross conversation operations mutated goal: %s", got.Status)
	}
}
