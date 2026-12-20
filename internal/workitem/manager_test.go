package workitem

import (
	"context"
	"errors"
	"testing"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

func setupWorkItemManager(t *testing.T, bus *eventbus.Bus) (*Manager, string) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	convRepo := storage.NewConversationRepo(db)
	conv := &storage.Conversation{Title: "work items"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	return NewManager(storage.NewWorkItemRepo(db, storage.TaskPolicy{Terminal: DecideTaskTerminal, Operation: DecideTaskOperation, Settlement: DecideTaskSettlement, Review: DecideTaskOperationReview}), bus), conv.ID
}

func TestWorkItemLifecycle(t *testing.T) {
	mgr, convID := setupWorkItemManager(t, nil)
	ctx := context.Background()
	const runID = "run-1"
	item, err := mgr.Create(ctx, convID, runID, CreateInput{Subject: "实现工作项", Description: "对齐 Agent 内部任务清单", ActiveForm: "正在实现工作项"})
	if err != nil {
		t.Fatal(err)
	}
	if item.Status != storage.WorkItemPending || item.RunID != runID || item.ConversationID != convID {
		t.Fatalf("unexpected initial item: %+v", item)
	}
	status := storage.WorkItemInProgress
	subject := "完成工作项"
	updated, err := mgr.Update(ctx, runID, item.ID, UpdateInput{Status: status, Subject: &subject})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != storage.WorkItemInProgress || updated.Subject != "完成工作项" {
		t.Fatalf("unexpected updated item: %+v", updated)
	}
	completed, err := mgr.Update(ctx, runID, item.ID, UpdateInput{Status: storage.WorkItemCompleted})
	if err != nil {
		t.Fatal(err)
	}
	if completed.Status != storage.WorkItemCompleted {
		t.Fatalf("completed status not persisted: %+v", completed)
	}
	got, err := mgr.Get(ctx, runID, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != "对齐 Agent 内部任务清单" || got.ActiveForm != "正在实现工作项" {
		t.Fatalf("unexpected persisted item: %+v", got)
	}
}

func TestWorkItemPublishesOnlyPersistedChangesForItsRun(t *testing.T) {
	ctx := context.Background()
	bus := eventbus.New(8)
	changes, unsubscribe := bus.Subscribe("chat:event")
	t.Cleanup(unsubscribe)
	mgr, conversationID := setupWorkItemManager(t, bus)
	const runID = "run-items"
	expectChange := func() {
		t.Helper()
		select {
		case value := <-changes:
			event, ok := value.(events.StreamEvent)
			if !ok || event.Type != events.EventWorkItemsChanged || event.ConversationID != conversationID || event.RunID != runID || event.Payload != nil || event.MessageID != "" || event.Seq != 0 || event.Timestamp <= 0 {
				t.Fatalf("unexpected work item notification: %+v", value)
			}
		default:
			t.Fatal("missing work item notification")
		}
	}
	expectNoChange := func() {
		t.Helper()
		select {
		case event := <-changes:
			t.Fatalf("unexpected notification for uncommitted change: %+v", event)
		default:
		}
	}

	item, err := mgr.Create(ctx, conversationID, runID, CreateInput{Subject: "结项检查"})
	if err != nil {
		t.Fatal(err)
	}
	expectChange()
	if stored, err := mgr.Get(ctx, runID, item.ID); err != nil || stored.Status != storage.WorkItemPending {
		t.Fatalf("create notification had no persisted item: %+v, %v", stored, err)
	}
	if _, err := mgr.Update(ctx, "another-run", item.ID, UpdateInput{Status: storage.WorkItemCompleted}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-run update error = %v", err)
	}
	if err := mgr.Delete(ctx, "another-run", item.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-run deletion error = %v", err)
	}
	if _, err := mgr.Create(ctx, "absent-conversation", runID, CreateInput{Subject: "无所属会话"}); err == nil {
		t.Fatal("create unexpectedly succeeded without an owning conversation")
	}
	expectNoChange()

	if _, err := mgr.Update(ctx, runID, item.ID, UpdateInput{Status: storage.WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
	expectChange()
	if stored, err := mgr.Get(ctx, runID, item.ID); err != nil || stored.Status != storage.WorkItemCompleted {
		t.Fatalf("update notification had no persisted result: %+v, %v", stored, err)
	}
	if err := mgr.Delete(ctx, runID, item.ID); err != nil {
		t.Fatal(err)
	}
	expectChange()
	if _, err := mgr.Get(ctx, runID, item.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("delete notification still has a persisted item: %v", err)
	}
	if err := mgr.Delete(ctx, runID, item.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("repeat deletion error = %v", err)
	}
	expectNoChange()
}

func TestWorkItemRunIsolationAndDelete(t *testing.T) {
	mgr, convID := setupWorkItemManager(t, nil)
	ctx := context.Background()
	const runID = "run-1"
	const otherRunID = "run-2"
	item, err := mgr.Create(ctx, convID, runID, CreateInput{Subject: "本轮任务"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Get(ctx, otherRunID, item.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-run get error = %v", err)
	}
	if _, err := mgr.Update(ctx, otherRunID, item.ID, UpdateInput{Status: storage.WorkItemCompleted}); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-run update error = %v", err)
	}
	items, err := mgr.List(ctx, otherRunID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("other run should have empty task list, got %+v", items)
	}
	if err := mgr.Delete(ctx, otherRunID, item.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("cross-run delete error = %v", err)
	}
	if err := mgr.Delete(ctx, runID, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Get(ctx, runID, item.ID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("get after delete error = %v", err)
	}
}

func TestWorkItemRejectsInvalidInput(t *testing.T) {
	mgr, convID := setupWorkItemManager(t, nil)
	ctx := context.Background()
	if _, err := mgr.Create(ctx, convID, "", CreateInput{Subject: "任务"}); err == nil {
		t.Fatal("expected empty run ID to be rejected")
	}
	if _, err := mgr.Create(ctx, convID, "run-1", CreateInput{Subject: " "}); !errors.Is(err, ErrEmptySubject) {
		t.Fatalf("empty subject error = %v", err)
	}
	item, err := mgr.Create(ctx, convID, "run-1", CreateInput{Subject: "任务"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Update(ctx, "run-1", item.ID, UpdateInput{Status: "unknown"}); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("invalid status error = %v", err)
	}
}

func TestWorkItemReopenKeepsIndependentUpdatesInOriginalRun(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	ctx := context.Background()
	const originalRun = "run-before-restart"
	createAndUpdate := func() string {
		db, err := storage.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		conv := &storage.Conversation{Title: "持久化清单"}
		if err := storage.NewConversationRepo(db).Create(ctx, conv); err != nil {
			t.Fatal(err)
		}
		mgr := NewManager(storage.NewWorkItemRepo(db, storage.TaskPolicy{Terminal: DecideTaskTerminal, Operation: DecideTaskOperation, Settlement: DecideTaskSettlement, Review: DecideTaskOperationReview}), nil)
		item, err := mgr.Create(ctx, conv.ID, originalRun, CreateInput{Subject: "本轮任务"})
		if err != nil {
			t.Fatal(err)
		}

		description := "验收通过"
		results := make(chan error, 2)
		start := make(chan struct{})
		for _, update := range []UpdateInput{{Status: storage.WorkItemCompleted}, {Description: &description}} {
			go func() {
				<-start
				_, err := mgr.Update(ctx, originalRun, item.ID, update)
				results <- err
			}()
		}
		close(start)
		for range 2 {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		return item.ID
	}
	id := createAndUpdate()

	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mgr := NewManager(storage.NewWorkItemRepo(db, storage.TaskPolicy{Terminal: DecideTaskTerminal, Operation: DecideTaskOperation, Settlement: DecideTaskSettlement, Review: DecideTaskOperationReview}), nil)
	item, err := mgr.Get(ctx, originalRun, id)
	if err != nil {
		t.Fatal(err)
	}
	if item.Description != "验收通过" || item.Status != storage.WorkItemCompleted {
		t.Fatalf("reopened item lost an update: %+v", item)
	}
	if _, err := mgr.Get(ctx, "run-after-restart", id); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("new Run must start with its own list, error = %v", err)
	}
}
