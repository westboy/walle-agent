package workitem

import (
	"strings"

	"walle-agent/internal/storage"
)

// RecoveryKind is the runtime recovery situation derived from durable task facts.
type RecoveryKind string

const (
	RecoveryNone              RecoveryKind = "none"
	RecoveryActive            RecoveryKind = "active"
	RecoveryContinueWork      RecoveryKind = "continue_work"
	RecoveryFinishResult      RecoveryKind = "finish_result"
	RecoveryReviewOperations  RecoveryKind = "review_operations"
	RecoveryVerifyWrite       RecoveryKind = "verify_write"
	RecoveryRecheckWorkspace  RecoveryKind = "recheck_workspace"
	RecoveryFixConfiguration  RecoveryKind = "fix_configuration"
	RecoveryBindWorkspace     RecoveryKind = "bind_workspace"
	RecoveryInspectFailure    RecoveryKind = "inspect_failure"
	RecoveryRetryFinalization RecoveryKind = "retry_finalization"
	RecoveryRetryLater        RecoveryKind = "retry_later"
	RecoveryAwaitPlan         RecoveryKind = "await_plan"
	RecoveryAwaitAcceptance   RecoveryKind = "await_acceptance"
	RecoveryViewGoal          RecoveryKind = "view_goal"
)

// TaskAction is a machine-readable action offered by the recovery projection.
type TaskAction string

const (
	TaskActionContinue      TaskAction = "continue"
	TaskActionSupplement    TaskAction = "supplement"
	TaskActionReview        TaskAction = "review"
	TaskActionRecheck       TaskAction = "recheck"
	TaskActionRetrySync     TaskAction = "retry_sync"
	TaskActionBindWorkspace TaskAction = "bind_workspace"
	TaskActionViewRun       TaskAction = "view_run"
	TaskActionViewPlan      TaskAction = "view_plan"
	TaskActionViewGoal      TaskAction = "view_goal"
	TaskActionOpenSettings  TaskAction = "open_settings"
	TaskActionEnd           TaskAction = "end"
)

// RecoveryProgress is the countable part of a task checklist.
type RecoveryProgress struct {
	Total       int
	Completed   int
	InProgress  int
	Pending     int
	NeedsReview int
}

// RecoveryProjection is computed by the domain layer and consumed by services and UI.
type RecoveryProjection struct {
	Kind             RecoveryKind
	ReasonCode       string
	PrimaryAction    TaskAction
	SecondaryActions []TaskAction
	AllowedActions   []TaskAction
	Progress         RecoveryProgress
}

// ProjectRecovery derives the only recovery actions admitted by current durable facts.
func ProjectRecovery(task *storage.ConversationTask, items []storage.WorkItem, operations []storage.TaskOperation, lastRun *storage.Run) RecoveryProjection {
	return ProjectRecoveryWithReview(task, items, operations, lastRun, nil)
}

