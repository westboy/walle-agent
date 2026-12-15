package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"walle-agent/internal/plan"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

type taskWorkspaceInspection struct {
	Changes           []storage.TaskWorkspaceChange
	StaleOperationIDs []string
	Checkpoint        storage.TaskCheckpointInput
}

func (e *Engine) inspectTaskWorkspace(ctx context.Context, conversationID, workspace string, facts *storage.TaskResumeFacts) (taskWorkspaceInspection, error) {
	var result taskWorkspaceInspection
	if facts == nil || facts.Task == nil {
		return result, errTaskScopeChanged
	}
	if e.resolver != nil {
		current, err := e.resolver.Resolve(ctx, conversationID)
		if err != nil || current.ProjectID != facts.Task.ProjectID || current.Mode != facts.Task.WorkspaceMode || current.Path != facts.Task.WorkspacePath {
			return result, errTaskScopeChanged
		}
	}
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil || identity != facts.Task.WorkspaceIdentity {
		return result, errTaskScopeChanged
	}
	if workspace == "" {
		if facts.Checkpoint != nil {
			result.Checkpoint = storage.TaskCheckpointInput{
				Step: "workspace_reconciled", Summary: "任务未绑定工作区，无需同步文件基线",
				OperationIDs: facts.Checkpoint.OperationIDs,
			}
		}
		return result, nil
	}
	if facts.Checkpoint == nil {
		return result, errTaskScopeChanged
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return result, fmt.Errorf("%w: %v", errTaskScopeChanged, err)
	}
	defer root.Close()
	seen := make(map[string]bool)
	for i := len(facts.Operations) - 1; i >= 0; i-- {
		operation := facts.Operations[i]
		if operation.EvidenceStale || operation.Status != storage.TaskOperationSucceeded {
			continue
		}
		var receipt tools.EffectEvidence
		if json.Unmarshal([]byte(operation.Evidence), &receipt) != nil || receipt.Path == "" || receipt.SHA256 == "" || !filepath.IsLocal(filepath.FromSlash(receipt.Path)) {
			continue
		}
		key := taskEvidencePathKey(receipt.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		change, matched, err := inspectTaskFile(ctx, root, receipt.Path, receipt.SHA256)
		if err != nil {
			return result, err
		}
		if !matched {
			change.OperationID = operation.ID
			result.Changes = append(result.Changes, change)
			result.StaleOperationIDs = append(result.StaleOperationIDs, operation.ID)
		}
	}
	baseline, digest, baselineJSON, err := captureTaskBaseline(ctx, workspace, facts.Checkpoint.OperationIDs, facts.Operations)
	if err != nil {
		return result, fmt.Errorf("%w: %v", errTaskScopeChanged, err)
	}
	if facts.Checkpoint.BaselineDigest != "" && facts.Checkpoint.BaselineDigest != digest {
		if facts.Checkpoint.BaselineJSON == "" {
			result.Changes = append(result.Changes, storage.TaskWorkspaceChange{Kind: "baseline_changed"})
		} else {
			var previous plan.Baseline
			if err := json.Unmarshal([]byte(facts.Checkpoint.BaselineJSON), &previous); err != nil {
				return result, errTaskScopeChanged
			}
			result.Changes = append(result.Changes, taskBaselineChanges(plan.DiffBaselines(&previous, baseline))...)
		}
	}
	result.Changes = uniqueTaskWorkspaceChanges(result.Changes)
	sort.Strings(result.StaleOperationIDs)
	result.Checkpoint = storage.TaskCheckpointInput{
		Step: "workspace_reconciled", Summary: "检测到工作区外部变化，已按当前现场重建恢复基线",
		OperationIDs: facts.Checkpoint.OperationIDs, BaselineDigest: digest, BaselineJSON: baselineJSON,
	}
	return result, nil
}

func inspectTaskFile(ctx context.Context, root *os.Root, path, expected string) (storage.TaskWorkspaceChange, bool, error) {
	before, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return storage.TaskWorkspaceChange{Kind: "file_deleted", Path: path}, false, nil
	}
	if err != nil || !before.Mode().IsRegular() {
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	file, err := root.Open(path)
	if err != nil {
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	actual, err := taskFileDigest(file)
	if err != nil {
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	if actual == expected {
		return storage.TaskWorkspaceChange{}, true, nil
	}
	return storage.TaskWorkspaceChange{Kind: "file_modified", Path: path, BeforeHash: expected, AfterHash: actual}, false, nil
}

func taskBaselineChanges(changes []plan.Change) []storage.TaskWorkspaceChange {
	out := make([]storage.TaskWorkspaceChange, 0, len(changes))
	for _, change := range changes {
		out = append(out, storage.TaskWorkspaceChange{Kind: change.Kind, Path: change.Path})
	}
	return out
}

func uniqueTaskWorkspaceChanges(changes []storage.TaskWorkspaceChange) []storage.TaskWorkspaceChange {
	seen := make(map[string]bool)
	out := make([]storage.TaskWorkspaceChange, 0, len(changes))
	for _, change := range changes {
		key := strings.ToLower(change.Kind + "\x00" + change.Path)
		if change.Path != "" {
			key = "path:" + strings.ToLower(change.Path)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, change)
	}
	return out
}

func (e *Engine) reconcileTaskWorkspace(ctx context.Context, conversationID, runID string, facts *storage.TaskResumeFacts, inspection taskWorkspaceInspection) (*storage.ConversationTask, error) {
	if e.taskRepo == nil {
		return nil, errTaskScopeChanged
	}
	return e.taskRepo.ReconcileWorkspace(ctx, storage.ReconcileTaskWorkspaceInput{
		ConversationID: conversationID, TaskID: facts.Task.ID, SourceRunID: runID,
		ExpectedActiveRunID: runID, ExpectedRevision: facts.Task.Revision,
		Changes: inspection.Changes, StaleOperationIDs: inspection.StaleOperationIDs, Checkpoint: inspection.Checkpoint,
	})
}
