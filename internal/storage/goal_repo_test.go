package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"
	"time"
)

func TestGoalV2SchemaPreservesLegacyGoals(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversation := &Conversation{Title: "legacy-conversation"}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	legacy := &Goal{ConversationID: conversation.ID, Objective: "旧目标", Criterion: "旧标准", Status: GoalPaused, SchemaVersion: 1}
	if err := NewGoalRepo(db).Create(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	got, err := NewGoalRepo(db).Get(ctx, legacy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != 1 || got.CriterionRevision != 1 || got.ExecutionRevision != 1 || got.Criterion != "旧标准" {
		t.Fatalf("legacy goal changed semantics: %+v", got)
	}
	if got.StopReason != "" || got.Revision != 0 || got.RequestID != "" || got.ActiveDurationMs != 0 || got.ActiveStartedAt != nil || got.ActiveHeartbeatAt != nil {
		t.Fatalf("legacy goal gained v2 runtime state: %+v", got)
	}
}

func TestGoalV2RejectsSecondUnfinishedGoal(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversation := &Conversation{Title: "v2-conversation"}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	repo := NewGoalRepo(db)
	first := &Goal{ConversationID: conversation.ID, Objective: "first", Status: GoalActive, RequestID: "request-a"}
	if err := repo.CreateV2(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := &Goal{ConversationID: conversation.ID, Objective: "second", Status: GoalPaused, RequestID: "request-b"}
	if err := repo.CreateV2(ctx, second); err == nil {
		t.Fatal("expected second unfinished v2 goal to be rejected")
	}
	legacy := &Goal{ConversationID: conversation.ID, Objective: "legacy", Status: GoalActive}
	if err := repo.Create(ctx, legacy); err != nil {
		t.Fatalf("v1 goal must not conflict with v2 unique index: %v", err)
	}
}

func TestGoalGetOwnedScopesConversation(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversations := NewConversationRepo(db)
	owner := &Conversation{Title: "owner"}
	other := &Conversation{Title: "other"}
	if err := conversations.Create(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if err := conversations.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	goal := &Goal{ConversationID: owner.ID, Objective: "owned", Status: GoalActive, RequestID: "request-owned"}
	if err := NewGoalRepo(db).CreateV2(ctx, goal); err != nil {
		t.Fatal(err)
	}
	if _, err := NewGoalRepo(db).GetOwned(ctx, other.ID, goal.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross conversation GetOwned error = %v", err)
	}
	got, err := NewGoalRepo(db).GetOwned(ctx, owner.ID, goal.ID)
	if err != nil || got.ID != goal.ID {
		t.Fatalf("owned GetOwned = %+v, %v", got, err)
	}
}

func TestGoalV2RecoverInterruptedUsesHeartbeat(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversation := &Conversation{Title: "recover-v2"}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	heartbeat := started.Add(5 * time.Minute)
	goal := &Goal{
		ConversationID: conversation.ID, Objective: "恢复 v2", Status: GoalActive, RequestID: "request-recover",
		ActiveStartedAt: &started, ActiveHeartbeatAt: &heartbeat, ActiveDurationMs: int64(time.Minute / time.Millisecond),
	}
	if err := NewGoalRepo(db).CreateV2WithCriteria(ctx, goal, GoalCriterionSet{Revision: 1, Source: "agent", Items: []GoalCriterionItem{{ID: "criterion-1", Text: "done"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewGoalRepo(db).RecoverInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := NewGoalRepo(db).Get(ctx, goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != GoalPaused || got.StopReason != "process_interrupted" || got.ActiveStartedAt != nil || got.ActiveDurationMs != int64((6*time.Minute)/time.Millisecond) || got.Revision != 1 {
		t.Fatalf("recovered v2 goal = %+v", got)
	}
}

func TestGoalV1RecoverInterruptedKeepsLegacySemantics(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	conversation := &Conversation{Title: "recover-v1"}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	goal := &Goal{ConversationID: conversation.ID, Objective: "恢复 v1", Status: GoalActive}
	if err := NewGoalRepo(db).Create(ctx, goal); err != nil {
		t.Fatal(err)
	}
	if _, err := NewGoalRepo(db).RecoverInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := NewGoalRepo(db).Get(ctx, goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != GoalPaused || got.StopReason != "" || got.ActiveDurationMs != 0 || got.Revision != 0 {
		t.Fatalf("recovered v1 goal = %+v", got)
	}
}

func TestGoalV2MigrationBackfillsLegacyGoal(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(entry), "%d_", &version); err != nil {
			t.Fatal(err)
		}
		if version >= 25 {
			break
		}
		script, err := migrationsFS.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(string(script)); err != nil {
			t.Fatalf("apply legacy migration %s: %v", entry, err)
		}
		if _, err := legacy.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}
	old := &DB{SQL: legacy}
	conversation := &Conversation{Title: "upgrade-conversation"}
	if err := NewConversationRepo(old).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := legacy.Exec(`INSERT INTO goals
		(id, conversation_id, objective, criterion, budget_json, execution_json, status, progress_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"legacy-goal", conversation.ID, "旧目标", "旧标准", "{}", "{}", GoalPaused, "{}", now, now); err != nil {
		t.Fatal(err)
	}
	script, err := migrationsFS.ReadFile("migrations/0025_goal_evidence.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(string(script)); err != nil {
		t.Fatalf("apply goal v2 migration: %v", err)
	}
	if _, err := legacy.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (25, CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	got, err := NewGoalRepo(old).Get(ctx, "legacy-goal")
	if err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != 1 || got.CriterionRevision != 1 || got.Criterion != "旧标准" {
		t.Fatalf("upgraded legacy goal = %+v", got)
	}
	items, err := NewGoalEvidenceRepo(old).ListCriteria(ctx, got.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ID != "legacy-criterion" || items[0].Text != "旧标准" {
		t.Fatalf("legacy criteria backfill = %+v", items)
	}
}
