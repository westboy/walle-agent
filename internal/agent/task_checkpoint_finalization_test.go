package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestTaskFinalizationCaptureTimeoutPreservesTemporaryClassification(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "收尾基线超时", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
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
		ConversationID: conversation.ID, RunID: prepared.Run.ID, OperationID: operation.ID,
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
	var failCapture atomic.Bool
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: storage.NewMessageRepo(db), RunRepo: runRepo,
		WorkTasks: workitem.NewManager(workItems, bus), TaskRepo: taskRepo, ToolReg: tools.NewRegistry(), Approval: tools.NewApprovalManager(bus),
		Workspace: workspace, Resolver: workspacepkg.NewResolver(conversations, workspace),
		BaselineCapture: func(ctx context.Context, workspacePath string, paths []string) (*plan.Baseline, error) {
			if failCapture.Load() {
				return nil, context.DeadlineExceeded
			}
			return plan.CapturePaths(ctx, workspacePath, paths)
		},
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			return &autoTaskModel{script: func(context.Context, int) (*schema.Message, error) {
				failCapture.Store(true)
				return schema.AssistantMessage("本轮结束。", nil), nil
			}}, nil
		},
	})
	preset := &Preset{ID: "finalization-timeout", Tools: []string{}, PermissionMode: tools.PermAuto, MaxIterations: 1}
	_, continued, done, err := engine.RunWithPresetAndOptions(ctx, conversation.ID, "继续", MakeModelRef("p", "m"), preset, RunOptions{
		TaskContinuation: &RunTaskContinuation{TaskID: task.ID, RequestID: "finalization-capture-timeout", ExpectedRevision: task.Revision},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := waitAutoTaskResult(t, done)
	if result.Status != storage.StatusError || result.StopReason != storage.RunStopTemporaryFailure || result.FailureCode != storage.RunFailureWorkspaceInspection {
		t.Fatalf("finalization timeout result = %+v", result)
	}
	run, err := runRepo.Get(ctx, continued.RunID)
	if err != nil || run.Status != storage.RunFailed || run.StopReason != storage.RunStopTemporaryFailure || run.FailureCode != string(storage.RunFailureWorkspaceInspection) {
		t.Fatalf("persisted finalization timeout Run = %+v, %v", run, err)
	}
	stored, err := taskRepo.Get(ctx, conversation.ID, task.ID)
	if err != nil || stored.State != storage.ConversationTaskReady || stored.StopReason != storage.RunStopTemporaryFailure {
		t.Fatalf("finalization timeout task = %+v, %v", stored, err)
	}
	checkpoint, err := taskRepo.GetCheckpoint(ctx, conversation.ID, task.ID, stored.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint.BaselineDigest != baselineDigest || checkpoint.BaselineJSON != baselineJSON {
		t.Fatalf("verified baseline was not preserved: digest=%s json=%s", checkpoint.BaselineDigest, checkpoint.BaselineJSON)
	}
}
