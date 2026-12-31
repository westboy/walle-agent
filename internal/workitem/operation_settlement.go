package workitem

import (
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"

	"walle-agent/internal/storage"
)

// DecideTaskSettlement 根据事务内事实统一裁决自动替代、显式替代、跨路径纠正和接受失败。
func DecideTaskSettlement(facts storage.TaskSettlementFacts) storage.TaskSettlementDecision {
	request := facts.Request
	rejected := findSettlementOperation(facts.Operations, request.RejectedOperationID)
	if rejected == nil {
		return storage.TaskSettlementDecision{}
	}
	if rejected.TaskID == "" || facts.TaskSource != storage.ConversationTaskSourceChat && facts.TaskSource != storage.ConversationTaskSourceLegacy {
		return storage.TaskSettlementDecision{}
	}
	rejectedResolution := latestSettlementResolution(facts.Resolutions, rejected.ID)
	if rejectedResolution == nil || rejectedResolution.Decision != string(storage.TaskOperationFailed) || rejectedResolution.TaskRevision <= 0 {
		return storage.TaskSettlementDecision{}
	}
	if request.RejectedResultRevision != 0 && request.RejectedResultRevision != rejectedResolution.TaskRevision {
		return storage.TaskSettlementDecision{}
	}
	if !validSettlementAttempt(facts, *rejected, *rejectedResolution) {
		return storage.TaskSettlementDecision{}
	}
	base := storage.TaskSettlementDecision{RejectedResultRevision: rejectedResolution.TaskRevision}

	switch request.Kind {
	case storage.TaskSettlementAcceptFailure:
		if !canAcceptSettlementFailure(facts, *rejected) {
			return storage.TaskSettlementDecision{}
		}
		base.Allowed = true
		return base
	case storage.TaskSettlementAutoSupersede:
		replacement := findSettlementOperation(facts.Operations, request.ReplacementOperationID)
		if rejected.ToolName == "shell_exec" {
			if replacement == nil || !sameShellOperationTarget(*rejected, *replacement) {
				return storage.TaskSettlementDecision{}
			}
			first := firstQualifiedShellSuccess(facts, *rejected, rejectedResolution.TaskRevision)
			if first == nil || first.ID != replacement.ID {
				return storage.TaskSettlementDecision{}
			}
			base.Allowed = true
			base.ReplacementOperationID, base.ReplacementResultRevision = replacement.ID, replacement.ResultRevision
			return base
		}
		if rejected.ConflictVersion != "" {
			if replacement == nil || !sameRebaseTarget(*rejected, *replacement) {
				return storage.TaskSettlementDecision{}
			}
			first := firstQualifiedRebaseSuccess(facts, *rejected, rejectedResolution.TaskRevision)
			if first == nil || first.ID != replacement.ID {
				return storage.TaskSettlementDecision{}
			}
			base.Allowed = true
			base.ReplacementOperationID, base.ReplacementResultRevision = replacement.ID, replacement.ResultRevision
			return base
		}
		if replacement == nil || !sameSettlementTarget(*rejected, *replacement, true) {
			return storage.TaskSettlementDecision{}
		}
		first := firstQualifiedSettlementSuccess(facts, *rejected, rejectedResolution.TaskRevision)
		if first == nil || first.ID != replacement.ID {
			return storage.TaskSettlementDecision{}
		}
		base.Allowed = true
		base.ReplacementOperationID, base.ReplacementResultRevision = replacement.ID, replacement.ResultRevision
		return base
	case storage.TaskSettlementExplicitSupersede:
		if rejected.ToolName == "shell_exec" {
			replacement := latestQualifiedShellSuccess(facts, *rejected, rejectedResolution.TaskRevision)
			if replacement == nil {
				return storage.TaskSettlementDecision{}
			}
			base.Allowed = true
			base.ReplacementOperationID, base.ReplacementResultRevision = replacement.ID, replacement.ResultRevision
			return base
		}
		if !sameSettlementTarget(*rejected, *rejected, true) || rejected.ToolName != "file_write" {
			return storage.TaskSettlementDecision{}
		}
		replacement := latestQualifiedSettlementSuccess(facts, *rejected, rejectedResolution.TaskRevision)
		if replacement == nil {
			return storage.TaskSettlementDecision{}
		}
		base.Allowed = true
		base.ReplacementOperationID, base.ReplacementResultRevision = replacement.ID, replacement.ResultRevision
		return base
	case storage.TaskSettlementCorrect:
		replacement := findSettlementOperation(facts.Operations, request.ReplacementOperationID)
		if replacement == nil || request.ReplacementResultRevision <= 0 ||
			!sameSettlementTarget(*rejected, *replacement, false) {
			return storage.TaskSettlementDecision{}
		}
		replacementResolution := settlementResolutionAt(facts.Resolutions, replacement.ID, request.ReplacementResultRevision)
		if replacementResolution == nil || replacementResolution.Decision != string(storage.TaskOperationSucceeded) ||
			replacement.ResultRevision != request.ReplacementResultRevision || request.ReplacementResultRevision <= rejectedResolution.TaskRevision ||
			!validSettlementAttempt(facts, *replacement, *replacementResolution) {
			return storage.TaskSettlementDecision{}
		}
		if hasNewerSettlementSuccess(facts, *replacement, request.ReplacementResultRevision) {
			return storage.TaskSettlementDecision{}
		}
		base.Allowed = true
		base.ReplacementOperationID, base.ReplacementResultRevision = replacement.ID, replacement.ResultRevision
		return base
	default:
		return storage.TaskSettlementDecision{}
	}
}

