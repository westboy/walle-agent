package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/workitem"
)

func TestTaskCheckpointCovers129thReceiptAcrossSuccessiveDrifts(t *testing.T) {
	ctx := context.Background()
	bus, db := newTestEnv(t)
	workspace := t.TempDir()
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	conversations := storage.NewConversationRepo(db)
	conversation := &storage.Conversation{Title: "129 条回执", ModelID: MakeModelRef("p", "m"), WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound}
	if err := conversations.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	runRepo := storage.NewRunRepo(db, testTaskPolicy())
	taskRepo := storage.NewConversationTaskRepo(db, testTaskPolicy())
	workItems := storage.NewWorkItemRepo(db, testTaskPolicy())
	prepared, err := runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: "建立批量回执任务", ModelRef: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: identity,
	})
	if err != nil {
		t.Fatal(err)
	}
	item := &storage.WorkItem{ConversationID: conversation.ID, RunID: prepared.Run.ID, Subject: "批量文件回执", Status: storage.WorkItemInProgress}
	if err := workItems.CreateForExecution(ctx, item); err != nil {
		t.Fatal(err)
	}
	operationIDs := make([]string, 0, 129)
	for i := 0; i < 129; i++ {
		relative := fmt.Sprintf("receipt-%03d.txt", i)
		if err := os.WriteFile(filepath.Join(workspace, relative), []byte(relative), 0o644); err != nil {
			t.Fatal(err)
		}
		operation, err := workItems.BeginOperation(ctx, storage.TaskOperationInput{
			ConversationID: conversation.ID, RunID: prepared.Run.ID, OperationKey: "file:" + relative,
			ToolName: "file_write", ToolIdentity: "builtin:file_write", Scope: workspace,
		})
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(filepath.Join(workspace, relative))
		if err != nil {
			t.Fatal(err)
		}
		digest, err := taskFileDigest(file)
		_ = file.Close()
		if err != nil {
			t.Fatal(err)
		}
		evidence, err := json.Marshal(tools.EffectEvidence{Path: relative, SHA256: digest})
		if err != nil {
			t.Fatal(err)
		}
		if err := workItems.FinishOperation(ctx, storage.FinishTaskOperationInput{
			ConversationID: conversation.ID, RunID: prepared.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
			Status: storage.TaskOperationSucceeded, Evidence: string(evidence),
		}); err != nil {
			t.Fatal(err)
		}
		operationIDs = append(operationIDs, operation.ID)
	}
	engine := &Engine{workTasks: workitem.NewManager(workItems, bus), taskRepo: taskRepo}
	checkpoint, err := engine.buildTaskCheckpoint(ctx, workspace, conversation.ID, prepared.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if checkpoint == nil || len(checkpoint.OperationIDs) != 129 {
		t.Fatalf("initial checkpoint operation IDs = %d, want 129", len(checkpoint.OperationIDs))
	}
	if err := runRepo.Finish(ctx, storage.FinishRunInput{
		RunID: prepared.Run.ID, ConversationID: conversation.ID, AssistantMessageID: prepared.AssistantMessage.ID,
		MessageStatus: storage.StatusError, StopReason: storage.RunStopIterationLimit, Checkpoint: checkpoint,
	}); err != nil {
		t.Fatal(err)
	}
	task, err := taskRepo.Get(ctx, conversation.ID, item.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	active, err := runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: conversation.ID, Content: "第一次续作", ModelRef: MakeModelRef("p", "m"), PresetID: "standard",
		WorkspacePath: workspace, WorkspaceMode: storage.WorkspaceBound, WorkspaceIdentity: identity,
		TaskContinuation: &storage.TaskContinuationInput{TaskID: task.ID, ExpectedRevision: task.Revision, RequestID: "coverage-first-drift"},
	})
	if err != nil {
		t.Fatal(err)
	}
	lastPath := "receipt-128.txt"
	if err := os.WriteFile(filepath.Join(workspace, lastPath), []byte("first external drift"), 0o644); err != nil {
		t.Fatal(err)
	}
	facts, err := workItems.ResumeFacts(ctx, conversation.ID, active.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	first, err := engine.inspectTaskWorkspace(ctx, conversation.ID, workspace, facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Changes) == 0 || len(first.Checkpoint.OperationIDs) != 129 {
		t.Fatalf("first drift changes = %+v, checkpoint IDs = %d", first.Changes, len(first.Checkpoint.OperationIDs))
	}
	if _, err := engine.reconcileTaskWorkspace(ctx, conversation.ID, active.Run.ID, facts, first); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, lastPath), []byte("second external drift"), 0o644); err != nil {
		t.Fatal(err)
	}
	facts, err = workItems.ResumeFacts(ctx, conversation.ID, active.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := engine.inspectTaskWorkspace(ctx, conversation.ID, workspace, facts)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Changes) == 0 || len(second.Checkpoint.OperationIDs) != 129 {
		t.Fatalf("second drift changes = %+v, checkpoint IDs = %d", second.Changes, len(second.Checkpoint.OperationIDs))
	}
	reconciled, err := engine.reconcileTaskWorkspace(ctx, conversation.ID, active.Run.ID, facts, second)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := taskRepo.GetCheckpoint(ctx, conversation.ID, task.ID, reconciled.CheckpointID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.OperationIDs) != 129 {
		t.Fatalf("stored checkpoint operation IDs = %d, want 129", len(stored.OperationIDs))
	}
	var baseline plan.Baseline
	if err := json.Unmarshal([]byte(stored.BaselineJSON), &baseline); err != nil {
		t.Fatal(err)
	}
	if len(baseline.Files) != 129 {
		t.Fatalf("stored baseline paths = %d, want 129", len(baseline.Files))
	}
	record, err := taskRepo.GetWorkspaceReconciliation(ctx, conversation.ID, task.ID, reconciled.CheckpointID)
	if err != nil || len(record.Changes) == 0 {
		t.Fatalf("second reconciliation = %+v, %v", record, err)
	}
	foundLast := false
	for _, operationID := range stored.OperationIDs {
		if operationID == operationIDs[128] {
			foundLast = true
			break
		}
	}
	if !foundLast {
		t.Fatal("the 129th receipt path disappeared from the checkpoint")
	}
}
