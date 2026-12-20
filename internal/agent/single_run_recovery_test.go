package agent

import (
	"context"
	"strings"
	"testing"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/workitem"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

func TestSingleRunCrashRecoveryPreservesCommittedSegmentFacts(t *testing.T) {
	h := newAutoTaskHarness(t, func() func(string, string) (model.ToolCallingChatModel, error) {
		return func(string, string) (model.ToolCallingChatModel, error) {
			return &segmentScriptModel{script: func(int) (*schema.Message, error) {
				return schema.AssistantMessage("unused", nil), nil
			}}, nil
		}
	})
	ctx := context.Background()
	prepared, err := h.runRepo.Prepare(ctx, storage.PrepareRunInput{
		ConversationID: h.conversation.ID, Content: "崩溃恢复", ProgressVersion: storage.ProgressVersionOrdered,
	})
	if err != nil {
		t.Fatal(err)
	}
	item, err := h.engine.workTasks.Create(ctx, h.conversation.ID, prepared.Run.ID, workitem.CreateInput{Subject: "保留工作项"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.engine.workTasks.Update(ctx, prepared.Run.ID, item.ID, workitem.UpdateInput{Status: storage.WorkItemInProgress}); err != nil {
		t.Fatal(err)
	}
	operation, err := h.engine.workTasks.BeginOperation(ctx, storage.TaskOperationInput{
		ConversationID: h.conversation.ID, RunID: prepared.Run.ID, OperationKey: "segment-operation",
		ToolName: "query_probe", ToolIdentity: "builtin:query_probe", Scope: "fixture",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.engine.workTasks.FinishOperation(ctx, storage.FinishTaskOperationInput{
		ConversationID: h.conversation.ID, RunID: prepared.Run.ID, OperationID: operation.ID, AttemptID: operation.AttemptID,
		Status: storage.TaskOperationSucceeded, Evidence: "段一操作已提交",
	}); err != nil {
		t.Fatal(err)
	}
	stopCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	progress := newConversationProgress(h.engine.msgRepo, storage.ProgressOwner{
		ConversationID: h.conversation.ID, RunID: prepared.Run.ID, MessageID: prepared.AssistantMessage.ID,
	}, stopCtx, func(events.ConversationProgressChangedPayload) {}, stop)
	message := schema.AssistantMessage("段一已提交", nil)
	adk.EnsureMessageID(message)
	if _, err := progress.delta(adk.GetMessageID(message), message.Content); err != nil {
		t.Fatal(err)
	}
	if err := progress.completeAssistant(ctx, message); err != nil {
		t.Fatal(err)
	}
	if err := progress.commitSegment(); err != nil {
		t.Fatal(err)
	}
	if count, err := h.runRepo.RecoverInterrupted(ctx); err != nil || count != 1 {
		t.Fatalf("run recovery = %d, %v", count, err)
	}
	if count, err := h.taskRepo.RecoverInterrupted(ctx); err != nil || count != 0 {
		t.Fatalf("task recovery = %d, %v", count, err)
	}
	run, err := h.runRepo.Get(ctx, prepared.Run.ID)
	if err != nil || run.Status != storage.RunInterrupted || run.StopReason != storage.RunStopInterrupted {
		t.Fatalf("recovered run = %+v, %v", run, err)
	}
	view, err := h.taskRepo.GetView(ctx, h.conversation.ID, operation.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Task.State != storage.ConversationTaskReady || view.Task.ActiveRunID != "" || view.Task.StopReason != storage.RunStopInterrupted {
		t.Fatalf("recovered task = %+v", view.Task)
	}
	if len(view.Items) != 1 || view.Items[0].ID != item.ID || len(view.Operations) != 1 || view.Operations[0].Status != storage.TaskOperationSucceeded {
		t.Fatalf("committed facts were lost: %+v", view)
	}
	snapshot, err := h.engine.msgRepo.GetMessageProgress(ctx, h.conversation.ID, prepared.Run.ID, prepared.AssistantMessage.ID)
	if err != nil || !snapshot.Finalized || !strings.Contains(snapshotText(snapshot), "段一已提交") {
		t.Fatalf("recovered progress = %+v, %v", snapshot, err)
	}
	runs, err := h.runRepo.ListByConversation(ctx, h.conversation.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("recovery created another run: %+v, %v", runs, err)
	}
}

func snapshotText(snapshot *storage.MessageProgress) string {
	var text strings.Builder
	for _, part := range snapshot.Parts {
		text.WriteString(part.Text)
	}
	return text.String()
}
