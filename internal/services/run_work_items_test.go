package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func TestGetRunWorkItemsUsesSourceAndKeepsHistory(t *testing.T) {
	ctx := context.Background()
	service, convRepo := setupRunWorkItemService(t)
	source := createWorkItemConversation(t, convRepo)
	other := createWorkItemConversation(t, convRepo)
	prepared, err := service.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: source.ID, Content: "准备任务", ModelRef: "p::m", PresetID: "standard",
	})
	if err != nil {
		t.Fatal(err)
	}
	runID := prepared.Run.ID
	empty, err := service.GetRunWorkItems(source.ID, runID)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty work items = %#v, %v", empty, err)
	}

	createdAt := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	for _, item := range []*storage.WorkItem{
		{ID: "item-b", ConversationID: source.ID, RunID: runID, Subject: "测试", CreatedAt: createdAt},
		{ID: "item-a", ConversationID: source.ID, RunID: runID, Subject: "修改", Description: "工作内容", CreatedAt: createdAt},
		{ID: "other-source", ConversationID: other.ID, RunID: runID, Subject: "其他来源"},
		{ID: "other-run", ConversationID: source.ID, RunID: "another-run", Subject: "另一轮任务"},
	} {
		if err := service.workItemRepo.Create(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.GetRunWorkItems(other.ID, runID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("unrelated conversation read error = %v", err)
	}
	activeForm := "正在修改"
	if _, err := service.workItemRepo.Update(ctx, runID, "item-a", storage.WorkItemChanges{
		Status: storage.WorkItemInProgress, ActiveForm: &activeForm,
	}); err != nil {
		t.Fatal(err)
	}
	items, err := service.GetRunWorkItems(source.ID, runID)
	if err != nil || len(items) != 2 || items[0].ID != "item-a" || items[1].ID != "item-b" {
		t.Fatalf("ordered, scoped work items = %#v, %v", items, err)
	}
	if item := items[0]; item.Status != storage.WorkItemInProgress || item.ActiveForm != activeForm ||
		item.Description != "工作内容" || item.CreatedAt != createdAt.Format(time.RFC3339Nano) {
		t.Fatalf("updated work item = %+v", item)
	}
	if _, err := service.workItemRepo.Update(ctx, runID, "item-a", storage.WorkItemChanges{Status: storage.WorkItemCompleted}); err != nil {
		t.Fatal(err)
	}
	if err := service.workItemRepo.Delete(ctx, runID, "item-b"); err != nil {
		t.Fatal(err)
	}
	if err := service.runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: runID, ConversationID: source.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: storage.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	items, err = service.GetRunWorkItems(source.ID, runID)
	if err != nil || len(items) != 1 || items[0].Status != storage.WorkItemCompleted {
		t.Fatalf("completed run work items = %#v, %v", items, err)
	}
	if err := service.messageRepo.Create(ctx, &storage.Message{
		ConversationID: other.ID, Role: storage.RoleAssistant, Status: storage.StatusDone, RunID: runID,
	}); err != nil {
		t.Fatal(err)
	}
	items, err = service.GetRunWorkItems(other.ID, runID)
	if err != nil || len(items) != 1 || items[0].ID != "item-a" {
		t.Fatalf("explicit source reference work items = %#v, %v", items, err)
	}
}

func TestGetRunWorkItemsReadsLegacyAssistantRunOnly(t *testing.T) {
	ctx := context.Background()
	service, convRepo := setupRunWorkItemService(t)
	source := createWorkItemConversation(t, convRepo)
	other := createWorkItemConversation(t, convRepo)
	const runID = "legacy-work-items"
	for _, message := range []*storage.Message{
		{ConversationID: source.ID, Role: storage.RoleAssistant, Status: storage.StatusDone, RunID: runID},
		{ConversationID: other.ID, Role: storage.RoleUser, Status: storage.StatusDone, RunID: runID},
	} {
		if err := service.messageRepo.Create(ctx, message); err != nil {
			t.Fatal(err)
		}
	}
	item := &storage.WorkItem{ConversationID: source.ID, RunID: runID, Subject: "历史任务", Status: storage.WorkItemCompleted}
	if err := service.workItemRepo.Create(ctx, item); err != nil {
		t.Fatal(err)
	}
	items, err := service.GetRunWorkItems(source.ID, runID)
	if err != nil || len(items) != 1 || items[0].ID != item.ID {
		t.Fatalf("legacy work items = %#v, %v", items, err)
	}
	if _, err := service.GetRunWorkItems(other.ID, runID); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("unrelated legacy reference error = %v", err)
	}
	if _, err := service.GetRunWorkItems(source.ID, "missing-run"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("missing legacy run error = %v", err)
	}
}

func setupRunWorkItemService(t *testing.T) (*RunResultService, *storage.ConversationRepo) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return NewRunResultService(
		storage.NewRunRepo(db, testTaskPolicy()), storage.NewRunResultRepo(db), storage.NewArtifactRepo(db),
		storage.NewMessageRepo(db), storage.NewTrajectoryRepo(db), storage.NewPlanRepo(db, testTaskPolicy()), storage.NewWorkItemRepo(db, testTaskPolicy()),
	), storage.NewConversationRepo(db)
}

func createWorkItemConversation(t *testing.T, repo *storage.ConversationRepo) *storage.Conversation {
	t.Helper()
	conversation := &storage.Conversation{Title: "工作项测试", ModelID: "p::m"}
	if err := repo.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	return conversation
}
