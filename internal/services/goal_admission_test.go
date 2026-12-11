package services

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func waitGoalLoopStopped(t *testing.T, fixture *goalServiceFixture, goalID string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for fixture.service.goalEngine.HasActiveRun(goalID) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if fixture.service.goalEngine.HasActiveRun(goalID) {
		t.Fatal("goal loop did not stop")
	}
}

func TestGoalResumeRejectsChangedWorkspaceBeforeModelCall(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-workspace")
	if err := fixture.service.Pause(fixture.conversation.ID, goal.ID); err != nil {
		t.Fatal(err)
	}
	waitGoalLoopStopped(t, fixture, goal.ID)
	missing := filepath.Join(fixture.workspace, "missing")
	if _, err := fixture.db.SQL.ExecContext(context.Background(), `UPDATE conversations SET workspace_path = ? WHERE id = ?`, missing, fixture.conversation.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore := fixture.model.callCount()
	if err := fixture.service.Resume(fixture.conversation.ID, goal.ID); err == nil {
		t.Fatal("resume with invalid workspace should fail")
	}
	if got := fixture.model.callCount(); got != callsBefore {
		t.Fatalf("invalid workspace allowed %d model calls", got-callsBefore)
	}
	got := fixture.loadGoal(goal.ID)
	if got.Status != storage.GoalBlocked || got.StopReason != "workspace_changed" {
		t.Fatalf("goal admission state = %s / %s", got.Status, got.StopReason)
	}
}

func TestGoalResumeRejectsChangedEndpointBeforeModelCall(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-endpoint")
	if err := fixture.service.Pause(fixture.conversation.ID, goal.ID); err != nil {
		t.Fatal(err)
	}
	waitGoalLoopStopped(t, fixture, goal.ID)
	if _, err := fixture.db.SQL.ExecContext(context.Background(), `UPDATE providers SET base_url = ? WHERE id = ?`, "http://changed.invalid/v1", "p"); err != nil {
		t.Fatal(err)
	}
	callsBefore := fixture.model.callCount()
	if err := fixture.service.Resume(fixture.conversation.ID, goal.ID); err == nil {
		t.Fatal("resume with changed endpoint should fail")
	}
	if got := fixture.model.callCount(); got != callsBefore {
		t.Fatalf("changed endpoint allowed %d model calls", got-callsBefore)
	}
	got := fixture.loadGoal(goal.ID)
	if got.Status != storage.GoalBlocked || got.StopReason != "model_unavailable" {
		t.Fatalf("goal admission state = %s / %s", got.Status, got.StopReason)
	}
}

func TestGoalResumeRejectsUnknownEffectBeforeModelCall(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-unknown-effect")
	if err := fixture.service.Pause(fixture.conversation.ID, goal.ID); err != nil {
		t.Fatal(err)
	}
	waitGoalLoopStopped(t, fixture, goal.ID)
	progress, err := json.Marshal(map[string]any{"unknownEffect": true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.db.SQL.ExecContext(context.Background(), `UPDATE goals SET progress_json = ? WHERE id = ?`, string(progress), goal.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore := fixture.model.callCount()
	if err := fixture.service.Resume(fixture.conversation.ID, goal.ID); err == nil {
		t.Fatal("resume with unknown effect should fail")
	}
	if got := fixture.model.callCount(); got != callsBefore {
		t.Fatalf("unknown effect allowed %d model calls", got-callsBefore)
	}
	got := fixture.loadGoal(goal.ID)
	if got.Status != storage.GoalBlocked || got.StopReason != "unknown_effect" {
		t.Fatalf("goal admission state = %s / %s", got.Status, got.StopReason)
	}
}

func TestGoalResumeRejectsMissingPresetBeforeModelCall(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-preset")
	if err := fixture.service.Pause(fixture.conversation.ID, goal.ID); err != nil {
		t.Fatal(err)
	}
	waitGoalLoopStopped(t, fixture, goal.ID)
	if _, err := fixture.db.SQL.ExecContext(context.Background(), `UPDATE conversations SET preset_id = ? WHERE id = ?`, "missing-preset", fixture.conversation.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore := fixture.model.callCount()
	if err := fixture.service.Resume(fixture.conversation.ID, goal.ID); err == nil {
		t.Fatal("resume with missing preset should fail")
	}
	if got := fixture.model.callCount(); got != callsBefore {
		t.Fatalf("missing preset allowed %d model calls", got-callsBefore)
	}
	got := fixture.loadGoal(goal.ID)
	if got.Status != storage.GoalBlocked || got.StopReason != "model_unavailable" {
		t.Fatalf("goal admission state = %s / %s", got.Status, got.StopReason)
	}
}

func TestGoalResumeRejectsChangedToolIdentityBeforeModelCall(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-tool-change")
	if err := fixture.service.Pause(fixture.conversation.ID, goal.ID); err != nil {
		t.Fatal(err)
	}
	waitGoalLoopStopped(t, fixture, goal.ID)
	entries, err := fixture.toolReg.SnapshotWhitelist([]string{"file_read"})
	if err != nil || len(entries) != 1 {
		t.Fatalf("tool snapshot = %+v, %v", entries, err)
	}
	entry := entries[0]
	entry.Identity = "changed:file_read"
	entry.Version = "v2"
	if err := fixture.toolReg.Register(entry); err != nil {
		t.Fatal(err)
	}
	callsBefore := fixture.model.callCount()
	if err := fixture.service.Resume(fixture.conversation.ID, goal.ID); err == nil {
		t.Fatal("resume with changed tool identity should fail")
	}
	if got := fixture.model.callCount(); got != callsBefore {
		t.Fatalf("changed tool identity allowed %d model calls", got-callsBefore)
	}
	got := fixture.loadGoal(goal.ID)
	if got.Status != storage.GoalBlocked || got.StopReason != "permission_changed" {
		t.Fatalf("goal admission state = %s / %s", got.Status, got.StopReason)
	}
}

func TestGoalResumeRejectsClosedProjectBeforeModelCall(t *testing.T) {
	fixture := newGoalServiceFixture(t)
	goal := fixture.createGoal(fixture.conversation.ID, "request-project-closed")
	if err := fixture.service.Pause(fixture.conversation.ID, goal.ID); err != nil {
		t.Fatal(err)
	}
	waitGoalLoopStopped(t, fixture, goal.ID)
	if _, err := fixture.db.SQL.ExecContext(context.Background(), `INSERT INTO projects (id, name, path, path_key, closed, created_at, updated_at)
		VALUES (?, ?, ?, ?, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, "project-1", "closed-project", fixture.workspace, "closed-project-key"); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.db.SQL.ExecContext(context.Background(), `UPDATE conversations SET project_id = ? WHERE id = ?`, "project-1", fixture.conversation.ID); err != nil {
		t.Fatal(err)
	}
	callsBefore := fixture.model.callCount()
	if err := fixture.service.Resume(fixture.conversation.ID, goal.ID); err == nil {
		t.Fatal("resume with closed project should fail")
	}
	if got := fixture.model.callCount(); got != callsBefore {
		t.Fatalf("closed project allowed %d model calls", got-callsBefore)
	}
	got := fixture.loadGoal(goal.ID)
	if got.Status != storage.GoalBlocked || got.StopReason != "workspace_changed" {
		t.Fatalf("goal admission state = %s / %s", got.Status, got.StopReason)
	}
}
