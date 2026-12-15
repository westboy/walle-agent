package services

import (
	"context"
	"errors"
	"testing"

	"walle-agent/internal/storage"
)

func TestConfirmCriterionPersistsUserEvidenceAndChecksRevision(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-confirm-criterion")
	if err := fixture.goalRepo.UpdateStatus(context.Background(), goal.ID, storage.GoalAwaitingReview); err != nil {
		t.Fatal(err)
	}
	repo := fixture.goalRepo.EvidenceRepo()
	set, err := repo.GetCriterionSet(context.Background(), goal.ID, goal.CriterionRevision)
	if err != nil {
		t.Fatal(err)
	}
	set.Items[0].Status = "unknown"
	set.Items[0].Verification = "manual"
	if err := repo.SaveCriterionSet(context.Background(), *set); err != nil {
		t.Fatal(err)
	}
	if err := fixture.service.ConfirmCriterion(fixture.conversation.ID, goal.ID, "criterion-1", goal.Revision+1); !errors.Is(err, storage.ErrGoalConflict) {
		t.Fatalf("stale confirmation error = %v", err)
	}
	if err := fixture.service.ConfirmCriterion(fixture.conversation.ID, goal.ID, "criterion-1", goal.Revision); err != nil {
		t.Fatal(err)
	}
	updated, err := repo.GetCriterionSet(context.Background(), goal.ID, goal.CriterionRevision)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Items) != 1 || updated.Items[0].Status != "satisfied" {
		t.Fatalf("confirmed criterion = %+v", updated.Items)
	}
	evidence, err := repo.ListEvidence(context.Background(), goal.ID, goal.CriterionRevision)
	if err != nil {
		t.Fatal(err)
	}
	if len(evidence) != 1 || evidence[0].Kind != "user_confirmation" || evidence[0].CriterionID != "criterion-1" {
		t.Fatalf("user confirmation evidence = %+v", evidence)
	}
}

func TestGoalDTOIncludesLatestJudgeReason(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-judge-reason")
	if err := fixture.goalRepo.EvidenceRepo().SaveJudgment(context.Background(), storage.GoalJudgment{
		GoalID: goal.ID, CriterionRevision: goal.CriterionRevision, RunID: "run-1", Decision: "continue", Reason: "等待真实证据",
	}); err != nil {
		t.Fatal(err)
	}
	goals, err := fixture.service.List(fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 1 || goals[0].JudgeReason != "等待真实证据" || goals[0].JudgeDecision != "continue" {
		t.Fatalf("goal judge projection = %+v", goals)
	}
}

func TestConfirmCriterionRejectsPendingOrWrongState(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-confirm-pending")
	if err := fixture.service.ConfirmCriterion(fixture.conversation.ID, goal.ID, "criterion-1", goal.Revision); err == nil {
		t.Fatal("active goal with pending criterion must not be confirmed")
	}
	if err := fixture.goalRepo.UpdateStatus(context.Background(), goal.ID, storage.GoalAwaitingReview); err != nil {
		t.Fatal(err)
	}
	if err := fixture.service.ConfirmCriterion(fixture.conversation.ID, goal.ID, "criterion-1", goal.Revision); err == nil {
		t.Fatal("pending criterion must not be confirmed")
	}
}

func TestGoalCriterionActionsProjection(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-criterion-actions")
	if err := fixture.goalRepo.UpdateStatus(context.Background(), goal.ID, storage.GoalAwaitingReview); err != nil {
		t.Fatal(err)
	}
	repo := fixture.goalRepo.EvidenceRepo()
	set, err := repo.GetCriterionSet(context.Background(), goal.ID, goal.CriterionRevision)
	if err != nil {
		t.Fatal(err)
	}
	set.Items = []storage.GoalCriterionItem{
		{ID: "criterion-1", Text: "测试通过", Required: true, Verification: "auto", Status: "satisfied"},
		{ID: "auto", Text: "自动通过", Required: true, Verification: "auto", Status: "satisfied"},
		{ID: "manual", Text: "人工确认", Required: true, Verification: "manual", Status: "unknown"},
		{ID: "optional", Text: "可选确认", Required: false, Verification: "manual", Status: "unknown"},
	}
	if err := repo.SaveCriterionSet(context.Background(), *set); err != nil {
		t.Fatal(err)
	}
	goals, err := fixture.service.List(fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	items := goals[0].Criteria
	byID := make(map[string]GoalCriterionDTO, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	if len(items) != 4 || len(byID["auto"].AllowedActions) != 0 || len(byID["manual"].AllowedActions) != 1 || byID["manual"].AllowedActions[0] != "confirm" || len(byID["optional"].AllowedActions) != 0 {
		t.Fatalf("criterion actions = %+v", items)
	}
	set.Items[0].Status = "pending"
	if err := repo.SaveCriterionSet(context.Background(), *set); err != nil {
		t.Fatal(err)
	}
	goals, err = fixture.service.List(fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals[0].Criteria[2].AllowedActions) != 0 {
		t.Fatalf("manual confirmation exposed before required work was ready: %+v", goals[0])
	}
}