// ProjectRecoveryWithReview 使用仓储加载的同一操作政策，避免恢复投影另写一套熔断条件。
func ProjectRecoveryWithReview(task *storage.ConversationTask, items []storage.WorkItem, operations []storage.TaskOperation, lastRun *storage.Run, review *storage.TaskOperationReviewDecision) RecoveryProjection {
	progress := RecoveryProgress{Total: len(items)}
	for _, item := range items {
		if item.NeedsReview {
			progress.NeedsReview++
		}
		switch item.Status {
		case storage.WorkItemCompleted:
			if !item.NeedsReview {
				progress.Completed++
			}
		case storage.WorkItemInProgress:
			progress.InProgress++
		default:
			progress.Pending++
		}
	}
	projection := RecoveryProjection{Progress: progress}
	if task == nil {
		projection.Kind = RecoveryNone
		return projection
	}
	if lastRun != nil && strings.TrimSpace(lastRun.FailureCode) != "" {
		projection.ReasonCode = lastRun.FailureCode
	} else {
		projection.ReasonCode = string(task.StopReason)
	}
	if lastRun != nil && lastRun.FinalizationPending {
		code := lastRun.FinalizationFailureCode
		if code == "" {
			code = storage.RunFailureTerminalPersistence
		}
		projection.ReasonCode = string(code)
		projection.Kind = RecoveryRetryFinalization
		projection.PrimaryAction = TaskActionRetrySync
		projection.AllowedActions = []TaskAction{TaskActionRetrySync, TaskActionViewRun, TaskActionEnd}
		return projection
	}
	if task.ActiveRunID != "" || task.State == storage.ConversationTaskPending || task.State == storage.ConversationTaskRunning || task.State == storage.ConversationTaskWaitingApproval {
		projection.Kind = RecoveryActive
		projection.PrimaryAction = TaskActionViewRun
		projection.AllowedActions = []TaskAction{TaskActionViewRun}
		return projection
	}
	if task.State == storage.ConversationTaskCompleted || task.State == storage.ConversationTaskEnded {
		projection.Kind = RecoveryNone
		projection.PrimaryAction = TaskActionViewRun
		projection.AllowedActions = []TaskAction{TaskActionViewRun}
		return projection
	}
	if task.Source == storage.ConversationTaskSourcePlan {
		projection.Kind = RecoveryAwaitPlan
		projection.PrimaryAction = TaskActionViewPlan
		projection.AllowedActions = []TaskAction{TaskActionViewPlan, TaskActionViewRun}
		return projection
	}
	if task.Source == storage.ConversationTaskSourceGoal {
		if task.State == storage.ConversationTaskAwaitingAcceptance {
			projection.Kind = RecoveryAwaitAcceptance
		} else {
			projection.Kind = RecoveryViewGoal
		}
		projection.PrimaryAction = TaskActionViewGoal
		projection.AllowedActions = []TaskAction{TaskActionViewGoal, TaskActionViewRun}
		return projection
	}
	if task.State == storage.ConversationTaskNeedsReview {
		if task.StopReason == storage.RunStopScopeChanged {
			projection.Kind = RecoveryRecheckWorkspace
			projection.PrimaryAction = TaskActionRecheck
			projection.AllowedActions = []TaskAction{TaskActionRecheck, TaskActionViewRun, TaskActionEnd}
			return projection
		}
		if hasReviewRequiredUnknown(operations) {
			projection.Kind = RecoveryReviewOperations
			projection.PrimaryAction = TaskActionReview
			projection.AllowedActions = []TaskAction{TaskActionReview, TaskActionViewRun, TaskActionEnd}
			return projection
		}
	}
	if projection.ReasonCode == string(storage.RunStopWorkspaceUnbound) {
		projection.Kind = RecoveryBindWorkspace
		projection.PrimaryAction = TaskActionBindWorkspace
		projection.SecondaryActions = []TaskAction{TaskActionSupplement}
		projection.AllowedActions = []TaskAction{TaskActionBindWorkspace, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}
		return projection
	}
	if projection.ReasonCode == string(storage.RunStopCapabilityUnavailable) {
		projection.Kind = RecoveryFixConfiguration
		projection.PrimaryAction = TaskActionOpenSettings
		projection.SecondaryActions = []TaskAction{TaskActionSupplement}
		projection.AllowedActions = []TaskAction{TaskActionOpenSettings, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}
		return projection
	}
	for _, op := range operations {
		if needsWriteDecision(op) && op.ConflictVersion != "" {
			projection.Kind = RecoveryReviewOperations
			projection.PrimaryAction = TaskActionReview
			projection.ReasonCode = string(storage.RunFailureWriteConflict)
			projection.AllowedActions = []TaskAction{TaskActionReview, TaskActionViewRun, TaskActionEnd}
			return projection
		}
	}
	if review != nil && review.CircuitBreaker != "" {
		projection.Kind = RecoveryInspectFailure
		projection.PrimaryAction = TaskActionViewRun
		projection.ReasonCode = string(review.CircuitBreaker)
		projection.AllowedActions = []TaskAction{TaskActionViewRun, TaskActionEnd}
		if review.AllowSupplement {
			projection.SecondaryActions = []TaskAction{TaskActionSupplement}
			projection.AllowedActions = []TaskAction{TaskActionViewRun, TaskActionSupplement, TaskActionEnd}
		}
		return projection
	}
	if projection.ReasonCode == string(storage.RunFailureWriteConflict) {
		projection.ReasonCode = ""
	}
	if emptySuccessfulTaskSettled(task, progress.Total, operations, lastRun) {
		projection.Kind = RecoveryNone
		projection.PrimaryAction = TaskActionViewRun
		projection.AllowedActions = []TaskAction{TaskActionViewRun}
		return projection
	}
	if progress.Total == 0 && successfulFileWriteNeedsCompletion(task, operations, lastRun) {
		projection.Kind = RecoveryFinishResult
		projection.PrimaryAction = TaskActionContinue
		projection.SecondaryActions = []TaskAction{TaskActionSupplement}
		projection.AllowedActions = []TaskAction{TaskActionContinue, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}
		return projection
	}
	switch storage.RunFailureCode(projection.ReasonCode) {
	case storage.RunFailureModelRouteChanged:
		// 模型路由失效多因供应商停用或端点配置变更：主入口仍可直接继续（沿用输入框当前模型），并提供检查模型配置入口。
		projection.Kind = RecoveryContinueWork
		projection.PrimaryAction = TaskActionContinue
		projection.SecondaryActions = []TaskAction{TaskActionOpenSettings, TaskActionSupplement}
		projection.AllowedActions = []TaskAction{TaskActionContinue, TaskActionOpenSettings, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}
		return projection
	case storage.RunFailureProviderAuth, storage.RunFailureProviderQuota, storage.RunFailureInvalidRequest, storage.RunFailureModelNotFound, storage.RunFailureProviderTLS:
		projection.Kind = RecoveryFixConfiguration
		projection.PrimaryAction = TaskActionOpenSettings
		projection.AllowedActions = []TaskAction{TaskActionOpenSettings, TaskActionViewRun, TaskActionEnd}
		return projection
	case storage.RunFailureInternal, storage.RunFailureUsagePersistence, storage.RunFailureToolBatchFailed, storage.RunFailureOperationEvidence,
		storage.RunFailureOperationEvidenceNotStarted, storage.RunFailureOperationEvidenceUnconfirmed,
		storage.RunFailureWriteRejectedRepeated, storage.RunFailureOperationFailedRepeated:
		projection.Kind = RecoveryInspectFailure
		projection.PrimaryAction = TaskActionViewRun
		projection.AllowedActions = []TaskAction{TaskActionViewRun, TaskActionEnd}
		if !hasPossibleSideEffects(operations) {
			projection.SecondaryActions = []TaskAction{TaskActionSupplement}
			projection.AllowedActions = []TaskAction{TaskActionViewRun, TaskActionSupplement, TaskActionEnd}
		}
		return projection
	}
	if progress.Completed == progress.Total && progress.Total > 0 {
		projection.Kind = RecoveryFinishResult
	} else {
		switch storage.RunFailureCode(projection.ReasonCode) {
		case storage.RunFailureProviderRateLimit, storage.RunFailureProviderTimeout, storage.RunFailureProviderNetwork, storage.RunFailureProviderServer:
			projection.Kind = RecoveryRetryLater
		default:
			projection.Kind = RecoveryContinueWork
		}
	}
	projection.PrimaryAction = TaskActionContinue
	projection.SecondaryActions = []TaskAction{TaskActionSupplement}
	projection.AllowedActions = []TaskAction{TaskActionContinue, TaskActionSupplement, TaskActionViewRun, TaskActionEnd}
	return projection
}

