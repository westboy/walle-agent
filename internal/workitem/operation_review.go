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

const taskOperationCircuitBlocker = "当前执行中同一操作连续三次失败且之后没有可核实进展，已停止自动推进。请根据已有诊断调整后续方案；后续验证或工作推进成功会自动解除该暂停，未解除前请勿重复提交 TaskComplete。"

// DecideTaskOperationReview 统一判定未决操作是否阻塞完成、恢复或下一次模型派发。
func DecideTaskOperationReview(facts storage.TaskOperationReviewFacts) storage.TaskOperationReviewDecision {
	if decision, blocked := taskOperationReviewBlock(facts); blocked {
		return decision
	}

	decision := storage.TaskOperationReviewDecision{Settled: true}
	hasWriteConflict := false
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
				hasWriteConflict = true
				continue
			}
			// 非写冲突已知失败（含 file_write 写前拒绝、Shell 非零退出、普通工具失败）已作为工具结果交模型处理，
			// 只保留审计事实（HasKnownFailures），不设置完成 Blocker，也不单独把 Settled 置为 false。
			decision.HasKnownFailures = true
		}
	}
	if hasWriteConflict {
		decision.Settled = false
		decision.RecoveryKind = "review_operations"
		decision.ReasonCode = string(storage.RunFailureWriteConflict)
		decision.FailureCode = storage.RunFailureWriteConflict
		decision.Blocker = "仍有写冲突未自动结算；可读取当前版本后进行局部重放，或在不影响交付时统一接受失败"
	}

	if code, allowSupplement, blocked := taskOperationCircuitBreaker(facts); blocked {
		return storage.TaskOperationReviewDecision{
			Settled: false, Blocker: taskOperationCircuitBlocker, DispatchBlocked: true, AllowSupplement: allowSupplement,
			HasKnownFailures: decision.HasKnownFailures,
			RecoveryKind:     "inspect_failure", ReasonCode: string(code), FailureCode: code, CircuitBreaker: code,
		}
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
		}
	}
	return storage.TaskOperationReviewDecision{}, false
}

type circuitEventKind uint8

const (
	circuitFailure circuitEventKind = iota
	circuitProgress
	circuitKeySettled
)

type circuitEvent struct {
	kind           circuitEventKind
	key            string
	runID          string
	writeRejection bool
	revision       int64
	createdAt      time.Time
	operationID    string
	decision       string
}

func normalizeCircuitKey(key string) string {
	return strings.ToLower(strings.TrimSpace(key))
}

