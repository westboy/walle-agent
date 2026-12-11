package services

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/agent"
	"walle-agent/internal/storage"
)

func TestGoalV2EndToEndEvidenceReview(t *testing.T) {
	ctx := context.Background()
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-e2e")
	runID := waitGoalRun(t, fixture, goal.ID)
	if err := fixture.service.Pause(fixture.conversation.ID, goal.ID); err != nil {
		t.Fatal(err)
	}
	waitGoalLoopStopped(t, fixture, goal.ID)
	results := storage.NewRunResultRepo(fixture.db)
	validation := &storage.RunValidation{RunID: runID, ItemID: "criterion-1", Action: "goal_evidence"}
	if err := results.StartValidation(ctx, validation); err != nil {
		t.Fatal(err)
	}
	if err := results.FinishValidation(ctx, validation.ID, storage.ValidationPassed, nil, "checkout suite passed"); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.NewStorageEvidenceCollector(fixture.db).Collect(ctx, goal.ID, goal.CriterionRevision, runID); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.db.SQL.ExecContext(ctx, `UPDATE goals SET status = ? WHERE id = ?`, storage.GoalAwaitingReview, goal.ID); err != nil {
		t.Fatal(err)
	}
	goals, err := fixture.service.List(fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 1 || len(goals[0].Criteria) != 1 || len(goals[0].Criteria[0].Evidence) != 1 || goals[0].Criteria[0].Evidence[0].Kind != "run_verification" {
		t.Fatalf("missing persisted validation evidence: %+v", goals)
	}
	current := fixture.loadGoal(goal.ID)
	if err := fixture.service.Confirm(fixture.conversation.ID, goal.ID, current.Revision); err != nil {
		t.Fatal(err)
	}
	completed := waitGoalStatus(t, fixture, goal.ID, storage.GoalCompleted)
	if completed.StopReason != "" {
		t.Fatalf("completed goal has stop reason: %s", completed.StopReason)
	}
}

func TestGoalV1RemainsReadableAlongsideV2(t *testing.T) {
	ctx := context.Background()
	fixture := newGoalServiceFixture(t)
	legacy := &storage.Goal{ConversationID: fixture.conversation.ID, Objective: "旧目标", Criterion: "旧标准", Status: storage.GoalPaused}
	if err := fixture.goalRepo.Create(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	goals, err := fixture.service.List(fixture.conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(goals) != 1 || goals[0].SchemaVersion != 1 || goals[0].Criterion != "旧标准" || len(goals[0].Criteria) != 1 || goals[0].Criteria[0].Text != "旧标准" {
		t.Fatalf("legacy goal projection = %+v", goals)
	}
}

func TestGoalDuplicateRequestCreatesOneRun(t *testing.T) {
	ctx := context.Background()
	fixture := newGoalServiceFixture(t)
	input := fixture.startInput(fixture.conversation.ID, "request-duplicate")
	first := fixture.start(input)
	second := fixture.start(input)
	if first.ID != second.ID {
		t.Fatalf("duplicate request ids = %s / %s", first.ID, second.ID)
	}
	runID := waitGoalRun(t, fixture, first.ID)
	var count int
	if err := fixture.db.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE goal_id = ?`, first.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 || runID == "" {
		t.Fatalf("duplicate request runs = %d, run id = %s", count, runID)
	}
}

func waitGoalRun(t *testing.T, fixture *goalServiceFixture, goalID string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var runID string
		err := fixture.db.SQL.QueryRowContext(context.Background(), `SELECT id FROM runs WHERE goal_id = ? ORDER BY created_at DESC LIMIT 1`, goalID).Scan(&runID)
		if err == nil && runID != "" {
			return runID
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goal %s did not create a run", goalID)
	return ""
}

func waitGoalStatus(t *testing.T, fixture *goalServiceFixture, goalID, status string) *storage.Goal {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		goal, err := fixture.goalRepo.Get(context.Background(), goalID)
		if err == nil && goal.Status == status {
			return goal
		}
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goal %s did not reach %s", goalID, status)
	return nil
}
