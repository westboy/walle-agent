package workitem

import (
	"strings"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func reviewFailureFacts(tool string, notStarted bool, conflict string, count int) storage.TaskOperationReviewFacts {
	now := time.Now().UTC()
	facts := storage.TaskOperationReviewFacts{TaskSource: storage.ConversationTaskSourceChat}
	for i := 0; i < count; i++ {
		id := string(rune('a' + i))
		attemptID := "attempt-" + id
		facts.Operations = append(facts.Operations, storage.TaskOperation{
			ID: id, TaskID: "task", RunID: "run", OperationKey: "same-key", ToolName: tool,
			Status: storage.TaskOperationFailed, AttemptID: attemptID, ResultRevision: int64(i + 2),
		})
		facts.Attempts = append(facts.Attempts, storage.TaskOperationAttemptFact{
			ID: attemptID, OperationID: id, RunID: "run", TaskRevision: int64(i + 1),
			NotStarted: notStarted, ConflictVersion: conflict, CreatedAt: now,
		})
		facts.Resolutions = append(facts.Resolutions, storage.TaskOperationResolutionFact{
			OperationID: id, Decision: string(storage.TaskOperationFailed), AttemptID: attemptID,
			TaskRevision: int64(i + 2), CreatedAt: now,
		})
	}
	return facts
}

func TestTaskOperationCircuitBreakerCountsAcrossRowsAndRuns(t *testing.T) {
	facts := reviewFailureFacts("shell_exec", false, "", 3)
	facts.Operations[1].RunID = "run-2"
	facts.Attempts[1].RunID = "run-2"
	facts.Resolutions = append(facts.Resolutions, facts.Resolutions[0])
	decision := DecideTaskOperationReview(facts)
	if decision.CircuitBreaker != storage.RunFailureOperationFailedRepeated || !decision.DispatchBlocked || !decision.AllowSupplement {
		t.Fatalf("general circuit decision = %+v, want explicit recovery", decision)
	}
}

func TestTaskOperationCircuitBreakerUsesAttemptFactsForReusedRow(t *testing.T) {
	now := time.Now().UTC()
	facts := storage.TaskOperationReviewFacts{
		TaskSource: storage.ConversationTaskSourceChat,
		Operations: []storage.TaskOperation{{
			ID: "write", TaskID: "task", RunID: "run", OperationKey: "same-key", ToolName: "file_write",
			Status: storage.TaskOperationFailed, AttemptID: "attempt-current", ResultRevision: 0,
		}},
	}
	for i := 0; i < 3; i++ {
		attemptID := string(rune('a' + i))
		facts.Attempts = append(facts.Attempts, storage.TaskOperationAttemptFact{
			ID: attemptID, OperationID: "write", RunID: "run", TaskRevision: int64(i + 1),
			NotStarted: true, CreatedAt: now,
		})
		facts.Resolutions = append(facts.Resolutions, storage.TaskOperationResolutionFact{
			OperationID: "write", Decision: string(storage.TaskOperationFailed), AttemptID: attemptID,
			TaskRevision: int64(i + 2), CreatedAt: now,
		})
	}
	decision := DecideTaskOperationReview(facts)
	if decision.CircuitBreaker != storage.RunFailureWriteRejectedRepeated || !decision.AllowSupplement {
		t.Fatalf("write circuit decision = %+v", decision)
	}
}

func TestTaskOperationCircuitBreakerResetsAfterEffectiveSuccess(t *testing.T) {
	facts := reviewFailureFacts("file_write", true, "", 5)
	success := storage.TaskOperation{
		ID: "z", TaskID: "task", RunID: "run-2", OperationKey: "same-key", ToolName: "file_write",
		Status: storage.TaskOperationSucceeded, AttemptID: "attempt-z", ResultRevision: 7,
	}
	facts.Operations = append(facts.Operations, success)
	facts.Attempts = append(facts.Attempts, storage.TaskOperationAttemptFact{
		ID: "attempt-z", OperationID: "z", RunID: "run-2", TaskRevision: 6, CreatedAt: time.Now().UTC(),
	})
	facts.Resolutions = append(facts.Resolutions, storage.TaskOperationResolutionFact{
		OperationID: "z", Decision: string(storage.TaskOperationSucceeded), AttemptID: "attempt-z",
		TaskRevision: 7, CreatedAt: time.Now().UTC(),
	})
	facts.Resolutions = append(facts.Resolutions,
		storage.TaskOperationResolutionFact{OperationID: "e", Decision: string(storage.TaskOperationFailed), AttemptID: "attempt-e", TaskRevision: 8, CreatedAt: time.Now().UTC()},
		storage.TaskOperationResolutionFact{OperationID: "f", Decision: string(storage.TaskOperationFailed), AttemptID: "attempt-f", TaskRevision: 9, CreatedAt: time.Now().UTC()},
	)
	facts.Operations = append(facts.Operations,
		storage.TaskOperation{ID: "e", TaskID: "task", RunID: "run-2", OperationKey: "same-key", ToolName: "file_write", Status: storage.TaskOperationFailed, AttemptID: "attempt-e", ResultRevision: 8},
		storage.TaskOperation{ID: "f", TaskID: "task", RunID: "run-2", OperationKey: "same-key", ToolName: "file_write", Status: storage.TaskOperationFailed, AttemptID: "attempt-f", ResultRevision: 9},
	)
	facts.Attempts = append(facts.Attempts,
		storage.TaskOperationAttemptFact{ID: "attempt-e", OperationID: "e", RunID: "run-2", TaskRevision: 8, NotStarted: true, CreatedAt: time.Now().UTC()},
		storage.TaskOperationAttemptFact{ID: "attempt-f", OperationID: "f", RunID: "run-2", TaskRevision: 9, NotStarted: true, CreatedAt: time.Now().UTC()},
	)
	if decision := DecideTaskOperationReview(facts); decision.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("success did not reset circuit: %+v", decision)
	}
}