func hasPossibleSideEffects(operations []storage.TaskOperation) bool {
	for _, operation := range operations {
		if operation.Superseded || operation.AcceptedFailure || operation.ToolName == "PreToolUse" || operation.ToolName == "PostToolUse" {
			// Hook 执行回执不代表业务目标已被改动，不能让 Hook 失败把恢复卡在只能查看诊断。
			continue
		}
		switch operation.Status {
		case storage.TaskOperationFailed, storage.TaskOperationUnknown:
			if operation.ToolName == "shell_exec" && operation.Status == storage.TaskOperationFailed {
				continue
			}
			if !operation.NotStarted {
				return true
			}
		}
	}
	return false
}

func needsWriteDecision(op storage.TaskOperation) bool {
	return op.ToolName == "file_write" && op.Status == storage.TaskOperationFailed && op.NotStarted && !op.AcceptedFailure && !op.Superseded
}

// IsUnsettledWriteRejection 仅标记用于展示「写入未执行」说明的非冲突写前拒绝。
// 它是展示元数据，不参与完成阻塞，也不再把恢复投影劫持为 verify_write。
func IsUnsettledWriteRejection(op storage.TaskOperation) bool {
	return needsWriteDecision(op) && op.ConflictVersion == ""
}

// OperationResolutions 为每条待处理操作计算允许用户提交的决定。
func OperationResolutions(op storage.TaskOperation) []string {
	if op.Status == storage.TaskOperationUnknown && storage.TaskOperationRequiresReview(op) {
		return []string{string(storage.TaskOperationVerifiedApplied), string(storage.TaskOperationVerifiedNotApplied), string(storage.TaskOperationRetryAuthorized)}
	}
	if op.Status == storage.TaskOperationVerifiedNotApplied && op.ReviewRequired {
		return []string{string(storage.TaskOperationRetryAuthorized), string(storage.TaskOperationNoRetryRequired)}
	}
	if !needsWriteDecision(op) {
		return nil
	}
	if op.ConflictVersion == "unverified" {
		return []string{string(storage.TaskOperationAcceptedFailure)}
	}
	if op.ConflictVersion != "" {
		return []string{string(storage.TaskOperationAcceptedFailure), string(storage.TaskOperationRetryAuthorized)}
	}
	return nil
}

