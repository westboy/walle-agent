package workitem

import "walle-agent/internal/storage"

// DecideTaskTerminal 根据一次尝试和事务内证据决定任务终态，不读取或修改存储。
func DecideTaskTerminal(facts storage.TaskTerminalFacts) storage.TaskTerminalDecision {
	if !facts.TaskLinked && (!facts.CanAdopt || !canAdoptTaskAtStop(facts.StopReason)) {
		return storage.TaskTerminalDecision{}
	}
	stop := facts.StopReason
	decision := storage.TaskTerminalDecision{State: storage.ConversationTaskReady, StopReason: stop}
	switch {
	case stop == storage.RunStopScopeChanged:
		// 目录变化优先于未知副作用：主目录身份失效必须先按 scope_changed 复核目录边界。
		decision.State = storage.ConversationTaskNeedsReview
		decision.StopReason = storage.RunStopScopeChanged
		decision.ClearBaseline = true
	case facts.CheckpointScopeChanged:
		// Run 已真实完成（status=done、stop_reason=''、failure_code=''），仅终态检查发现主目录身份变化：
		// 任务单独进 scope_changed 复核，不清除已验证基线供现场比对（§5.7）。
		decision.State = storage.ConversationTaskNeedsReview
		decision.StopReason = storage.RunStopScopeChanged
		decision.ClearBaseline = false
	case facts.UnknownEffect:
		decision.State = storage.ConversationTaskNeedsReview
		decision.StopReason = storage.RunStopUnknownEffect
		decision.ClearBaseline = true
	case stop == storage.RunStopWriteConflict:
		decision.State = storage.ConversationTaskNeedsReview
	case facts.OperationReview != nil && facts.OperationReview.CircuitBreaker != "":
		// 原生迭代上限或成功收尾可能先于自定义钩子返回；终态必须再次读取已提交事实。
		decision.State = storage.ConversationTaskReady
		decision.StopReason = storage.RunStopNoProgress
	case facts.CheckpointUnavailable:
		// 终态检查点临时捕获失败：不改 Run 的 status/failure_code/stop_reason（由仓储输入保证），
		// 任务落可继续的原停因且不借旧候选完成、不清除已验证基线（§5.7）。
		decision.State = storage.ConversationTaskReady
		decision.StopReason = stop
		decision.ClearBaseline = false
	case completionBlockingFailure(facts.FailureCode):
		// 证据、计量、工具批次和内部错误即使已有候选，也必须先核实真实操作状态。
		decision.State = storage.ConversationTaskReady
		decision.StopReason = stop
	case facts.RunSource == storage.RunSourcePlanGeneration && facts.RunStatus == storage.RunDone:
		decision.State = storage.ConversationTaskAwaitingPlan
	case (facts.RunStatus == storage.RunDone || facts.RunStatus == storage.RunFailed) && facts.CompletionRecorded && facts.CompletionEvidenceReady && !facts.CompletionEvidenceInvalid &&
		(facts.TaskSource == storage.ConversationTaskSourceChat || facts.TaskSource == storage.ConversationTaskSourceLegacy):
		decision.State = storage.ConversationTaskCompleted
		decision.StopReason = ""
	case facts.RunStatus == storage.RunDone && stop == "" && facts.FailureCode == "" && facts.ChecklistEmpty && facts.OperationsSettled && !facts.HasSuccessfulFileWrite && !facts.CompletionRecorded &&
		(facts.TaskSource == storage.ConversationTaskSourceChat || facts.TaskSource == storage.ConversationTaskSourceLegacy):
		// 空清单通常只是副作用记账任务；没有显式完成证据或真实文件交付时结束记账，不把它伪装成已完成或待继续。
		decision.State = storage.ConversationTaskEnded
	}
	return decision
}

func completionBlockingFailure(code storage.RunFailureCode) bool {
	if code == "" {
		return false
	}
	switch code {
	case storage.RunFailureProviderRateLimit, storage.RunFailureProviderTimeout,
		storage.RunFailureProviderNetwork, storage.RunFailureProviderServer,
		storage.RunFailureContextWindow, storage.RunFailureContextSummary,
		storage.RunFailureIterationLimit, storage.RunFailureNoProgress:
		// 仅在完成候选、工作项、操作和交付均通过终态复核时，才可确认最终答复失败前的工作已完成。
		return false
	default:
		return true
	}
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
		decision.Allowed = transition.From == storage.TaskOperationUnknown && transition.ReviewRequired
	case storage.TaskOperationRetryAuthorized:
		decision.Allowed = transition.From == storage.TaskOperationUnknown && transition.ReviewRequired ||
			transition.From == storage.TaskOperationVerifiedNotApplied && transition.ReviewRequired ||
			transition.From == storage.TaskOperationFailed && transition.NotStarted && transition.ConflictVersion != "" && transition.ConflictVersion != "unverified"
	case storage.TaskOperationNoRetryRequired:
		decision.Allowed = transition.From == storage.TaskOperationVerifiedNotApplied && transition.ReviewRequired
	case storage.TaskOperationAcceptedFailure:
		// unverified 冲突同样允许用户显式接受本次失败以解除死锁；防盲写底线由 RetryAuthorized 继续拒绝 unverified 保证。
		decision.Allowed = transition.From == storage.TaskOperationFailed && transition.NotStarted &&
			transition.ConflictVersion != "" && !transition.AcceptedFailure && !transition.Superseded
		decision.AcceptFailure = decision.Allowed
	case storage.TaskOperationSuperseded:
		// 技术替代由模型证据或系统自动结算完成，用户入口不裁决普通失败。
		decision.Allowed = false
	}
	decision.ResumeTask = decision.Allowed && !transition.UnknownEffect && transition.TaskStopReason != storage.RunStopScopeChanged
	return decision
}
