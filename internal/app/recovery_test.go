package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/workitem"
)

func testTaskPolicy() storage.TaskPolicy {
	return storage.TaskPolicy{Terminal: workitem.DecideTaskTerminal, Operation: workitem.DecideTaskOperation, Settlement: workitem.DecideTaskSettlement, Review: workitem.DecideTaskOperationReview}
}

func TestNewRecoversInterruptedMessagesTasksAndGoals(t *testing.T) {
	dataDir := t.TempDir()
	workspace := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dataDir)
	t.Setenv("WALLE_WORKSPACE", workspace)

	db, err := storage.Open()
	if err != nil {
		t.Fatalf("seed storage: %v", err)
	}
	convRepo := storage.NewConversationRepo(db)
	taskRepo := storage.NewTaskRepo(db)
	goalRepo := storage.NewGoalRepo(db)
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	planRepo := storage.NewPlanRepo(db, testTaskPolicy())

	conv := &storage.Conversation{Title: "恢复测试", ModelID: "p::m"}
	if err := convRepo.Create(context.Background(), conv); err != nil {
		t.Fatal(err)
	}
	prepared, err := runRepo.Prepare(context.Background(), storage.PrepareRunInput{
		RunID: "run-interrupted", ConversationID: conv.ID, Content: "中断消息", Status: storage.RunRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	assistant := prepared.AssistantMessage
	plan := &storage.Plan{ConversationID: conv.ID, Status: storage.PlanDraft}
	if err := planRepo.Create(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	task := &storage.Task{
		Type:           storage.TaskBackground,
		Status:         storage.TaskRunning,
		ConversationID: conv.ID,
		RunID:          assistant.RunID,
		Prompt:         "中断任务",
	}
	if err := taskRepo.Create(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	goal := &storage.Goal{
		ConversationID: conv.ID,
		Objective:      "中断目标",
		BudgetJSON:     `{"maxTurns":10,"maxTokens":200000,"maxDurationMs":1800000}`,
		Status:         storage.GoalActive,
		ProgressJSON:   `{"turn":2,"inputTokens":120,"outputTokens":80}`,
	}
	if err := goalRepo.Create(context.Background(), goal); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	a, err := New(Options{Workspace: workspace})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer a.Close()

	gotMessage, err := storage.NewMessageRepo(a.db).Get(context.Background(), assistant.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotMessage.Status != storage.StatusError {
		t.Fatalf("message status = %q, want error", gotMessage.Status)
	}
	gotTask, err := storage.NewTaskRepo(a.db).Get(context.Background(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != storage.TaskError || gotTask.ResultSummary == "" {
		t.Fatalf("task = %+v, want interrupted error", gotTask)
	}
	gotGoal, err := storage.NewGoalRepo(a.db).Get(context.Background(), goal.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotGoal.Status != storage.GoalPaused {
		t.Fatalf("goal status = %q, want paused", gotGoal.Status)
	}
	var progress map[string]any
	if err := json.Unmarshal([]byte(gotGoal.ProgressJSON), &progress); err != nil {
		t.Fatal(err)
	}
	if progress["turn"] != float64(2) || progress["inputTokens"] != float64(120) || progress["outputTokens"] != float64(80) {
		t.Fatalf("goal progress not preserved: %+v", progress)
	}
	if progress["detail"] == "" {
		t.Fatal("goal interruption detail missing")
	}
	if !gotGoal.CreatedAt.Equal(goal.CreatedAt) {
		t.Fatalf("goal created time changed: got %v want %v", gotGoal.CreatedAt, goal.CreatedAt)
	}
	gotRun, err := storage.NewRunRepo(a.db, testTaskPolicy()).Get(context.Background(), prepared.Run.ID)
	if err != nil || gotRun.Status != storage.RunInterrupted || gotRun.FailurePhase != "recovery" {
		t.Fatalf("run = %+v, %v; want interrupted recovery record", gotRun, err)
	}
	gotPlan, err := storage.NewPlanRepo(a.db, testTaskPolicy()).Get(context.Background(), plan.ID)
	if err != nil || gotPlan.Status != storage.PlanInterrupted {
		t.Fatalf("plan = %+v, %v; want interrupted", gotPlan, err)
	}
}

func TestNewRecoversConfirmedPlanAndPreservesAwaitingVersion(t *testing.T) {
	dataDir := t.TempDir()
	workspace := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dataDir)
	t.Setenv("WALLE_WORKSPACE", workspace)
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	convRepo := storage.NewConversationRepo(db)
	planRepo := storage.NewPlanRepo(db, testTaskPolicy())
	confirmedConv := &storage.Conversation{Title: "已确认", ModelID: "p::m", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspace}
	awaitingConv := &storage.Conversation{Title: "待确认", ModelID: "p::m", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: workspace}
	for _, conversation := range []*storage.Conversation{confirmedConv, awaitingConv} {
		if err := convRepo.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}
	confirmedPlan := &storage.Plan{ConversationID: confirmedConv.ID, Status: storage.PlanDraft}
	awaitingPlan := &storage.Plan{ConversationID: awaitingConv.ID, Status: storage.PlanDraft}
	for _, chain := range []*storage.Plan{confirmedPlan, awaitingPlan} {
		if err := planRepo.Create(context.Background(), chain); err != nil {
			t.Fatal(err)
		}
		if err := planRepo.PublishVersion(context.Background(), storage.PublishVersionInput{
			PlanID: chain.ID, ExpectedVersion: 0, FromStatus: storage.PlanDraft, ToStatus: storage.PlanAwaiting,
			Version: storage.PlanVersion{PlanID: chain.ID, Version: 1, Body: "恢复版本"},
		}); err != nil {
			t.Fatal(err)
		}
	}
	confirmedPlan, _ = planRepo.Get(context.Background(), confirmedPlan.ID)
	if err := planRepo.ConfirmVersion(context.Background(), storage.ConfirmPlanInput{
		PlanID: confirmedPlan.ID, ExpectedVersion: 1, ExpectedRevision: confirmedPlan.Revision,
		RunID: "confirmed-pending-run", ConversationID: confirmedConv.ID, ModelRef: "p::m",
		EndpointID: "endpoint", PresetID: "standard", WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound, ConfigJSON: `{}`,
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	a, err := New(Options{Workspace: workspace})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	gotConfirmed, err := storage.NewPlanRepo(a.db, testTaskPolicy()).Get(context.Background(), confirmedPlan.ID)
	if err != nil || gotConfirmed.Status != storage.PlanInterrupted || gotConfirmed.CurrentVersion != 1 {
		t.Fatalf("confirmed plan recovery = %+v, %v", gotConfirmed, err)
	}
	gotRun, err := storage.NewRunRepo(a.db, testTaskPolicy()).Get(context.Background(), "confirmed-pending-run")
	if err != nil || gotRun.Status != storage.RunInterrupted || gotRun.FailurePhase != "recovery" {
		t.Fatalf("pending implementation recovery = %+v, %v", gotRun, err)
	}
	gotAwaiting, err := storage.NewPlanRepo(a.db, testTaskPolicy()).Get(context.Background(), awaitingPlan.ID)
	if err != nil || gotAwaiting.Status != storage.PlanAwaiting || gotAwaiting.CurrentVersion != 1 {
		t.Fatalf("awaiting plan must be preserved: %+v, %v", gotAwaiting, err)
	}
	if _, err := storage.NewPlanRepo(a.db, testTaskPolicy()).GetVersion(context.Background(), awaitingPlan.ID, 1); err != nil {
		t.Fatalf("awaiting version missing: %v", err)
	}
}

func TestNewReportsBusyDataDir(t *testing.T) {
	dir := t.TempDir()
	lock, err := storage.AcquireExecutionLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	t.Setenv("WALLE_DATA_DIR", dir)
	t.Setenv("WALLE_WORKSPACE", t.TempDir())

	if _, err := New(Options{}); !errors.Is(err, storage.ErrDataDirBusy) {
		t.Fatalf("New error = %v, want ErrDataDirBusy", err)
	}
}
