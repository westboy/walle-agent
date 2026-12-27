package services

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"walle-agent/internal/storage"
	"walle-agent/internal/workspace"
)

func TestChatServiceConversationPageIsLightweightAndBounded(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	missingRoot := filepath.Join(t.TempDir(), "missing")
	for i := 0; i < 12; i++ {
		conversation := &storage.Conversation{
			ID:            fmt.Sprintf("c-%02d", i),
			Title:         fmt.Sprintf("对话 %02d", i),
			ModelID:       "p::m",
			WorkspaceMode: storage.WorkspaceBound,
			WorkspacePath: missingRoot,
		}
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}
	resolver := workspace.NewResolver(conversations, missingRoot)
	service := NewChatService(nil, conversations, nil, resolver)

	page, err := service.ListConversationPage(ConversationPageRequest{Scope: storage.ConversationPageDialogues})
	if err != nil {
		t.Fatalf("list page should not resolve missing workspaces: %v", err)
	}
	if len(page.Items) != storage.DefaultConversationPageLimit || !page.HasMore || page.NextCursor == "" {
		t.Fatalf("default page = %+v", page)
	}
	for _, item := range page.Items {
		if item.WorkspaceMode != storage.WorkspaceBound || item.WorkspacePath != missingRoot {
			t.Fatalf("summary lost workspace metadata: %+v", item)
		}
	}

	detail, err := service.GetConversation("c-00")
	if err != nil {
		t.Fatal(err)
	}
	if detail.WorkspaceError == "" {
		t.Fatal("full conversation detail should report the invalid workspace")
	}

	summaries, err := service.ListConversationSummaries()
	if err != nil {
		t.Fatalf("list summaries should not resolve missing workspaces: %v", err)
	}
	if len(summaries) != 12 {
		t.Fatalf("summary count = %d, want 12", len(summaries))
	}

	if _, err := service.ListConversationPage(ConversationPageRequest{Scope: storage.ConversationPageDialogues, Limit: storage.MaxConversationPageLimit + 1}); err == nil {
		t.Fatal("expected oversized page limit to fail")
	}
}

func TestChatServiceConversationSummaryIncludesLatestTaskBadge(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	ctx := context.Background()
	if err := conversations.Create(ctx, &storage.Conversation{ID: "c-task", Title: "任务", ModelID: "p::m"}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if _, err := db.SQL.Exec(`INSERT INTO conversation_tasks
		(id, conversation_id, original_message_id, original_run_id, title, objective, source, source_id, state, revision, created_at, updated_at)
		VALUES ('task-1', 'c-task', 'message-1', 'run-1', '任务', '任务', 'chat', 'task-1', 'completed', 4, ?, ?)`, now, now); err != nil {
		t.Fatal(err)
	}
	service := NewChatService(nil, conversations, nil, workspace.NewResolver(conversations, t.TempDir()))
	page, err := service.ListConversationPage(ConversationPageRequest{Scope: storage.ConversationPageDialogues})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("page items = %+v", page.Items)
	}
	got := page.Items[0]
	if got.LatestTaskID != "task-1" || got.LatestTaskStatus != "completed" || got.LatestTaskRevision != 4 {
		t.Fatalf("summary task badge = %+v", got)
	}
}
