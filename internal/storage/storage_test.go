package storage

import (
	"context"
	"testing"
)

func newTestDB(t *testing.T) *DB {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := Open()
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestConversationRepo(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewConversationRepo(db)

	c := &Conversation{Title: "测试会话"}
	if err := repo.Create(ctx, c); err != nil {
		t.Fatalf("create: %v", err)
	}
	if c.ID == "" {
		t.Fatal("expected generated ID")
	}

	got, err := repo.Get(ctx, c.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Title != "测试会话" || got.Pinned {
		t.Fatalf("unexpected conversation: %+v", got)
	}

	if err := repo.Rename(ctx, c.ID, "改名了"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := repo.SetPinned(ctx, c.ID, true); err != nil {
		t.Fatalf("pin: %v", err)
	}

	list, err := repo.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v len=%d", err, len(list))
	}
	if list[0].Title != "改名了" || !list[0].Pinned {
		t.Fatalf("unexpected list item: %+v", list[0])
	}

	if err := repo.Delete(ctx, c.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := repo.Get(ctx, c.ID); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}

func TestMessageRepoCascadeAndInterrupt(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	convRepo := NewConversationRepo(db)
	msgRepo := NewMessageRepo(db)

	conv := &Conversation{Title: "消息测试"}
	if err := convRepo.Create(ctx, conv); err != nil {
		t.Fatalf("create conv: %v", err)
	}

	user := &Message{ConversationID: conv.ID, Role: RoleUser, Status: StatusDone}
	if err := msgRepo.Create(ctx, user); err != nil {
		t.Fatalf("create user msg: %v", err)
	}
	if err := msgRepo.AppendPart(ctx, &MessagePart{MessageID: user.ID, Type: PartText, Content: "你好"}); err != nil {
		t.Fatalf("append part 1: %v", err)
	}
	if err := msgRepo.AppendPart(ctx, &MessagePart{MessageID: user.ID, Type: PartText, Content: "第二段"}); err != nil {
		t.Fatalf("append part 2: %v", err)
	}

	// 模拟崩溃：一条 streaming 消息遗留
	assistant := &Message{ConversationID: conv.ID, Role: RoleAssistant, Status: StatusStreaming, RunID: "run-1"}
	if err := msgRepo.Create(ctx, assistant); err != nil {
		t.Fatalf("create assistant msg: %v", err)
	}

	all, err := msgRepo.ListByConversation(ctx, conv.ID)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(all))
	}
	if len(all[0].Parts) != 2 || all[0].Parts[0].Seq != 1 || all[0].Parts[1].Seq != 2 {
		t.Fatalf("unexpected parts: %+v", all[0].Parts)
	}

	n, err := msgRepo.MarkStreamingInterrupted(ctx)
	if err != nil {
		t.Fatalf("mark interrupted: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected 1 interrupted message, got %d", n)
	}
	if err := msgRepo.UpdateStatus(ctx, assistant.ID, StatusDone); err != nil {
		t.Fatalf("update status: %v", err)
	}

	// 级联删除：删会话后消息应清空
	if err := convRepo.Delete(ctx, conv.ID); err != nil {
		t.Fatalf("delete conv: %v", err)
	}
	all, err = msgRepo.ListByConversation(ctx, conv.ID)
	if err != nil {
		t.Fatalf("list after delete: %v", err)
	}
	if len(all) != 0 {
		t.Fatalf("expected cascade delete, got %d messages", len(all))
	}
}

func TestProviderRepo(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewProviderRepo(db)

	p := &Provider{Name: "DeepSeek", BaseURL: "https://api.deepseek.com", Enabled: true}
	if err := repo.Create(ctx, p); err != nil {
		t.Fatalf("create: %v", err)
	}
	if p.Type != "openai-compatible" {
		t.Fatalf("expected default type, got %s", p.Type)
	}

	list, err := repo.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v len=%d", err, len(list))
	}
	if err := repo.Delete(ctx, p.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := repo.Get(ctx, p.ID); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