func canAcceptSettlementFailure(facts storage.TaskSettlementFacts, operation storage.TaskOperation) bool {
	// 按唯一 operation_id 显式接受单行失败允许 work_item_id 为空；自动/替代配对仍要求非空 work_item_id（见 sameSettlementTarget）。
	if operation.ToolName != "file_write" || operation.Status != storage.TaskOperationFailed || !operation.NotStarted ||
		operation.AcceptedFailure || operation.Superseded || operation.ConflictVersion != "" ||
		operation.Scope == "" || operation.TargetPath == "" {
		return false
	}
	for _, candidate := range facts.Operations {
		if candidate.RetryOf == operation.ID {
			return false
		}
	}
	return true
}

func sameSettlementTarget(rejected, replacement storage.TaskOperation, samePath bool) bool {
	if rejected.ToolName != "file_write" || replacement.ToolName != "file_write" ||
		rejected.Status != storage.TaskOperationFailed || !rejected.NotStarted || rejected.AcceptedFailure || rejected.Superseded ||
		rejected.ConflictVersion != "" || rejected.EvidenceStale || replacement.Status != storage.TaskOperationSucceeded || replacement.EvidenceStale ||
		rejected.WorkItemID == "" || rejected.WorkItemID != replacement.WorkItemID ||
		rejected.Scope == "" || rejected.Scope != replacement.Scope ||
		!localSettlementPath(rejected.TargetPath) || !localSettlementPath(replacement.TargetPath) {
		return false
	}
	if samePath {
		return normalizeSettlementPath(rejected.TargetPath) == normalizeSettlementPath(replacement.TargetPath)
	}
	return normalizeSettlementPath(rejected.TargetPath) != normalizeSettlementPath(replacement.TargetPath)
}

// sameRebaseTarget 只接受对已漂移目标完成唯一 oldText 局部替换的成功回执（或内容已一致的可信 no-op）。
// 写冲突重放证明的是同一文件目标的当前内容缺口已被处理，因此按同任务、同规范化目标路径与同 scope 配对，
// 不要求 work_item_id 非空或相等，避免跨工作项或工作项完成后无法结算；仍禁止全量覆盖和追加清除冲突。
func sameRebaseTarget(rejected, replacement storage.TaskOperation) bool {
	replacementNoOp := operationEvidenceNoOp(replacement)
	if rejected.ToolName != "file_write" || replacement.ToolName != "file_write" ||
		rejected.Status != storage.TaskOperationFailed || !rejected.NotStarted || rejected.AcceptedFailure || rejected.Superseded ||
		rejected.ConflictVersion == "" || rejected.ConflictVersion == "unverified" || rejected.EvidenceStale ||
		replacement.Status != storage.TaskOperationSucceeded || (replacement.KeyVersion != 2 && !replacementNoOp) || replacement.EvidenceStale ||
		rejected.Scope == "" || rejected.Scope != replacement.Scope ||
		!localSettlementPath(rejected.TargetPath) || !localSettlementPath(replacement.TargetPath) {
		return false
	}
	return normalizeSettlementPath(rejected.TargetPath) == normalizeSettlementPath(replacement.TargetPath)
}

