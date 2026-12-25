package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type finalizationCaptureFixture struct {
	ctx            context.Context
	bus            *eventbus.Bus
	db             *storage.DB
	workspace      string
	conversations  *storage.ConversationRepo
	conversation   *storage.Conversation
	runRepo        *storage.RunRepo
	taskRepo       *storage.ConversationTaskRepo
	workItems      *storage.WorkItemRepo
	task           *storage.ConversationTask
	baselineDigest string
	baselineJSON   string
}

func newFinalizationCaptureFixture(t *testing.T) *finalizationCaptureFixture {
	t.Helper()
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "收尾基线失败", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	workItems := storage.NewWorkItemRepo(db, testTaskPolicy())
	prepared, err := runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: "建立可验证基线", ModelRef: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: identity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := workItems.CreateForExecution(ctx, &storage.WorkItem{ConversationID: conversation.ID, RunID: prepared.Run.ID, Subject: "保留基线", Status: storage.WorkItemInProgress}); err != nil {
		t.Fatal(err)
	}
	operation, err := workItems.BeginOperation(ctx, storage.TaskOperationInput{
		ConversationID: conversation.ID, RunID: prepared.Run.ID, OperationKey: "file:receipt.txt",
		ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: workspace,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(workspace, "receipt.txt")
	if err := os.WriteFile(path, []byte("verified"), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := taskFileDigest(file)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := json.Marshal(tools.EffectEvidence{Path: "receipt.txt", SHA256: digest})
	if err != nil {
		t.Fatal(err)
	}
	if err := workItems.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: conversation.ID, RunID: prepared.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: storage.TaskOperationSucceeded, Evidence: string(evidence),
	}); err != nil {
		t.Fatal(err)
	}
	view, err := taskRepo.GetView(ctx, conversation.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	_, baselineDigest, baselineJSON, err := captureTaskBaseline(ctx, workspace, []string{operation.ID}, view.Operations)
	if err != nil {
		t.Fatal(err)
	}
	if err := runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopIterationLimit,
		Checkpoint: &storage.TaskCheckpointInput{Step: "attempt_finished", Summary: "已验证基线", OperationIDs: []string{operation.ID}, BaselineDigest: baselineDigest, BaselineJSON: baselineJSON},
	}); err != nil {
		t.Fatal(err)
	}
	task, err := taskRepo.Get(ctx, conversation.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	return &finalizationCaptureFixture{
		ctx: ctx, bus: bus, db: db, workspace: workspace, conversations: conversations, conversation: conversation,
		runRepo: runRepo, taskRepo: taskRepo, workItems: workItems, task: task,
		baselineDigest: baselineDigest, baselineJSON: baselineJSON,
	}
}

func (f *finalizationCaptureFixture) run(t *testing.T, capture func(context.Context, string, []string) (*plan.Baseline, error), script func(context.Context, int) (*schema.Message, error)) (RunResult, *storage.Run, *storage.ConversationTask, *storage.TaskCheckpoint) {
	t.Helper()
	engine := NewEngine(EngineDeps{
		Bus: f.bus, ConvRepo: f.conversations, MsgRepo: storage.NewMessageRepo(f.db), RunRepo: f.runRepo,
		WorkTasks: workitem.NewManager(f.workItems, f.bus), TaskRepo: f.taskRepo, ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(f.bus),
		Workspace: f.workspace, Resolver: workspacepkg.NewResolver(f.conversations, f.workspace),
		BaselineCapture: capture,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: script}, nil
		},
	})
	preset := &Preset{ID: "finalization-capture", Tools: []string{}, PermissionMode: tools.PermAuto}
	_, continued, done, err := engine.RunWithPresetAndOptions(f.ctx, f.conversation.ID, "继续", MakeModelRef("p", "m"), preset, RunOptions{
		TaskContinuation: &RunTaskContinuation{TaskID: f.task.ID, RequestID: "finalization-capture", ExpectedRevision: f.task.Revision},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	run, err := f.runRepo.Get(f.ctx, continued.RunID)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := f.taskRepo.Get(f.ctx, f.conversation.ID, f.task.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := f.taskRepo.GetCheckpoint(f.ctx, f.conversation.ID, f.task.ID, stored.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	return result, run, stored, checkpoint
}

func assertTemporaryFinalization(t *testing.T, fixture *finalizationCaptureFixture, result RunResult, run *storage.Run, task *storage.ConversationTask, checkpoint *storage.TaskCheckpoint) {
	t.Helper()
	// 终态检查点捕获临时失败只降级检查点（TaskCheckpointUnavailable）：Run 保持 done，任务不借旧候选完成且保留已验证基线（§5.7）。
	if result.Status != storage.StatusDone || result.Err != nil || result.FailureCode != "" {
		t.Fatalf("finalization result must stay done without failure: %+v", result)
	}
	if run.Status != storage.RunDone || run.StopReason != "" || run.FailureCode != "" {
		t.Fatalf("persisted finalization Run must keep done and original stop/failure fields: %+v", run)
	}
	if task.State != storage.ConversationTaskReady || task.StopReason != run.StopReason {
		t.Fatalf("finalization task must stay ready with original stop reason: %+v", task)
	}
	if task.CheckpointID != checkpoint.ID {
		t.Fatalf("task checkpoint id not advanced: task=%s checkpoint=%s", task.CheckpointID, checkpoint.ID)
	}
	if checkpoint.BaselineDigest != fixture.baselineDigest || checkpoint.BaselineJSON != fixture.baselineJSON {
		t.Fatalf("verified baseline was not preserved: digest=%s json=%s", checkpoint.BaselineDigest, checkpoint.BaselineJSON)
	}
}

func TestTaskFinalizationCaptureTimeoutKeepsRunDoneAndBaseline(t *testing.T) {
	fixture := newFinalizationCaptureFixture(t)
	var failCapture atomic.Bool
	result, run, task, checkpoint := fixture.run(t,
		func(ctx context.Context, workspacePath string, paths []string) (*plan.Baseline, error) {
			if failCapture.Load() {
				return nil, context.DeadlineExceeded
			}
			return plan.CapturePaths(ctx, workspacePath, paths)
		},
		func(context.Context, int) (*schema.Message, error) {
			failCapture.Store(true)
			return schema.AssistantMessage("本轮结束。", nil), nil
		},
	)
	assertTemporaryFinalization(t, fixture, result, run, task, checkpoint)
}

func TestTaskFinalizationOversizedBaselineKeepsRunDoneAndBaseline(t *testing.T) {
	fixture := newFinalizationCaptureFixture(t)
	var oversized atomic.Bool
	result, run, task, checkpoint := fixture.run(t,
		func(ctx context.Context, workspacePath string, paths []string) (*plan.Baseline, error) {
			if oversized.Load() {
				return &plan.Baseline{
					Version: 1, WorkspacePath: workspacePath,
					Files: []plan.FileBaseline{{Path: strings.Repeat("x", 1<<20), Worktree: &plan.FileState{Type: "missing"}}},
				}, nil
			}
			return plan.CapturePaths(ctx, workspacePath, paths)
		},
		func(context.Context, int) (*schema.Message, error) {
			oversized.Store(true)
			return schema.AssistantMessage("本轮结束。", nil), nil
		},
	)
	assertTemporaryFinalization(t, fixture, result, run, task, checkpoint)
}
