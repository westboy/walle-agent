package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestConversationRepoCreateOrReuseEmpty(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewConversationRepo(db)

	first, err := repo.CreateOrReuseEmpty(ctx, &Conversation{Title: "新对话", ModelID: "p::m", PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	reused, err := repo.CreateOrReuseEmpty(ctx, &Conversation{Title: "新对话", ModelID: "p::n", PresetID: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if reused.ID != first.ID {
		t.Fatalf("second create = %s, want reuse of %s", reused.ID, first.ID)
	}
	if reused.ModelID != "p::n" || reused.PresetID != "chat" {
		t.Fatalf("reused conversation = %+v, want refreshed model and preset", reused)
	}
	stored, err := repo.Get(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ModelID != "p::n" || stored.PresetID != "chat" || stored.WorkspaceMode != WorkspaceUnbound || stored.ProjectID != "" {
		t.Fatalf("stored conversation = %+v, want refreshed model and preset", stored)
	}

	if err := NewMessageRepo(db).Create(ctx, &Message{ConversationID: first.ID, Role: RoleUser, Status: StatusDone}); err != nil {
		t.Fatal(err)
	}
	fresh, err := repo.CreateOrReuseEmpty(ctx, &Conversation{Title: "新对话", ModelID: "p::n", PresetID: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == first.ID {
		t.Fatal("conversation with messages was reused")
	}
}

func TestConversationRepoCreateOrReuseEmptyPicksLatestEmpty(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewConversationRepo(db)
	base := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	createConversationPageFixture(t, db, repo, "empty-older", "新对话", "", false, false, base)
	createConversationPageFixture(t, db, repo, "empty-newer", "新对话", "", false, false, base.Add(time.Minute))
	createConversationPageFixture(t, db, repo, "empty-archived", "新对话", "", false, true, base.Add(2*time.Minute))

	reused, err := repo.CreateOrReuseEmpty(ctx, &Conversation{Title: "新对话", ModelID: "p::m", PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	if reused.ID != "empty-newer" {
		t.Fatalf("reused = %s, want latest empty conversation empty-newer", reused.ID)
	}
}

func TestConversationRepoCreateOrReuseEmptySkipsGoalsAndProjectConversations(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewConversationRepo(db)
	projects := NewProjectRepo(db)

	goalConv, err := repo.CreateOrReuseEmpty(ctx, &Conversation{Title: "新对话", ModelID: "p::m", PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	if err := NewGoalRepo(db).Create(ctx, &Goal{ConversationID: goalConv.ID, Objective: "目标", Status: GoalActive}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	project, err := projects.Open(ctx, dir, filepath.ToSlash(dir), "项目", "identity")
	if err != nil {
		t.Fatal(err)
	}
	projectConv, err := projects.CreateConversationForProject(ctx, project.ID, &Conversation{Title: "新对话", ModelID: "p::m", PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}

	dialogue, err := repo.CreateOrReuseEmpty(ctx, &Conversation{Title: "新对话", ModelID: "p::m", PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	if dialogue.ID == goalConv.ID || dialogue.ID == projectConv.ID || dialogue.ProjectID != "" {
		t.Fatalf("dialogues scope reused another scope: %+v", dialogue)
	}
}

func TestProjectRepoCreateConversationForProjectReusesEmpty(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	projects := NewProjectRepo(db)
	conversations := NewConversationRepo(db)
	dir := t.TempDir()
	project, err := projects.Open(ctx, dir, filepath.ToSlash(dir), "项目", "identity")
	if err != nil {
		t.Fatal(err)
	}

	first, err := projects.CreateConversationForProject(ctx, project.ID, &Conversation{Title: "新对话", ModelID: "p::m", PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	reused, err := projects.CreateConversationForProject(ctx, project.ID, &Conversation{Title: "新对话", ModelID: "p::n", PresetID: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	if reused.ID != first.ID {
		t.Fatalf("project conversation = %s, want reuse of %s", reused.ID, first.ID)
	}
	if reused.ProjectID != project.ID || reused.WorkspaceMode != WorkspaceBound || reused.WorkspacePath != dir {
		t.Fatalf("reused project conversation = %+v", reused)
	}
	if reused.ModelID != "p::n" || reused.PresetID != "chat" {
		t.Fatalf("reused model/preset = %q/%q", reused.ModelID, reused.PresetID)
	}

	if err := NewMessageRepo(db).Create(ctx, &Message{ConversationID: first.ID, Role: RoleUser, Status: StatusDone}); err != nil {
		t.Fatal(err)
	}
	fresh, err := projects.CreateConversationForProject(ctx, project.ID, &Conversation{Title: "新对话", ModelID: "p::m", PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == first.ID {
		t.Fatal("project conversation with messages was reused")
	}

	dialogue, err := conversations.CreateOrReuseEmpty(ctx, &Conversation{Title: "新对话", ModelID: "p::m", PresetID: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	if dialogue.ProjectID != "" || dialogue.ID == fresh.ID {
		t.Fatalf("dialogues scope reused project conversation: %+v", dialogue)
	}
}
