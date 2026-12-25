package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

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
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if facts == nil || facts.Task == nil {
		return result, errTaskScopeChanged
	}
	if e.resolver != nil {
		current, err := e.resolver.Resolve(ctx, conversationID)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return result, ctxErr
			}
			return result, workspaceScopeOrInspectionError(err)
		}
		if current.ProjectID != facts.Task.ProjectID || current.Mode != facts.Task.WorkspaceMode || current.Path != facts.Task.WorkspacePath || current.Path != workspace {
			return result, errTaskScopeChanged
		}
	}
	identity, err := TaskWorkspaceIdentity(workspace)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return result, ctxErr
		}
		return result, workspaceScopeOrInspectionError(err)
	}
	if identity != facts.Task.WorkspaceIdentity {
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
		if ctxErr := ctx.Err(); ctxErr != nil {
			return result, ctxErr
		}
		return result, workspaceScopeOrInspectionError(err)
	}
	defer root.Close()
	latest := make(map[string]storage.TaskOperation)
	for _, operation := range facts.Operations {
		if operation.Status != storage.TaskOperationSucceeded {
			continue
		}
		var receipt tools.EffectEvidence
		if json.Unmarshal([]byte(operation.Evidence), &receipt) != nil || receipt.Path == "" || receipt.SHA256 == "" || !filepath.IsLocal(filepath.FromSlash(receipt.Path)) {
			continue
		}
		key := taskEvidencePathKey(receipt.Path)
		if current, ok := latest[key]; !ok || operation.ResultRevision >= current.ResultRevision {
			latest[key] = operation
		}
	}
	keys := make([]string, 0, len(latest))
	for key := range latest {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		operation := latest[key]
		if operation.EvidenceStale {
			continue
		}
		var receipt tools.EffectEvidence
		if err := json.Unmarshal([]byte(operation.Evidence), &receipt); err != nil {
			return result, fmt.Errorf("%w: 文件回执无法解析", errTaskWorkspaceInspection)
		}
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
	// 用户授权重试后，原失败记录不再是确定的检查点回执。
	// 仍从任务事实读取授权，不能把它作为已执行的证据写回新检查点。
	retrying := make(map[string]bool)
	for _, op := range facts.Operations {
		if op.Status == storage.TaskOperationRetryAuthorized {
			retrying[op.ID] = true
		}
	}
	ids := make([]string, 0, len(facts.Checkpoint.OperationIDs))
	for _, id := range facts.Checkpoint.OperationIDs {
		if !retrying[id] {
			ids = append(ids, id)
		}
	}
	baseline, digest, baselineJSON, err := e.captureTaskBaseline(ctx, workspace, ids, facts.Operations)
	if err != nil {
		return result, taskBaselineCaptureError(ctx, err)
	}
	if facts.Checkpoint.BaselineDigest != "" && facts.Checkpoint.BaselineDigest != digest {
		// 旧检查点的摘要包含原目录。仅编码格式变化时不产生虚假的同步通知。
		if facts.Checkpoint.BaselineJSON == "" {
			legacy, err := json.Marshal(baseline)
			if err != nil {
				return result, fmt.Errorf("%w: %w", errTaskWorkspaceInspection, err)
			}
			if fmt.Sprintf("%x", sha256.Sum256(legacy)) != facts.Checkpoint.BaselineDigest {
				result.Changes = append(result.Changes, storage.TaskWorkspaceChange{Kind: "baseline_changed"})
			}
		} else {
			var previous plan.Baseline
			if err := json.Unmarshal([]byte(facts.Checkpoint.BaselineJSON), &previous); err != nil {
				return result, fmt.Errorf("%w: %w", errTaskWorkspaceInspection, err)
			}
			if !filepath.IsAbs(previous.WorkspacePath) {
				baseline = taskCheckpointBaseline(baseline)
			}
			result.Changes = append(result.Changes, taskBaselineChanges(plan.DiffBaselines(&previous, baseline))...)
		}
	}
	result.Changes = uniqueTaskWorkspaceChanges(result.Changes)
	if facts.Task.Source == storage.ConversationTaskSourceLegacy && facts.Checkpoint.Step == "legacy_adopted" && facts.Checkpoint.BaselineDigest == "" {
		result.Changes = append(result.Changes, storage.TaskWorkspaceChange{Kind: "rechecked"})
	}
	sort.Strings(result.StaleOperationIDs)
	result.Checkpoint = storage.TaskCheckpointInput{
		Step: "workspace_reconciled", Summary: "检测到工作区外部变化，已按当前现场重建恢复基线",
		OperationIDs: ids, BaselineDigest: digest, BaselineJSON: baselineJSON,
	}
	if facts.Checkpoint.Step == "legacy_adopted" {
		result.Checkpoint.Summary = "已按当前工作区建立旧执行的续作基线"
	}
	return result, nil
}

