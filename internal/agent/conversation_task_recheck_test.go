package agent

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"
	"walle-agent/internal/workitem"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestTaskScopeRecheckAdoptsCurrentGitBaseline(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := initGitRepo(t)
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{
		Title: "范围复核", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound,
	}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	manager := workitem.NewManager(storage.NewWorkItemRepo(db, testTaskPolicy()), bus)
	create, err := builtin.NewTaskCreate(manager)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "TaskCreate", Risk: tools.RiskLow, Effect: tools.EffectNone, Tool: create}); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	var models atomic.Int32
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
		WorkTasks: manager, TaskRepo: taskRepo, ToolReg: registry, Approval: tools.NewApprovalManager(bus),
		Workspace: workspace, Resolver: workspacepkg.NewResolver(conversations, workspace),
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			models.Add(1)
			return &autoTaskModel{script: func(_ context.Context, turn int) (*schema.Message, error) {
				if turn == 1 {
					return autoTaskToolCall("create", "TaskCreate", `{"subject":"整理项目分析结论"}`), nil
				}
				return schema.AssistantMessage("已建立工作项。", nil), nil
			}}, nil
		},
	})
	preset := &Preset{ID: "scope-recheck", Tools: []string{"TaskCreate"}, PermissionMode: tools.PermAuto, MaxIterations: 1}
	modelRef := MakeModelRef("p", "m")
	_, _, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "整理项目分析结论", modelRef, preset, RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, done); result.StopReason != storage.RunStopIterationLimit {
		t.Fatalf("initial result = %+v", result)
	}
	tasks, err := taskRepo.List(ctx, conversation.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %+v, err = %v", tasks, err)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, tasks[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := taskRepo.GetCheckpoint(ctx, conversation.ID, view.Task.ID, view.Task.CheckpointID)
	if err != nil || checkpoint.BaselineDigest == "" {
		t.Fatalf("initial checkpoint = %+v, err = %v", checkpoint, err)
	}
	oldDigest := checkpoint.BaselineDigest

	if err := os.WriteFile(filepath.Join(workspace, "next.txt"), []byte("next"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, workspace, "add", "next.txt")
	gitIn(t, workspace, "commit", "-m", "advance HEAD")

	drift := RunOptions{TaskContinuation: &RunTaskContinuation{TaskID: view.Task.ID, RequestID: "scope-drift", ExpectedRevision: view.Task.Revision}}
	_, _, driftDone, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续", modelRef, preset, drift)
	if err != nil {
		t.Fatal(err)
	}
	if result := waitAutoTaskResult(t, driftDone); result.StopReason != storage.RunStopScopeChanged {
		t.Fatalf("drift result = %+v", result)
	}
	blocked, err := taskRepo.Get(ctx, conversation.ID, view.Task.ID)
	if err != nil || blocked.State != storage.ConversationTaskNeedsReview {
		t.Fatalf("blocked task = %+v, err = %v", blocked, err)
	}

	ready, err := engine.RecheckTaskWorkspace(ctx, conversation.ID, blocked.ID, blocked.Revision)
	if err != nil {
		t.Fatalf("explicit recheck rejected the current workspace: %v", err)
	}
	if ready.State != storage.ConversationTaskReady {
		t.Fatalf("rechecked task = %+v", ready)
	}
	refreshed, err := taskRepo.GetCheckpoint(ctx, conversation.ID, ready.ID, ready.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := taskBaselineDigest(ctx, workspace, refreshed.OperationIDs, view.Operations)
	if err != nil {
		t.Fatal(err)
	}
	if refreshed.BaselineDigest != expected || refreshed.BaselineDigest == oldDigest {
		t.Fatalf("recheck did not adopt the current baseline: old=%s new=%s expected=%s", oldDigest, refreshed.BaselineDigest, expected)
	}
	if models.Load() != 1 {
		t.Fatalf("scope recheck dispatched %d model calls", models.Load())
	}
}