func TestTaskOperationCircuitBreakerDoesNotLatchAfterReset(t *testing.T) {
	facts := reviewFailureFacts("shell_exec", false, "", 3)
	facts.Operations = append(facts.Operations, storage.TaskOperation{
		ID: "z", TaskID: "task", RunID: "run-2", OperationKey: "same-key", ToolName: "shell_exec",
		Status: storage.TaskOperationSucceeded, AttemptID: "attempt-z", ResultRevision: 5,
	})
	facts.Attempts = append(facts.Attempts, storage.TaskOperationAttemptFact{
		ID: "attempt-z", OperationID: "z", RunID: "run-2", TaskRevision: 4, CreatedAt: time.Now().UTC(),
	})
	facts.Resolutions = append(facts.Resolutions, storage.TaskOperationResolutionFact{
		OperationID: "z", Decision: string(storage.TaskOperationSucceeded), AttemptID: "attempt-z",
		TaskRevision: 5, CreatedAt: time.Now().UTC(),
	})
	if decision := DecideTaskOperationReview(facts); decision.CircuitBreaker != storage.RunFailureNone {
		t.Fatalf("circuit stayed latched after reset: %+v", decision)
	}
}

func TestKnownShellFailureDoesNotBlockCompletion(t *testing.T) {
	facts := reviewFailureFacts("shell_exec", false, "", 1)
	decision := DecideTaskOperationReview(facts)
	if !decision.Settled || decision.DispatchBlocked || decision.Blocker != "" {
		t.Fatalf("known shell failure blocked completion: %+v", decision)
	}
}

func TestKnownDocumentRenderFailureDoesNotBlockCompletion(t *testing.T) {
	for _, notStarted := range []bool{false, true} {
		facts := reviewFailureFacts("document_render", notStarted, "", 1)
		decision := DecideTaskOperationReview(facts)
		if !decision.Settled || !decision.HasKnownFailures || decision.DispatchBlocked || decision.Blocker != "" || decision.RecoveryKind != "" {
			t.Fatalf("known document failure blocked completion (notStarted=%v): %+v", notStarted, decision)
		}
	}
}

func TestDocumentRenderFailuresTriggerGeneralCircuitBreaker(t *testing.T) {
	decision := DecideTaskOperationReview(reviewFailureFacts("document_render", false, "", 3))
	if decision.CircuitBreaker != storage.RunFailureOperationFailedRepeated || !decision.DispatchBlocked || !decision.AllowSupplement || decision.RecoveryKind != "inspect_failure" {
		t.Fatalf("document circuit decision = %+v", decision)
	}
}

func TestDocumentRenderUnknownStillBlocksWhenReviewRequired(t *testing.T) {
	facts := storage.TaskOperationReviewFacts{
		TaskSource: storage.ConversationTaskSourceChat,
		Operations: []storage.TaskOperation{{
			ID: "document", OperationKey: "document-key", ToolName: "document_render",
			Status: storage.TaskOperationUnknown, ReviewRequired: true,
		}},
	}
	decision := DecideTaskOperationReview(facts)
	if !decision.DispatchBlocked || decision.Settled || decision.FailureCode != storage.RunFailureOperationUnknown || decision.RecoveryKind != "review_operations" {
		t.Fatalf("unknown document review = %+v", decision)
	}
}

func TestWriteConflictBlocksCompletionButNotDispatch(t *testing.T) {
	version := strings.Repeat("a", 64)
	facts := reviewFailureFacts("file_write", true, version, 1)
	facts.Operations[0].ConflictVersion = version
	decision := DecideTaskOperationReview(facts)
	if decision.Settled || decision.DispatchBlocked || decision.RecoveryKind != "review_operations" ||
		decision.ReasonCode != string(storage.RunFailureWriteConflict) || decision.FailureCode != storage.RunFailureWriteConflict {
		t.Fatalf("write conflict review = %+v", decision)
	}
}
