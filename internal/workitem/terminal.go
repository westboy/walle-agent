package workitem

import "walle-agent/internal/storage"

// DecideTaskTerminal 根据一次尝试和事务内证据决定任务终态，不读取或修改存储。
func DecideTaskTerminal(facts storage.TaskTerminalFacts) storage.TaskTerminalDecision {
	if !facts.TaskLinked && (!facts.CanAdopt || !canAdoptTaskAtStop(facts.StopReason)) {
		return storage.TaskTerminalDecision{}
	}
	stop := facts.StopReason
	if facts.CheckpointUnavailable && !facts.UnknownEffect {
		stop = storage.RunStopScopeChanged
	}
	decision := storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: stop}
	switch {
	case facts.UnknownEffect || stop == storage.RunStopScopeChanged:
		decision.State = storage.ConversationTaskNeedsReview
		if facts.UnknownEffect && stop != storage.RunStopScopeChanged {
			decision.StopReason = storage.RunStopUnknownEffect
		}
		decision.ClearBaseline = true
	case stop == storage.RunStopWriteConflict:
		decision.State = storage.ConversationTaskNeedsReview
	case facts.RunSource == storage.RunSourcePlanGeneration && facts.RunStatus == storage.RunDone:
		decision.State = storage.ConversationTaskAwaitingPlan
	case (facts.RunStatus == storage.RunDone || facts.RunStatus == storage.RunFailed) && facts.CompletionRecorded && facts.CompletionEvidenceReady && !facts.CompletionEvidenceInvalid &&
		(facts.TaskSource == storage.ConversationTaskSourceChat || facts.TaskSource == storage.ConversationTaskSourceLegacy):
		decision.State = storage.ConversationTaskCompleted
		decision.StopReason = ""
	case facts.RunStatus == storage.RunDone && stop == "" && facts.ChecklistEmpty && facts.OperationsSettled && !facts.HasSuccessfulFileWrite && !facts.CompletionRecorded &&
		(facts.TaskSource == storage.ConversationTaskSourceChat || facts.TaskSource == storage.ConversationTaskSourceLegacy):
		// 空清单通常只是副作用记账任务；没有显式完成证据或真实文件交付时结束记账，不把它伪装成已完成或待继续。
		decision.State = storage.ConversationTaskEnded
	}
	return decision
}

func canAdoptTaskAtStop(reason storage.RunStopReason) bool {
	switch reason {
	case storage.RunStopIterationLimit, storage.RunStopNoProgress, storage.RunStopTemporaryFailure, storage.RunStopUserCancelled,
		storage.RunStopInterrupted, storage.RunStopScopeChanged, storage.RunStopWriteConflict, storage.RunStopUnknownEffect,
		storage.RunStopWorkspaceUnbound, storage.RunStopCapabilityUnavailable,
		storage.RunStopAuthorizationExpired, storage.RunStopAuthorizationRevoked:
		return true
	default:
		return false
	}
}

// DecideTaskOperation 判定工具回执或用户核验的合法转换及任务恢复条件。
func DecideTaskOperation(transition storage.TaskOperationTransition) storage.TaskOperationDecision {
	var decision storage.TaskOperationDecision
	if !transition.UserResolution {
		if transition.To == storage.TaskOperationPending {
			decision.Allowed = transition.From == storage.TaskOperationFailed && transition.NotStarted
			decision.RetryRejected = decision.Allowed
			return decision
		}
		switch transition.To {
		case storage.TaskOperationSucceeded, storage.TaskOperationFailed, storage.TaskOperationUnknown:
		default:
			return decision
		}
		if transition.From == transition.To && transition.SameEvidence {
			return storage.TaskOperationDecision{Allowed: true, Idempotent: true}
		}
		decision.Allowed = transition.From == storage.TaskOperationPending
		return decision
	}
	switch transition.To {
	case storage.TaskOperationVerifiedApplied, storage.TaskOperationVerifiedNotApplied:
		decision.Allowed = transition.From == storage.TaskOperationUnknown
	case storage.TaskOperationRetryAuthorized:
		decision.Allowed = transition.From == storage.TaskOperationUnknown ||
			transition.From == storage.TaskOperationVerifiedNotApplied || transition.From == storage.TaskOperationFailed
	case storage.TaskOperationAcceptedFailure, storage.TaskOperationSuperseded:
		decision.Allowed = transition.From == storage.TaskOperationFailed && !transition.AcceptedFailure && !transition.Superseded
		decision.AcceptFailure = decision.Allowed && transition.To == storage.TaskOperationAcceptedFailure
		decision.Supersede = decision.Allowed && transition.To == storage.TaskOperationSuperseded
	}
	decision.ResumeTask = decision.Allowed && !transition.UnknownEffect && transition.TaskStopReason != storage.RunStopScopeChanged
	return decision
}
