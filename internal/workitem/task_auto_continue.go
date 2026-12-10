package workitem

import (
	"time"

	"walle-agent/internal/storage"
)

// TaskAutoContinueDecision reports whether Harness may start another ordinary task
// Run, or whether the task's internal execution budget is exhausted.
func TaskAutoContinueDecision(task *storage.ConversationTask, lastRun *storage.Run, usage storage.TaskBudgetUsage, now time.Time) (continueTask, budgetExhausted bool) {
	if task == nil || lastRun == nil || lastRun.ConversationTaskID != task.ID || task.LatestRunID != lastRun.ID {
		return false, false
	}
	if task.Source != storage.ConversationTaskSourceChat && task.Source != storage.ConversationTaskSourceLegacy {
		return false, false
	}
	if task.State != storage.ConversationTaskReady || task.ActiveRunID != "" {
		return false, false
	}
	if lastRun.StopReason == storage.RunStopBudgetExhausted {
		return false, true
	}
	if !taskAttemptMayAutoContinue(lastRun) {
		return false, false
	}

	maxTurns, maxTokens, maxDurationMs := task.MaxTurns, task.MaxTokens, task.MaxDurationMs
	if maxTurns <= 0 {
		maxTurns = storage.DefaultTaskMaxTurns
	}
	if maxTokens <= 0 {
		maxTokens = storage.DefaultTaskMaxTokens
	}
	if maxDurationMs <= 0 {
		maxDurationMs = storage.DefaultTaskMaxDurationMs
	}
	if usage.Runs >= maxTurns || usage.Tokens >= maxTokens || !now.Before(task.CreatedAt.Add(time.Duration(maxDurationMs)*time.Millisecond)) {
		return false, true
	}
	return true, false
}

func taskAttemptMayAutoContinue(run *storage.Run) bool {
	switch run.Status {
	case storage.RunDone:
		return true
	case storage.RunFailed:
		if run.StopReason == storage.RunStopIterationLimit {
			return true
		}
		if run.StopReason != storage.RunStopTemporaryFailure {
			return false
		}
		switch storage.RunFailureCode(run.FailureCode) {
		case storage.RunFailureProviderRateLimit, storage.RunFailureProviderTimeout,
			storage.RunFailureProviderNetwork, storage.RunFailureProviderServer, storage.RunFailureToolFailed:
			return true
		default:
			return false
		}
	default:
		return false
	}
}
