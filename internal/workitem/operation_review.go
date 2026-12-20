package workitem

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"walle-agent/internal/storage"
)

const taskOperationFailureThreshold = 3
const taskOperationCorrected = storage.TaskOperationStatus("corrected")

// DecideTaskOperationReview 统一判定未决操作是否阻塞完成、恢复或下一次模型派发。
func DecideTaskOperationReview(facts storage.TaskOperationReviewFacts) storage.TaskOperationReviewDecision {
	if decision, blocked := taskOperationReviewBlock(facts); blocked {
		return decision
	}
	if code, allowSupplement, blocked := taskOperationCircuitBreaker(facts); blocked {
		return storage.TaskOperationReviewDecision{
			Settled: false, DispatchBlocked: true, AllowSupplement: allowSupplement,
			RecoveryKind: "inspect_failure", ReasonCode: string(code), FailureCode: code, CircuitBreaker: code,
			Blocker: "同一操作连续三次失败，已停止自动执行。请查看执行诊断，不要重复提交完成或重放操作",
		}
	}

	decision := storage.TaskOperationReviewDecision{Settled: true}
	var failedShell []string
	hasWriteRejection := false
	for _, operation := range facts.Operations {
		if operation.Superseded || operation.AcceptedFailure || hasOperationRetry(facts.Operations, operation.ID) {
			continue
		}
		switch operation.Status {
		case storage.TaskOperationRetryAuthorized:
			code := storage.RunFailureOperationUnknown
			if operation.ConflictVersion != "" {
				code = storage.RunFailureWriteConflict
			}
			decision.Settled = false
			decision.RecoveryKind = "review_operations"
			decision.ReasonCode = string(code)
			decision.FailureCode = code
			decision.Blocker = "已有一次重试授权尚未消费，请继续完成该次重试或重新核对"
		case storage.TaskOperationFailed:
			if operation.ConflictVersion != "" {
				continue
			}
			if operation.ToolName == "file_write" && operation.NotStarted {
				hasWriteRejection = true
			}
			if operation.ToolName == "shell_exec" {
				failedShell = append(failedShell, operation.ID)
				continue
			}
			decision.Settled = false
			decision.Blocker = "仍有未解决的操作，请核对结果，勿重复提交完成或重放操作"
		}
	}
	if hasWriteRejection {
		decision.RecoveryKind = "verify_write"
		decision.ReasonCode = "write_rejected"
	}
	if len(failedShell) > 0 {
		decision.Settled = false
		decision.Blocker = "尚有失败的命令，操作 ID 为 " + strings.Join(failedShell, ", ") + "。仅在已通过后续操作替代并验证时，重新调用 TaskComplete，在 supersededOperationIds 数组列出已替代的 ID 并在 evidence 中说明依据。否则说明阻塞并停止"
	}
	return decision
}

func taskOperationReviewBlock(facts storage.TaskOperationReviewFacts) (storage.TaskOperationReviewDecision, bool) {
	for _, operation := range facts.Operations {
		if operation.Superseded || operation.AcceptedFailure || hasOperationRetry(facts.Operations, operation.ID) {
			continue
		}
		switch operation.Status {
		case storage.TaskOperationPending:
			return storage.TaskOperationReviewDecision{
				Settled: false, DispatchBlocked: true, RecoveryKind: "review_operations",
				ReasonCode: string(storage.RunFailureOperationUnknown), FailureCode: storage.RunFailureOperationUnknown,
				Blocker: "仍有未完成的操作登记，请等待实际回执后再继续",
			}, true
		case storage.TaskOperationUnknown:
			if operation.ReviewRequired {
				return storage.TaskOperationReviewDecision{
					Settled: false, DispatchBlocked: true, RecoveryKind: "review_operations",
					ReasonCode: string(storage.RunFailureOperationUnknown), FailureCode: storage.RunFailureOperationUnknown,
					Blocker: "仍有高风险操作结果无法确认，请先核对结果，勿重复执行",
				}, true
			}
		case storage.TaskOperationVerifiedNotApplied:
			if operation.ReviewRequired && !hasNoRetryRequiredResolution(facts.Resolutions, operation.ID) {
				return storage.TaskOperationReviewDecision{
					Settled: false, DispatchBlocked: true, RecoveryKind: "review_operations",
					ReasonCode: string(storage.RunFailureOperationUnknown), FailureCode: storage.RunFailureOperationUnknown,
					Blocker: "高风险操作已核实未生效，请明确允许重试一次或无需重做",
				}, true
			}
		case storage.TaskOperationFailed:
			if operation.ConflictVersion != "" {
				return storage.TaskOperationReviewDecision{
					Settled: false, DispatchBlocked: true, RecoveryKind: "review_operations",
					ReasonCode: string(storage.RunFailureWriteConflict), FailureCode: storage.RunFailureWriteConflict,
					Blocker: "文件写入存在版本冲突，请核对当前文件后决定接受失败或重试一次",
				}, true
			}
		}
	}
	return storage.TaskOperationReviewDecision{}, false
}