func taskOperationCircuitBreaker(facts storage.TaskOperationReviewFacts) (storage.RunFailureCode, bool, bool) {
	if facts.CurrentRunID == "" {
		return storage.RunFailureNone, false, false
	}
	operationsByID := make(map[string]storage.TaskOperation, len(facts.Operations))
	for _, operation := range facts.Operations {
		operationsByID[operation.ID] = operation
	}
	attemptsByID := make(map[string]storage.TaskOperationAttemptFact, len(facts.Attempts))
	for _, attempt := range facts.Attempts {
		attemptsByID[attempt.ID] = attempt
	}

	events := make([]circuitEvent, 0, len(facts.Resolutions))
	seen := make(map[string]bool, len(facts.Resolutions))
	for _, resolution := range facts.Resolutions {
		switch storage.TaskOperationStatus(resolution.Decision) {
		case storage.TaskOperationFailed, storage.TaskOperationSucceeded, storage.TaskOperationVerifiedApplied:
		default:
			continue
		}
		operation, ok := operationsByID[resolution.OperationID]
		if !ok {
			continue
		}
		var attempt *storage.TaskOperationAttemptFact
		if resolution.AttemptID != "" {
			if found, ok := attemptsByID[resolution.AttemptID]; ok && found.OperationID == resolution.OperationID {
				attempt = &found
			}
		} else if resolution.TaskRevision == operation.ResultRevision {
			if found, ok := attemptsByID[operation.AttemptID]; ok && found.OperationID == resolution.OperationID && found.TaskRevision < resolution.TaskRevision {
				attempt = &found
			}
		}
		if attempt == nil {
			continue
		}
		identity := "outcome\x00" + attempt.ID + "\x00" + resolution.Decision
		if seen[identity] {
			continue
		}
		seen[identity] = true
		key := normalizeCircuitKey(operation.OperationKey)
		if resolution.Decision == string(storage.TaskOperationFailed) {
			events = append(events, circuitEvent{
				kind: circuitFailure, key: key, runID: attempt.RunID,
				writeRejection: operation.ToolName == "file_write" && attempt.NotStarted && attempt.ConflictVersion == "",
				revision:       resolution.TaskRevision, createdAt: resolution.CreatedAt,
				operationID: operation.ID, decision: resolution.Decision,
			})
		} else {
			events = append(events, circuitEvent{
				kind: circuitProgress, key: key, revision: resolution.TaskRevision, createdAt: resolution.CreatedAt,
				operationID: operation.ID, decision: resolution.Decision,
			})
		}
	}

	for _, resolution := range facts.Resolutions {
		switch storage.TaskOperationStatus(resolution.Decision) {
		case storage.TaskOperationAcceptedFailure, storage.TaskOperationSuperseded, taskOperationCorrected:
		default:
			continue
		}
		operation, ok := operationsByID[resolution.OperationID]
		if !ok {
			continue
		}
		key := normalizeCircuitKey(operation.OperationKey)
		if key == "" {
			continue
		}
		identity := "settle\x00" + resolution.OperationID + "\x00" + strconv.FormatInt(resolution.TaskRevision, 10) + "\x00" + resolution.Decision
		if seen[identity] {
			continue
		}
		seen[identity] = true
		events = append(events, circuitEvent{
			kind: circuitKeySettled, key: key, revision: resolution.TaskRevision, createdAt: resolution.CreatedAt,
			operationID: resolution.OperationID, decision: resolution.Decision,
		})
	}

	itemRevisions := append([]storage.TaskItemProgressFact(nil), facts.ItemRevisions...)
	sort.SliceStable(itemRevisions, func(i, j int) bool {
		if itemRevisions[i].Revision != itemRevisions[j].Revision {
			return itemRevisions[i].Revision < itemRevisions[j].Revision
		}
		return itemRevisions[i].ItemID < itemRevisions[j].ItemID
	})
	checklistSeen := false
	lastStatus := make(map[string]string, len(itemRevisions))
	for _, row := range itemRevisions {
		if !checklistSeen && !row.Deleted {
			checklistSeen = true
			events = append(events, circuitEvent{
				kind: circuitProgress, revision: row.Revision, operationID: row.ItemID, decision: "item_checklist_created",
			})
		}
		if row.Deleted {
			delete(lastStatus, row.ItemID)
			continue
		}
		previous, existed := lastStatus[row.ItemID]
		// completed → in_progress 属于状态回退，不算可核实进展，不能清零同键失败计数。
		movedForward := (row.Status == string(storage.WorkItemInProgress) && previous != string(storage.WorkItemCompleted)) ||
			row.Status == string(storage.WorkItemCompleted)
		if existed && previous != row.Status && movedForward {
			events = append(events, circuitEvent{
				kind: circuitProgress, revision: row.Revision, operationID: row.ItemID, decision: "item_status",
			})
		}
		lastStatus[row.ItemID] = row.Status
	}

	sort.SliceStable(events, func(i, j int) bool {
		if events[i].revision != events[j].revision {
			return events[i].revision < events[j].revision
		}
		if !events[i].createdAt.Equal(events[j].createdAt) {
			return events[i].createdAt.Before(events[j].createdAt)
		}
		if events[i].kind != events[j].kind {
			return events[i].kind < events[j].kind
		}
		if events[i].operationID != events[j].operationID {
			return events[i].operationID < events[j].operationID
		}
		return events[i].decision < events[j].decision
	})

	type streak struct {
		failures int
		allWrite bool
	}
	streaks := make(map[string]streak)
	for _, event := range events {
		switch event.kind {
		case circuitProgress:
			for key := range streaks {
				delete(streaks, key)
			}
		case circuitKeySettled:
			delete(streaks, event.key)
		case circuitFailure:
			if event.runID != facts.CurrentRunID {
				continue
			}
			current, exists := streaks[event.key]
			if !exists {
				current.allWrite = true
			}
			current.failures++
			current.allWrite = current.allWrite && event.writeRejection
			streaks[event.key] = current
		}
	}

	generalHit, writeHit := false, false
	for _, current := range streaks {
		if current.failures < taskOperationFailureThreshold {
			continue
		}
		if current.allWrite {
			writeHit = true
		} else {
			generalHit = true
		}
	}
	if generalHit {
		return storage.RunFailureOperationFailedRepeated, true, true
	}
	if writeHit {
		return storage.RunFailureWriteRejectedRepeated, true, true
	}
	return storage.RunFailureNone, false, false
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