func operationEvidenceNoOp(operation storage.TaskOperation) bool {
	var evidence struct {
		NoOp bool `json:"noOp"`
	}
	return json.Unmarshal([]byte(operation.Evidence), &evidence) == nil && evidence.NoOp
}

func firstQualifiedRebaseSuccess(facts storage.TaskSettlementFacts, rejected storage.TaskOperation, after int64) *storage.TaskOperation {
	var selected *storage.TaskOperation
	for _, candidate := range facts.Operations {
		if !sameRebaseTarget(rejected, candidate) || candidate.ResultRevision <= after {
			continue
		}
		resolution := latestSettlementResolution(facts.Resolutions, candidate.ID)
		if resolution == nil || resolution.Decision != string(storage.TaskOperationSucceeded) ||
			resolution.TaskRevision != candidate.ResultRevision || !validSettlementAttempt(facts, candidate, *resolution) {
			continue
		}
		if selected == nil || candidate.ResultRevision < selected.ResultRevision {
			copy := candidate
			selected = &copy
		}
	}
	return selected
}

func firstQualifiedSettlementSuccess(facts storage.TaskSettlementFacts, rejected storage.TaskOperation, after int64) *storage.TaskOperation {
	var selected *storage.TaskOperation
	for _, candidate := range facts.Operations {
		if !qualifiedSettlementSuccess(facts, rejected, candidate, after) {
			continue
		}
		if selected == nil || candidate.ResultRevision < selected.ResultRevision {
			copy := candidate
			selected = &copy
		}
	}
	return selected
}

func latestQualifiedSettlementSuccess(facts storage.TaskSettlementFacts, rejected storage.TaskOperation, after int64) *storage.TaskOperation {
	var selected *storage.TaskOperation
	for _, candidate := range facts.Operations {
		if !qualifiedSettlementSuccess(facts, rejected, candidate, after) {
			continue
		}
		if selected == nil || candidate.ResultRevision > selected.ResultRevision {
			copy := candidate
			selected = &copy
		}
	}
	return selected
}

func qualifiedSettlementSuccess(facts storage.TaskSettlementFacts, rejected, candidate storage.TaskOperation, after int64) bool {
	if candidate.ToolName != "file_write" || candidate.Status != storage.TaskOperationSucceeded || candidate.EvidenceStale ||
		candidate.WorkItemID == "" || candidate.WorkItemID != rejected.WorkItemID || candidate.Scope == "" || candidate.Scope != rejected.Scope ||
		candidate.ResultRevision <= after || normalizeSettlementPath(candidate.TargetPath) != normalizeSettlementPath(rejected.TargetPath) {
		return false
	}
	resolution := latestSettlementResolution(facts.Resolutions, candidate.ID)
	return resolution != nil && resolution.Decision == string(storage.TaskOperationSucceeded) &&
		resolution.TaskRevision == candidate.ResultRevision && validSettlementAttempt(facts, candidate, *resolution)
}

func sameShellOperationTarget(rejected, replacement storage.TaskOperation) bool {
	return rejected.ToolName == "shell_exec" && replacement.ToolName == "shell_exec" &&
		rejected.Status == storage.TaskOperationFailed && !rejected.AcceptedFailure && !rejected.Superseded && !rejected.EvidenceStale &&
		replacement.Status == storage.TaskOperationSucceeded && !replacement.EvidenceStale &&
		strings.TrimSpace(rejected.OperationKey) != "" && rejected.OperationKey == replacement.OperationKey &&
		rejected.WorkItemID != "" && rejected.WorkItemID == replacement.WorkItemID &&
		rejected.Scope != "" && rejected.Scope == replacement.Scope
}

func firstQualifiedShellSuccess(facts storage.TaskSettlementFacts, rejected storage.TaskOperation, after int64) *storage.TaskOperation {
	var selected *storage.TaskOperation
	for _, candidate := range facts.Operations {
		if !sameShellOperationTarget(rejected, candidate) || candidate.ResultRevision <= after {
			continue
		}
		resolution := latestSettlementResolution(facts.Resolutions, candidate.ID)
		if resolution == nil || resolution.Decision != string(storage.TaskOperationSucceeded) ||
			resolution.TaskRevision != candidate.ResultRevision || !validSettlementAttempt(facts, candidate, *resolution) {
			continue
		}
		if selected == nil || candidate.ResultRevision < selected.ResultRevision {
			copy := candidate
			selected = &copy
		}
	}
	return selected
}

