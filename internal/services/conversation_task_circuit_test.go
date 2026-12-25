package services

import (
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/workitem"
)

func TestProjectConversationTaskRecoverySnapshotGuard(t *testing.T) {
	task := &storage.ConversationTask{
		ID: "task-1", LatestRunID: "run-new", State: storage.ConversationTaskReady,
		Source: storage.ConversationTaskSourceChat,
	}
	review := &storage.TaskOperationReviewDecision{
		CircuitBreaker: storage.RunFailureOperationFailedRepeated, AllowSupplement: true,
		ReasonCode: string(storage.RunFailureOperationFailedRepeated),
	}
	for _, lastRun := range []*storage.Run{nil, {ID: "run-old"}} {
		got := projectConversationTaskRecovery(task, nil, nil, lastRun, review)
		if got.Kind == workitem.RecoveryInspectFailure && got.ReasonCode == string(storage.RunFailureOperationFailedRepeated) {
			t.Fatalf("stale lastRun projected circuit card: %+v", got)
		}
	}
	matching := projectConversationTaskRecovery(task, nil, nil, &storage.Run{ID: "run-new"}, review)
	if matching.Kind != workitem.RecoveryInspectFailure || matching.ReasonCode != string(storage.RunFailureOperationFailedRepeated) {
		t.Fatalf("matching lastRun did not project circuit: %+v", matching)
	}
}
