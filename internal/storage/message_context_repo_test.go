package storage

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestConversationContextPagesUseCanonicalVisibleMessages(t *testing.T) {
	db := newTestDB(t)
	convRepo, repo := NewConversationRepo(db), NewMessageRepo(db)
	ctx := t.Context()
	for _, id := range []string{"visible", "other"} {
		if err := convRepo.Create(ctx, &Conversation{ID: id, Title: id}); err != nil {
			t.Fatal(err)
		}
	}
	for _, message := range []Message{
		{ID: "question", ConversationID: "visible", Role: RoleUser, Status: StatusDone, CreatedAt: time.Unix(100, 0)},
		{ID: "answer", ConversationID: "visible", Role: RoleAssistant, Status: StatusDone, CreatedAt: time.Unix(200, 0)},
		{ID: "unrelated", ConversationID: "other", Role: RoleAssistant, Status: StatusDone, CreatedAt: time.Unix(300, 0)},
	} {
		if err := repo.Create(ctx, &message); err != nil {
			t.Fatal(err)
		}
	}
	for _, part := range []MessagePart{
		{ID: "first", MessageID: "answer", Type: PartText, Content: "开头"},
		{ID: "thought", MessageID: "answer", Type: PartThinking, Content: "private reasoning"},
		{ID: "ending", MessageID: "answer", Type: PartText, Content: strings.Repeat("尾", 480)},
	} {
		if err := repo.AppendPart(ctx, &part); err != nil {
			t.Fatal(err)
		}
	}
	page, err := repo.ListConversationContextEntries(ctx, "visible", "", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Total != 2 || page.Users != 1 || page.Assistants != 1 || page.Tools != 0 || page.Items[0].MessageID != "answer" || page.Items[0].Text != "开头"+strings.Repeat("尾", 298) {
		t.Fatalf("unexpected first page: %+v", page)
	}
	last, err := repo.ListConversationContextEntries(ctx, "visible", "", 1, 1)
	if err != nil || len(last.Items) != 1 || last.Items[0].MessageID != "question" {
		t.Fatalf("unexpected second page: %+v, %v", last, err)
	}
	tools, err := repo.ListConversationContextEntries(ctx, "visible", "tool", 0, 10)
	if err != nil || tools.Total != 0 || len(tools.Items) != 0 || tools.Assistants != 1 {
		t.Fatalf("unexpected tool filter: %+v, %v", tools, err)
	}
	if _, err := repo.ListConversationContextEntries(ctx, "missing", "", 0, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unexpected missing session error: %v", err)
	}
}
