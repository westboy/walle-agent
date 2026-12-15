package workitem

import "walle-agent/internal/storage"

// DecideTaskWorkspaceReconciliation 决定内容变化是否可被当前任务安全吸收。
func DecideTaskWorkspaceReconciliation(facts storage.TaskWorkspaceReconciliationFacts) storage.TaskWorkspaceReconciliationDecision {
	var decision storage.TaskWorkspaceReconciliationDecision
	if facts.Revision != facts.ExpectedRevision || facts.State == storage.ConversationTaskCompleted || facts.State == storage.ConversationTaskEnded {
		return decision
	}
	if facts.ExpectedActiveRunID != "" {
		if facts.ActiveRunID != facts.ExpectedActiveRunID || facts.State != storage.ConversationTaskRunning && facts.State != storage.ConversationTaskWaitingApproval {
			return decision
		}
		decision.Allowed = true
		decision.State = facts.State
		decision.StopReason = facts.StopReason
		return decision
	}
	if facts.ActiveRunID != "" || facts.State != storage.ConversationTaskNeedsReview || facts.StopReason != storage.RunStopScopeChanged {
		return decision
	}
	decision.Allowed = true
	if facts.UnknownEffect {
		decision.State = storage.ConversationTaskNeedsReview
		decision.StopReason = storage.RunStopUnknownEffect
		return decision
	}
	decision.State = storage.ConversationTaskReady
	return decision
}