type taskFileSystem interface {
	Lstat(string) (os.FileInfo, error)
	Open(string) (*os.File, error)
}

func inspectTaskFile(ctx context.Context, root *os.Root, path, expected string) (storage.TaskWorkspaceChange, bool, error) {
	// os.Root 限制逃逸，但根内的父目录链接也不能作为已确认的证据路径。
	if filepath.IsLocal(filepath.FromSlash(path)) {
		parts := strings.Split(filepath.ToSlash(filepath.Clean(path)), "/")
		parent := ""
		for _, part := range parts[:len(parts)-1] {
			parent = filepath.Join(parent, part)
			info, err := root.Lstat(parent)
			if err != nil {
				return taskFileLookupChange(path, err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
			}
			if !info.IsDir() {
				return storage.TaskWorkspaceChange{Kind: "file_type_changed", Path: path}, false, nil
			}
		}
	}
	return inspectTaskFileWithFS(ctx, root, path, expected)
}

func inspectTaskFileWithFS(ctx context.Context, fs taskFileSystem, path, expected string) (storage.TaskWorkspaceChange, bool, error) {
	if err := ctx.Err(); err != nil {
		return storage.TaskWorkspaceChange{}, false, err
	}
	if strings.IndexByte(path, 0) >= 0 {
		if _, err := fs.Lstat(path); err != nil {
			return storage.TaskWorkspaceChange{}, false, fmt.Errorf("%w: %w", errTaskScopeChanged, err)
		}
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	if !filepath.IsLocal(filepath.FromSlash(path)) {
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	before, err := fs.Lstat(path)
	if err != nil {
		return taskFileLookupChange(path, err)
	}
	if !before.Mode().IsRegular() {
		if before.IsDir() {
			return storage.TaskWorkspaceChange{Kind: "file_type_changed", Path: path}, false, nil
		}
		return storage.TaskWorkspaceChange{}, false, errTaskScopeChanged
	}
	file, err := fs.Open(path)
	if err != nil {
		return taskFileLookupChange(path, err)
	}
	currentFile := file
	defer func() { _ = currentFile.Close() }()
	replaced := false
	var actual string
	for attempt := 0; attempt < 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return storage.TaskWorkspaceChange{}, false, err
		}
		info, err := currentFile.Stat()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return storage.TaskWorkspaceChange{}, false, ctxErr
			}
			return storage.TaskWorkspaceChange{}, false, taskFileIOError(err)
		}
		if change, err := taskFileInfoChange(path, info); err != nil {
			return storage.TaskWorkspaceChange{}, false, err
		} else if change.Kind != "" {
			return change, false, nil
		}
		replaced = replaced || !os.SameFile(before, info)
		current, err := fs.Lstat(path)
		if err != nil {
			return taskFileLookupChange(path, err)
		}
		if change, err := taskFileInfoChange(path, current); err != nil {
			return storage.TaskWorkspaceChange{}, false, err
		} else if change.Kind != "" {
			return change, false, nil
		}
		if !os.SameFile(info, current) {
			replaced = true
			next, err := fs.Open(path)
			if err != nil {
				return taskFileLookupChange(path, err)
			}
			_ = currentFile.Close()
			currentFile = next
			continue
		}
		actual, err = digestTaskFile(ctx, currentFile)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return storage.TaskWorkspaceChange{}, false, ctxErr
			}
			return storage.TaskWorkspaceChange{}, false, taskFileIOError(err)
		}
		after, err := fs.Lstat(path)
		if err != nil {
			return taskFileLookupChange(path, err)
		}
		if change, err := taskFileInfoChange(path, after); err != nil {
			return storage.TaskWorkspaceChange{}, false, err
		} else if change.Kind != "" {
			return change, false, nil
		}
		if os.SameFile(info, after) {
			if actual == expected && !replaced {
				return storage.TaskWorkspaceChange{}, true, nil
			}
			return storage.TaskWorkspaceChange{Kind: "file_modified", Path: path, BeforeHash: expected, AfterHash: actual}, false, nil
		}
		replaced = true
		next, err := fs.Open(path)
		if err != nil {
			return taskFileLookupChange(path, err)
		}
		_ = currentFile.Close()
		currentFile = next
	}
	actual, err = digestTaskFile(ctx, currentFile)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return storage.TaskWorkspaceChange{}, false, ctxErr
		}
		return storage.TaskWorkspaceChange{}, false, taskFileIOError(err)
	}
	return storage.TaskWorkspaceChange{Kind: "file_modified", Path: path, BeforeHash: expected, AfterHash: actual}, false, nil
}