type taskOperationReviewEvent struct {
	OperationID     string
	Decision        string
	AttemptID       string
	Revision        int64
	CreatedAt       time.Time
	Operation       storage.TaskOperation
	ConflictVersion string
	NotStarted      bool
}

func taskOperationCircuitBreaker(facts storage.TaskOperationReviewFacts) (storage.RunFailureCode, bool, bool) {
	result := taskOperationCircuitBreakerForOperation(facts, "")
	return result.Code, result.AllowSupplement, result.Blocked
}

// CheckTaskOperationCircuit 只判断指定规范化操作键是否已进入同键熔断。
// 返回值中的操作 ID 用于给模型提供显式结算/替代入口，不代表本次调用已执行。
func CheckTaskOperationCircuit(facts storage.TaskOperationReviewFacts, operationKey string) (storage.RunFailureCode, []string) {
	result := taskOperationCircuitBreakerForOperation(facts, operationKey)
	if !result.Blocked {
		return storage.RunFailureNone, nil
	}
	return result.Code, result.OperationIDs
}

type taskOperationCircuitResult struct {
	Code            storage.RunFailureCode
	AllowSupplement bool
	Blocked         bool
	OperationIDs    []string
}

func taskOperationCircuitBreakerForOperation(facts storage.TaskOperationReviewFacts, onlyOperationKey string) taskOperationCircuitResult {
	operations := make(map[string]storage.TaskOperation, len(facts.Operations))
	for _, operation := range facts.Operations {
		operations[operation.ID] = operation
	}
	attempts := make(map[string]storage.TaskOperationAttemptFact, len(facts.Attempts))
	for _, attempt := range facts.Attempts {
		attempts[attempt.ID] = attempt
	}
	events := make([]taskOperationReviewEvent, 0, len(facts.Resolutions))
	seen := make(map[string]bool, len(facts.Resolutions))
	for _, resolution := range facts.Resolutions {
		operation, ok := operations[resolution.OperationID]
		if !ok || strings.TrimSpace(operation.OperationKey) == "" {
			continue
		}
		switch storage.TaskOperationStatus(resolution.Decision) {
		case storage.TaskOperationFailed, storage.TaskOperationSucceeded, storage.TaskOperationVerifiedApplied,
			storage.TaskOperationAcceptedFailure, storage.TaskOperationSuperseded, taskOperationCorrected:
		default:
			continue
		}

		attemptID := resolution.AttemptID
		if attemptID == "" && resolution.TaskRevision == operation.ResultRevision &&
			(resolution.Decision == string(storage.TaskOperationFailed) || resolution.Decision == string(storage.TaskOperationSucceeded)) {
			attemptID = operation.AttemptID
		}
		event := taskOperationReviewEvent{
			OperationID: operation.ID, Decision: resolution.Decision, AttemptID: attemptID,
			Revision: resolution.TaskRevision, CreatedAt: resolution.CreatedAt, Operation: operation,
			ConflictVersion: operation.ConflictVersion, NotStarted: operation.NotStarted,
		}
		if attemptID != "" {
			attempt, ok := attempts[attemptID]
			if !ok || attempt.OperationID != operation.ID {
				continue
			}
			event.ConflictVersion = attempt.ConflictVersion
			event.NotStarted = attempt.NotStarted
		} else if resolution.Decision == string(storage.TaskOperationFailed) || resolution.Decision == string(storage.TaskOperationSucceeded) {
			// 旧数据没有 attempt 关联时，不能用当前行状态推测历史结果。
			continue
		}

		identity := attemptID + "\x00" + resolution.Decision
		if identity == "\x00" {
			identity = operation.ID + "\x00" + strconv.FormatInt(resolution.TaskRevision, 10) + "\x00" + resolution.Decision
		}
		if seen[identity] {
			continue
		}
		seen[identity] = true
		events = append(events, event)
	}
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Revision != events[j].Revision {
			return events[i].Revision < events[j].Revision
		}
		if !events[i].CreatedAt.Equal(events[j].CreatedAt) {
			return events[i].CreatedAt.Before(events[j].CreatedAt)
		}
		if events[i].OperationID != events[j].OperationID {
			return events[i].OperationID < events[j].OperationID
		}
		return events[i].Decision < events[j].Decision
	})

	type streak struct {
		Failures     int
		AllWrite     bool
		OperationIDs []string
	}
	streaks := make(map[string]*streak)
	for _, event := range events {
		key := strings.ToLower(strings.TrimSpace(event.Operation.OperationKey))
		if onlyOperationKey != "" && key != strings.ToLower(strings.TrimSpace(onlyOperationKey)) {
			continue
		}
		current := streaks[key]
		if current == nil {
			current = &streak{AllWrite: true}
			streaks[key] = current
		}
		switch storage.TaskOperationStatus(event.Decision) {
		case storage.TaskOperationFailed:
			current.Failures++
			current.AllWrite = current.AllWrite && event.Operation.ToolName == "file_write" && event.NotStarted && event.ConflictVersion == ""
			if len(current.OperationIDs) == 0 || current.OperationIDs[len(current.OperationIDs)-1] != event.OperationID {
				current.OperationIDs = append(current.OperationIDs, event.OperationID)
			}
		case storage.TaskOperationSucceeded, storage.TaskOperationVerifiedApplied,
			storage.TaskOperationAcceptedFailure, storage.TaskOperationSuperseded, taskOperationCorrected:
			current.Failures = 0
			current.AllWrite = true
			current.OperationIDs = nil
		}
	}

	keys := make([]string, 0, len(streaks))
	for key := range streaks {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	generalHit, writeHit := false, false
	var operationIDs []string
	for _, key := range keys {
		current := streaks[key]
		if current.Failures < taskOperationFailureThreshold {
			continue
		}
		if current.AllWrite {
			writeHit = true
		} else {
			generalHit = true
		}
		operationIDs = append(operationIDs, current.OperationIDs...)
	}
	if generalHit {
		return taskOperationCircuitResult{
			Code: storage.RunFailureOperationFailedRepeated, AllowSupplement: true,
			Blocked: true, OperationIDs: operationIDs,
		}
	}
	if writeHit {
		return taskOperationCircuitResult{
			Code: storage.RunFailureWriteRejectedRepeated, AllowSupplement: true,
			Blocked: true, OperationIDs: operationIDs,
		}
	}
	return taskOperationCircuitResult{}
}

func hasNoRetryRequiredResolution(resolutions []storage.TaskOperationResolutionFact, operationID string) bool {
	for _, resolution := range resolutions {
		if resolution.OperationID == operationID && resolution.Decision == string(storage.TaskOperationNoRetryRequired) {
			return true
		}
	}
	return false
}

func hasOperationRetry(operations []storage.TaskOperation, operationID string) bool {
	for _, operation := range operations {
		if operation.RetryOf == operationID {
			return true
		}
	}
	return false
}