func latestQualifiedShellSuccess(facts storage.TaskSettlementFacts, rejected storage.TaskOperation, after int64) *storage.TaskOperation {
	var selected *storage.TaskOperation
	for _, candidate := range facts.Operations {
		if !sameShellOperationTarget(rejected, candidate) || candidate.ResultRevision <= after {
			continue
		}
		resolution := latestSettlementResolution(facts.Resolutions, candidate.ID)
		if resolution == nil || resolution.Decision != string(storage.TaskOperationSucceeded) ||
			resolution.TaskRevision != candidate.ResultRevision || !validSettlementAttempt(facts, candidate, *resolution) {
			continue
		}
		if selected == nil || candidate.ResultRevision > selected.ResultRevision {
			copy := candidate
			selected = &copy
		}
	}
	return selected
}

func hasNewerSettlementSuccess(facts storage.TaskSettlementFacts, replacement storage.TaskOperation, revision int64) bool {
	for _, candidate := range facts.Operations {
		if candidate.ID == replacement.ID || candidate.ToolName != "file_write" || candidate.Status != storage.TaskOperationSucceeded ||
			candidate.WorkItemID != replacement.WorkItemID || candidate.Scope != replacement.Scope || candidate.ResultRevision <= revision ||
			normalizeSettlementPath(candidate.TargetPath) != normalizeSettlementPath(replacement.TargetPath) {
			continue
		}
		resolution := latestSettlementResolution(facts.Resolutions, candidate.ID)
		if resolution != nil && resolution.Decision == string(storage.TaskOperationSucceeded) && validSettlementAttempt(facts, candidate, *resolution) {
			return true
		}
	}
	return false
}

func validSettlementAttempt(facts storage.TaskSettlementFacts, operation storage.TaskOperation, resolution storage.TaskOperationResolutionFact) bool {
	if facts.TaskWorkspaceIdentity == "" || facts.TaskWorkspacePath == "" || operation.Scope != facts.TaskWorkspacePath || resolution.TaskRevision != operation.ResultRevision {
		return false
	}
	attemptID := resolution.AttemptID
	if attemptID == "" {
		attemptID = operation.AttemptID
	}
	for _, attempt := range facts.Attempts {
		if attempt.ID == attemptID && attempt.OperationID == operation.ID && attempt.RunID == operation.RunID &&
			attempt.Scope == operation.Scope && attempt.WorkspaceIdentity == facts.TaskWorkspaceIdentity && attempt.TaskRevision > 0 {
			return true
		}
	}
	return false
}

func findSettlementOperation(operations []storage.TaskOperation, id string) *storage.TaskOperation {
	if id == "" {
		return nil
	}
	for i := range operations {
		if operations[i].ID == id {
			return &operations[i]
		}
	}
	return nil
}

func latestSettlementResolution(resolutions []storage.TaskOperationResolutionFact, operationID string) *storage.TaskOperationResolutionFact {
	var selected *storage.TaskOperationResolutionFact
	for i := range resolutions {
		candidate := &resolutions[i]
		if candidate.OperationID == operationID && (selected == nil || candidate.TaskRevision > selected.TaskRevision ||
			candidate.TaskRevision == selected.TaskRevision && candidate.CreatedAt.After(selected.CreatedAt)) {
			selected = candidate
		}
	}
	return selected
}

func settlementResolutionAt(resolutions []storage.TaskOperationResolutionFact, operationID string, revision int64) *storage.TaskOperationResolutionFact {
	for i := range resolutions {
		if resolutions[i].OperationID == operationID && resolutions[i].TaskRevision == revision {
			return &resolutions[i]
		}
	}
	return nil
}

func localSettlementPath(path string) bool {
	normalized := strings.ReplaceAll(path, "\\", "/")
	return strings.TrimSpace(normalized) != "" && filepath.IsLocal(filepath.Clean(filepath.FromSlash(normalized)))
}

func normalizeSettlementPath(path string) string {
	normalized := strings.ReplaceAll(path, "\\", "/")
	normalized = filepath.ToSlash(filepath.Clean(filepath.FromSlash(normalized)))
	if runtime.GOOS == "windows" {
		return strings.ToLower(normalized)
	}
	return normalized
}
