package workitem

import (
	"time"

	"walle-agent/internal/storage"
)

// TaskContinuationDecision 的零值表示保留当前任务，等待显式操作。
type TaskContinuationDecision struct {
	Continue, BudgetExhausted bool
	RemainingTime             time.Duration
}

// TaskAutoContinueDecision 先判断本轮能否自动续作，再计算新 Run 可用的剩余预算。
func TaskAutoContinueDecision(task *storage.ConversationTask, lastRun *storage.Run, items []storage.WorkItem, operations []storage.TaskOperation, usage storage.TaskBudgetUsage) TaskContinuationDecision {
	if task == nil || lastRun == nil || lastRun.ConversationTaskID != task.ID || task.LatestRunID != lastRun.ID {
		return TaskContinuationDecision{}
	}
	if task.Source != storage.ConversationTaskSourceChat && task.Source != storage.ConversationTaskSourceLegacy {
		return TaskContinuationDecision{}
	}
	if task.State != storage.ConversationTaskReady || task.ActiveRunID != "" {
		return TaskContinuationDecision{}
	}
	if lastRun.StopReason == storage.RunStopBudgetExhausted {
		return TaskContinuationDecision{BudgetExhausted: true}
	}
	if !taskAttemptMayAutoContinue(lastRun, items, operations) {
		return TaskContinuationDecision{}
	}

	maxTurns, maxDurationMs := task.MaxTurns, task.MaxDurationMs
	if maxTurns <= 0 {
		maxTurns = storage.DefaultTaskMaxTurns
	}
	if maxDurationMs <= 0 {
		maxDurationMs = storage.DefaultTaskMaxDurationMs
	}
	duration := time.Duration(maxDurationMs) * time.Millisecond
	if usage.Runs >= maxTurns || usage.ActiveTime >= duration {
		return TaskContinuationDecision{BudgetExhausted: true}
	}
	return TaskContinuationDecision{Continue: true, RemainingTime: duration - usage.ActiveTime}
}

func taskAttemptMayAutoContinue(run *storage.Run, items []storage.WorkItem, operations []storage.TaskOperation) bool {
	switch run.Status {
	case storage.RunDone:
		// ready 也可能只缺完成回执。实际工具结果与真实清单变更都算进展。
		var remaining, advanced bool
		for _, item := range items {
			if item.NeedsReview {
				return false
			}
			remaining = remaining || item.Status == storage.WorkItemPending || item.Status == storage.WorkItemInProgress
			advanced = advanced || item.CreatedByRunID == run.ID || item.UpdatedByRunID == run.ID
		}
		for _, operation := range operations {
			if operation.RunID != run.ID || operation.NotStarted || operation.ReviewRequired {
				continue
			}
			switch operation.Status {
			case storage.TaskOperationSucceeded, storage.TaskOperationFailed, storage.TaskOperationUnknown:
				advanced = true
			}
		}
		return run.StopReason == "" && remaining && advanced
	case storage.RunFailed:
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
