package services

import (
	"context"
	"errors"
	"testing"

	"walle-agent/internal/storage"
)

func TestUpdateCriteriaCreatesRevisionAndPauses(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-update-criteria")
	items := []GoalCriterionDTO{{ID: "criterion-2", Text: "新的完成标准", Required: true, Status: "pending", Evidence: []GoalEvidenceDTO{}}}
	if err := fixture.service.UpdateCriteria(fixture.conversation.ID, goal.ID, goal.Revision, items); err != nil {
		t.Fatal(err)
	}
	updated := fixture.loadGoal(goal.ID)
	if updated.Status != storage.GoalPaused || updated.CriterionRevision != 2 || updated.Revision != goal.Revision+1 {
		t.Fatalf("updated goal = %+v", updated)
	}
	oldSet, err := fixture.goalRepo.EvidenceRepo().GetCriterionSet(context.Background(), goal.ID, 1)
	if err != nil || len(oldSet.Items) != 1 || oldSet.Items[0].ID != "criterion-1" {
		t.Fatalf("old criteria changed: %+v, %v", oldSet, err)
	}
	newSet, err := fixture.goalRepo.EvidenceRepo().GetCriterionSet(context.Background(), goal.ID, 2)
	if err != nil || len(newSet.Items) != 1 || newSet.Items[0].ID != "criterion-2" {
		t.Fatalf("new criteria = %+v, %v", newSet, err)
	}
	if err := fixture.service.UpdateCriteria(fixture.conversation.ID, goal.ID, goal.Revision, items); !errors.Is(err, storage.ErrGoalConflict) {
		t.Fatalf("stale criteria update error = %v", err)
	}
}

func TestUpdateBudgetPausesAndIncrementsExecutionRevision(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-update-budget")
	budget := GoalBudgetInput{MaxTurns: 5, MaxTokens: 100000, MaxDurationMin: 20, MaxActiveDurationMin: 15}
	if err := fixture.service.UpdateBudget(fixture.conversation.ID, goal.ID, goal.Revision, budget); err != nil {
		t.Fatal(err)
	}
	updated := fixture.loadGoal(goal.ID)
	if updated.Status != storage.GoalPaused || updated.ExecutionRevision != 2 || updated.Revision != goal.Revision+1 {
		t.Fatalf("updated goal = %+v", updated)
	}
	if err := fixture.service.UpdateBudget(fixture.conversation.ID, goal.ID, goal.Revision, budget); !errors.Is(err, storage.ErrGoalConflict) {
		t.Fatalf("stale budget update error = %v", err)
	}
}

func TestConfirmCriteriaKeepsGoalPaused(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-confirm-criteria")
	if err := fixture.goalRepo.UpdateStatus(context.Background(), goal.ID, storage.GoalBlocked); err != nil {
		t.Fatal(err)
	}
	if err := fixture.service.ConfirmCriteria(fixture.conversation.ID, goal.ID, goal.Revision); err != nil {
		t.Fatal(err)
	}
	updated := fixture.loadGoal(goal.ID)
	if updated.Status != storage.GoalPaused || updated.Revision != goal.Revision+1 {
		t.Fatalf("confirmed criteria goal = %+v", updated)
	}
	set, err := fixture.goalRepo.EvidenceRepo().GetCriterionSet(context.Background(), goal.ID, goal.CriterionRevision)
	if err != nil || !set.ConfirmedByUser {
		t.Fatalf("confirmed criteria set = %+v, %v", set, err)
	}
}
