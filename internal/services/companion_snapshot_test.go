package services

import (
	"context"
	"strings"
	"testing"

	"walle-agent/internal/storage"
)

func TestCompanionSnapshotStatusMapping(t *testing.T) {
	activeRun := &storage.Run{ID: "run-active", Status: storage.RunRunning}
	failedRun := &storage.Run{ID: "run-failed", Status: storage.RunFailed, FailureCode: string(storage.RunFailureInternal)}
	doneRun := &storage.Run{ID: "run-done", Status: storage.RunDone}
	tests := []struct {
		name string
		task *ConversationTaskDTO
		run  *storage.Run
		want string
	}{
		{name: "idle", want: "idle"},
		{name: "thinking", task: &ConversationTaskDTO{Status: "running", ActiveRunID: activeRun.ID}, run: activeRun, want: "thinking"},
		{name: "working run", task: &ConversationTaskDTO{Status: "pending", ActiveRunID: activeRun.ID}, run: activeRun, want: "thinking"},
		{name: "waiting approval", task: &ConversationTaskDTO{Status: "waiting_approval", ActiveRunID: activeRun.ID}, run: activeRun, want: "waiting"},
		{name: "waiting plan", task: &ConversationTaskDTO{Status: "awaiting_plan"}, want: "waiting"},
		{name: "waiting acceptance", task: &ConversationTaskDTO{Status: "awaiting_acceptance"}, want: "waiting"},
		{name: "needs review", task: &ConversationTaskDTO{Status: "needs_review"}, want: "error"},
		{name: "failed run", task: &ConversationTaskDTO{Status: "ready"}, run: failedRun, want: "error"},
		{name: "completed task", task: &ConversationTaskDTO{Status: "completed"}, run: doneRun, want: "done"},
		{name: "done run", task: &ConversationTaskDTO{Status: "ready"}, run: doneRun, want: "done"},
		{name: "cancelled run", run: &storage.Run{ID: "run-cancelled", Status: storage.RunCancelled}, want: "idle"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := companionSnapshotStatus(test.task, test.run); got != test.want {
				t.Fatalf("status = %q, want %q", got, test.want)
			}
		})
	}
}

func TestCompanionConsecutiveFailuresStopsAtNonFailure(t *testing.T) {
	runs := []storage.Run{
		{ID: "new", ConversationTaskID: "task-1", Status: storage.RunFailed},
		{ID: "middle", ConversationTaskID: "task-1", Status: storage.RunFailed},
		{ID: "done", ConversationTaskID: "task-1", Status: storage.RunDone},
		{ID: "old", ConversationTaskID: "task-1", Status: storage.RunFailed},
		{ID: "other", ConversationTaskID: "task-2", Status: storage.RunFailed},
	}
	if got := companionConsecutiveFailures(runs, "task-1"); got != 2 {
		t.Fatalf("consecutive failures = %d, want 2", got)
	}
	if got := companionConsecutiveFailures(runs, "missing"); got != 0 {
		t.Fatalf("missing task failures = %d, want 0", got)
	}
}

func TestChatCompanionSnapshotUsesPersistedTaskAndRun(t *testing.T) {
	chat, conversations, runs, items := setupCompanionSnapshotChat(t)
	ctx := context.Background()
	conversation := &storage.Conversation{Title: "伙伴状态集成", ModelID: "p::m"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	prepared, err := runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: " original request ", ModelRef: "p::m", PresetID: "standard",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := items.CreateForExecution(ctx, &storage.WorkItem{
		ConversationID: conversation.ID, RunID: prepared.Run.ID, Subject: "检查状态", ActiveForm: "正在检查伙伴状态", Status: storage.WorkItemInProgress,
	}); err != nil {
		t.Fatal(err)
	}

	snapshot, err := chat.GetCompanionSnapshot(conversation.ID)
	if err != nil {
		t.Fatalf("GetCompanionSnapshot: %v", err)
	}
	if snapshot.Status != "thinking" || snapshot.TaskID == "" || snapshot.RunID != prepared.Run.ID || snapshot.Revision == 0 {
		t.Fatalf("active snapshot = %+v", snapshot)
	}
	if snapshot.Title == "" || len([]rune(snapshot.Title)) > 41 {
		t.Fatalf("task title missing or unbounded: %+v", snapshot)
	}
	if snapshot.Step != "正在处理第 1/1 项" || snapshot.StartedAt == "" || snapshot.UpdatedAt == "" {
		t.Fatalf("snapshot detail = %+v", snapshot)
	}

	waiting, err := items.SetApprovalWaiting(ctx, conversation.ID, prepared.Run.ID, true)
	if err != nil || waiting == nil {
		t.Fatalf("SetApprovalWaiting = %+v, %v", waiting, err)
	}
	snapshot, err = chat.GetCompanionSnapshot(conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Status != "waiting" || !snapshot.Waiting || snapshot.WaitingSince == "" || snapshot.Revision != waiting.Revision {
		t.Fatalf("waiting snapshot = %+v", snapshot)
	}

	if _, err := items.SetApprovalWaiting(ctx, conversation.ID, prepared.Run.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: storage.StatusDone,
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err = chat.GetCompanionSnapshot(conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Status != "done" || snapshot.Waiting {
		t.Fatalf("done snapshot = %+v", snapshot)
	}
}

func TestChatCompanionSnapshotMarksFailedRunAsError(t *testing.T) {
	chat, conversations, runs, _ := setupCompanionSnapshotChat(t)
	ctx := context.Background()
	conversation := &storage.Conversation{Title: "失败状态", ModelID: "p::m"}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	prepared, err := runs.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: "失败任务", ModelRef: "p::m", PresetID: "standard",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: storage.StatusError, FailureCode: string(storage.RunFailureInternal), StopReason: storage.RunStopTemporaryFailure,
	}); err != nil {
		t.Fatal(err)
	}
	snapshot, err := chat.GetCompanionSnapshot(conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Status != "error" || snapshot.FailureCode != string(storage.RunFailureInternal) {
		t.Fatalf("failed snapshot = %+v", snapshot)
	}
}

func setupCompanionSnapshotChat(t *testing.T) (*ChatService, *storage.ConversationRepo, *storage.RunRepo, *storage.WorkItemRepo) {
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
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	runs := storage.NewRunRepo(db, testTaskPolicy())
	items := storage.NewWorkItemRepo(db, testTaskPolicy())
	chat := NewChatService(nil, conversations, messages)
	chat.runRepo = runs
	chat.taskRepo = items.ConversationTasks()
	return chat, conversations, runs, items
}

func TestCompanionSnapshotTitleIsTruncatedByRunes(t *testing.T) {
	title := strings.Repeat("长", 80)
	if got := truncateCompanionText(title, 40); len([]rune(got)) != 41 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated title = %q", got)
	}
}
