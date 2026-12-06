package artifact

import (
	"context"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

// newTestManager 搭建临时 DB + 总线 + 产物管理器。
func newTestManager(t *testing.T) (*Manager, *storage.ArtifactRepo, *storage.ConversationRepo, *eventbus.Bus, *storage.DB) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	bus := eventbus.New(64)
	return NewManager(storage.NewArtifactRepo(db), bus), storage.NewArtifactRepo(db), storage.NewConversationRepo(db), bus, db
}

// TestManagerVersioning 覆盖版本递增与事件负载契约：
// 创建发 artifact_created{v1}，更新发 artifact_updated{version+1}。
func TestManagerVersioning(t *testing.T) {
	ctx := context.Background()
	mgr, _, convRepo, bus, db := newTestManager(t)
	conv := &storage.Conversation{Title: "t"}
	if err := convRepo.Create(ctx, conv); err != nil {
		t.Fatalf("create conv: %v", err)
	}
	if _, err := storage.NewRunRepo(db).Prepare(ctx, storage.PrepareRunInput{RunID: "run-1", ConversationID: conv.ID, Content: "产物测试"}); err != nil {
		t.Fatalf("create run: %v", err)
	}

	eventCh, unsub := bus.Subscribe("chat:event")
	defer unsub()

	a, err := mgr.Create(ctx, conv.ID, "run-1", TypeMarkdown, "周报", "# v1 内容")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if a.CurrentVersion != 1 {
		t.Fatalf("version = %d, want 1", a.CurrentVersion)
	}
	ev := nextEvent(t, eventCh)
	if ev.Type != events.EventArtifactCreated {
		t.Fatalf("event type = %s, want artifact_created", ev.Type)
	}
	created, ok := ev.Payload.(ArtifactCreatedPayload)
	if !ok || created.ArtifactID != a.ID || created.Type != TypeMarkdown || created.Title != "周报" {
		t.Fatalf("unexpected created payload: %+v", ev.Payload)
	}

	updated, err := mgr.Update(ctx, a.ID, "# v2 内容")
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.CurrentVersion != 2 {
		t.Fatalf("version = %d, want 2", updated.CurrentVersion)
	}
	ev = nextEvent(t, eventCh)
	if ev.Type != events.EventArtifactUpdated {
		t.Fatalf("event type = %s, want artifact_updated", ev.Type)
	}
	upPayload, ok := ev.Payload.(ArtifactUpdatedPayload)
	if !ok || upPayload.ArtifactID != a.ID || upPayload.Version != 2 {
		t.Fatalf("unexpected updated payload: %+v", ev.Payload)
	}

	// 详情含全部版本（内容按版本可追溯）
	detail, versions, err := mgr.Detail(ctx, a.ID)
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if detail.ID != a.ID || len(versions) != 2 {
		t.Fatalf("unexpected detail: %+v versions=%d", detail, len(versions))
	}
	if versions[1].Content != "# v2 内容" {
		t.Fatalf("latest version content = %q", versions[1].Content)
	}
}

// TestManagerValidation 覆盖输入校验与标题派生：
// 空内容/非法类型拒绝；标题缺省取内容首行前 30 字。
func TestManagerValidation(t *testing.T) {
	ctx := context.Background()
	mgr, _, convRepo, _, _ := newTestManager(t)
	conv := &storage.Conversation{Title: "t"}
	if err := convRepo.Create(ctx, conv); err != nil {
		t.Fatalf("create conv: %v", err)
	}

	if _, err := mgr.Create(ctx, conv.ID, "", TypeMarkdown, "x", "   "); err != ErrEmptyContent {
		t.Fatalf("expected ErrEmptyContent, got %v", err)
	}
	if _, err := mgr.Create(ctx, conv.ID, "", "text", "x", "内容"); err != ErrInvalidType {
		t.Fatalf("expected ErrInvalidType, got %v", err)
	}
	if _, err := mgr.Update(ctx, "no-such", "内容"); err != storage.ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	long := "这是一个很长的首行标题用来验证截断行为abcdefghijklmnopqrstuvwxyz"
	a, err := mgr.Create(ctx, conv.ID, "", TypeHTML, "", long)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	runes := []rune(a.Title)
	if len(runes) != 31 || runes[30] != '…' {
		t.Fatalf("title not truncated to 30+…: %q (len %d)", a.Title, len(runes))
	}
}

// nextEvent 等待下一条 chat:event（超时即失败）。
func nextEvent(t *testing.T, ch <-chan any) events.StreamEvent {
	t.Helper()
	select {
	case v := <-ch:
		return v.(events.StreamEvent)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for event")
		return events.StreamEvent{}
	}
}