func hasReviewRequiredUnknown(operations []storage.TaskOperation) bool {
	for _, operation := range operations {
		if (operation.Status == storage.TaskOperationUnknown || operation.Status == storage.TaskOperationPending) &&
			storage.TaskOperationRequiresReview(operation) {
			return true
		}
	}
	return false
}

func successfulFileWriteNeedsCompletion(task *storage.ConversationTask, operations []storage.TaskOperation, lastRun *storage.Run) bool {
	if task.State != storage.ConversationTaskReady || task.StopReason != "" || task.LatestRunID == "" ||
		lastRun == nil || lastRun.ID != task.LatestRunID || lastRun.ConversationTaskID != task.ID ||
		lastRun.Status != storage.RunDone || lastRun.StopReason != "" || strings.TrimSpace(lastRun.FailureCode) != "" {
		return false
	}
	for _, operation := range operations {
		if operation.Superseded || operation.ToolName != "file_write" {
			continue
		}
		if operation.Status == storage.TaskOperationSucceeded || operation.Status == storage.TaskOperationVerifiedApplied {
			return true
		}
	}
	return false
}

func emptySuccessfulTaskSettled(task *storage.ConversationTask, total int, operations []storage.TaskOperation, lastRun *storage.Run) bool {
	if total != 0 || task.State != storage.ConversationTaskReady || task.StopReason != "" || task.LatestRunID == "" ||
		lastRun == nil || lastRun.ID != task.LatestRunID || lastRun.ConversationTaskID != task.ID ||
		lastRun.Status != storage.RunDone || lastRun.StopReason != "" || strings.TrimSpace(lastRun.FailureCode) != "" {
		return false
	}
	for _, operation := range operations {
		if operation.Superseded {
			continue
		}
		if operation.ToolName == "file_write" &&
			(operation.Status == storage.TaskOperationSucceeded || operation.Status == storage.TaskOperationVerifiedApplied) {
			return false
		}
		switch operation.Status {
		case storage.TaskOperationRetryAuthorized, storage.TaskOperationVerifiedNotApplied:
			return false
		case storage.TaskOperationFailed:
			if operation.ConflictVersion != "" || !operation.NotStarted {
				// 写冲突与已实际尝试执行的失败仍保留 continue 恢复入口；纯 NotStarted 写前拒绝不劫持已 done 空任务投影。
				return false
			}
		case storage.TaskOperationPending, storage.TaskOperationUnknown:
			if storage.TaskOperationRequiresReview(operation) {
				return false
			}
		}
	}
	return true
}
