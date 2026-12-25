package agent

import (
	"context"
	"time"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

func (e *Engine) publishTaskSnapshot(conversationID, runID string) {
	if e.taskRepo == nil {
		return
	}
	task, err := e.taskRepo.GetByRun(context.Background(), conversationID, runID)
	if err == nil {
		e.publishConversationTask(task, "", "")
	}
}

func (e *Engine) publishConversationTask(task *storage.ConversationTask, runID, messageID string) {
	if e.bus == nil || task == nil {
		return
	}
	if runID == "" {
		runID = task.ActiveRunID
	}
	if messageID == "" && runID != "" && e.runRepo != nil {
		if run, err := e.runRepo.Get(context.Background(), runID); err == nil {
			messageID = run.AssistantMessageID
		}
	}
	finalizationPending := false
	if e.runRepo != nil && runID != "" {
		if finalization, err := e.runRepo.GetFinalization(context.Background(), task.ConversationID, runID); err == nil {
			finalizationPending = finalization.FailureCode != ""
		}
	}
	payloadRunID, payloadMessageID := runID, messageID
	if finalizationPending {
		payloadRunID, payloadMessageID = "", ""
	}
	e.bus.Publish("chat:event", events.StreamEvent{
		ConversationID: task.ConversationID, RunID: task.LatestRunID, Type: events.EventConversationTaskChanged,
		Timestamp: time.Now().UnixMilli(), OmitDiagnostics: true,
		Payload: events.ConversationTaskChangedPayload{
			TaskID: task.ID, Revision: task.Revision, ActiveRunID: payloadRunID, ActiveMessageID: payloadMessageID,
			FinalizationPending: finalizationPending,
		},
	})
}