func taskFileInfoChange(path string, info os.FileInfo) (storage.TaskWorkspaceChange, error) {
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() && !info.IsDir() {
		return storage.TaskWorkspaceChange{}, errTaskScopeChanged
	}
	if info.IsDir() {
		return storage.TaskWorkspaceChange{Kind: "file_type_changed", Path: path}, nil
	}
	return storage.TaskWorkspaceChange{}, nil
}

func digestTaskFile(ctx context.Context, file *os.File) (string, error) {
	stop := context.AfterFunc(ctx, func() { _ = file.Close() })
	defer stop()
	return taskFileDigest(file)
}

func taskFileLookupChange(path string, err error) (storage.TaskWorkspaceChange, bool, error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return storage.TaskWorkspaceChange{Kind: "file_deleted", Path: path}, false, nil
	case errors.Is(err, syscall.ENOTDIR):
		return storage.TaskWorkspaceChange{Kind: "file_type_changed", Path: path}, false, nil
	case errors.Is(err, os.ErrPermission):
		// 单个证据文件的权限拒绝只属文件级 I/O 检查失败，不代表主工作区根目录权限失效（§5.7）。
		return storage.TaskWorkspaceChange{}, false, fmt.Errorf("%w: %w", errTaskWorkspaceInspection, err)
	default:
		return storage.TaskWorkspaceChange{}, false, fmt.Errorf("%w: %w", errTaskWorkspaceInspection, err)
	}
}

func taskFileIOError(err error) error {
	// 单文件读取权限/IO 失败归临时检查失败，保留基线并允许重试；只有主根身份失效才归 workspace_changed。
	return fmt.Errorf("%w: %w", errTaskWorkspaceInspection, err)
}

func taskBaselineCaptureError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, errTaskScopeChanged) || errors.Is(err, tools.ErrWorkspaceIdentity) {
		return wrapTaskScopeChanged(err)
	}
	// 基线捕获超时、Git 未合并索引、权限/特殊文件或暂时 I/O 失败均归 workspace_inspection_failed，保留基线（§5.7）。
	return fmt.Errorf("%w: %s", errTaskWorkspaceInspection, storage.DiagnosticErrorText(err))
}

func taskBaselineChanges(changes []plan.Change) []storage.TaskWorkspaceChange {
	out := make([]storage.TaskWorkspaceChange, 0, len(changes))
	for _, change := range changes {
		out = append(out, storage.TaskWorkspaceChange{Kind: change.Kind, Path: change.Path})
	}
	return out
}

func uniqueTaskWorkspaceChanges(changes []storage.TaskWorkspaceChange) []storage.TaskWorkspaceChange {
	ordered := make([]storage.TaskWorkspaceChange, 0, len(changes))
	for _, change := range changes {
		if change.OperationID != "" {
			ordered = append(ordered, change)
		}
	}
	for _, change := range changes {
		if change.OperationID == "" {
			ordered = append(ordered, change)
		}
	}
	seen := make(map[string]bool)
	out := make([]storage.TaskWorkspaceChange, 0, len(changes))
	for _, change := range ordered {
		key := change.Kind + "\x00" + taskEvidencePathKey(change.Path)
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
