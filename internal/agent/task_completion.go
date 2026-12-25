// Package agent 在操作声明和 Run 收尾时核验交付版本。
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
	"sync"
	"unicode"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

var errDeliveryChanged = errors.New("交付文件缺失或版本不符，请先读取并核验当前文件")

// 同一 Run 各工具可能并发执行，只记录主工作区读取过的内容指纹。
func (e *Engine) configureCompletionChecks(rc *tools.RunContext, options RunOptions) {
	var reads sync.Map
	rc.ObserveTaskFileRead = func(path string, data []byte) {
		reads.Store(taskEvidencePathKey(filepath.ToSlash(path)), fmt.Sprintf("%x", sha256.Sum256(data)))
	}
	rc.VerifyTaskCompletion = func(ctx context.Context, cid, rid string, input *storage.TaskCompletionInput) error {
		facts, err := e.workTasks.ResumeFacts(ctx, cid, rid)
		// 简单问答首次声明时还没有任务，仓储会在完成事务内创建并确认归属。
		if errors.Is(err, storage.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if prior := facts.Completion; prior != nil && prior.RequestID == input.RequestID {
			input.ExpectedRevision = prior.ExpectedRevision
			input.Files = prior.Files
			return nil
		}
		input.ExpectedRevision = facts.Task.Revision
		files, err := captureDelivery(ctx, options, facts, &reads)
		if err != nil {
			return err
		}
		input.Files = files
		return nil
	}
}

// 只把用户请求或工作项中明确引用的完整路径用作跨路径替代目标。
func declaredTarget(facts *storage.TaskResumeFacts, op storage.TaskOperation) bool {
	if op.WorkItemID == "" {
		return false
	}
	mentions := func(s string) bool {
		s = taskEvidencePathKey(filepath.ToSlash(s))
		for _, word := range strings.FieldsFunc(s, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune("，。；：、‘’“”()（）[]【】<>《》,;:!\"'`", r)
		}) {
			if strings.TrimPrefix(word, "./") == op.TargetPath {
				return true
			}
		}
		return false
	}
	for _, item := range facts.Items {
		if item.ID == op.WorkItemID {
			return mentions(facts.Task.OriginalRequest) || mentions(item.Subject) || mentions(item.Description)
		}
	}
	return false
}

func captureDelivery(ctx context.Context, opts RunOptions, facts *storage.TaskResumeFacts, reads *sync.Map) ([]storage.TaskFileEvidence, error) {
	latest := storage.LatestTaskWrites(facts.Operations)
	if len(latest) == 0 {
		return nil, nil
	}
	if opts.ValidateWorkspace != nil {
		if err := opts.ValidateWorkspace(ctx); err != nil {
			return nil, err
		}
	}
	if opts.Workspace == "" || opts.Workspace != facts.Task.WorkspacePath {
		return nil, errTaskScopeChanged
	}
	root, err := os.OpenRoot(opts.Workspace)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, workspaceScopeOrInspectionError(err)
	}
	defer root.Close()
	var files []storage.TaskFileEvidence
	for path, op := range latest {
		var receipt tools.EffectEvidence
		if !filepath.IsLocal(filepath.FromSlash(path)) || json.Unmarshal([]byte(op.Evidence), &receipt) != nil {
			return nil, errDeliveryChanged
		}
		expected := receipt.SHA256
		if op.EvidenceStale || expected == "" {
			// 已经失效的写入不能证明当前内容。要求这一轮确实读取过新版本。
			if reads == nil {
				return nil, errDeliveryChanged
			}
			seen, ok := reads.Load(path)
			if !ok {
				return nil, fmt.Errorf("%w: %s", errDeliveryChanged, path)
			}
			expected = seen.(string)
		}
		_, matches, err := inspectTaskFile(ctx, root, path, expected)
		if err != nil {
			return nil, err
		}
		if !matches {
			return nil, fmt.Errorf("%w: %s", errDeliveryChanged, path)
		}
		files = append(files, storage.TaskFileEvidence{OperationID: op.ID, ResultRevision: op.ResultRevision, Path: path, SHA256: expected, ConfirmedTarget: declaredTarget(facts, op)})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func (e *Engine) finalCompletionCheck(ctx context.Context, cid, rid string, opts RunOptions) *storage.TaskCompletionCheck {
	facts, err := e.workTasks.ResumeFacts(ctx, cid, rid)
	if err != nil || facts.Completion == nil {
		return &storage.TaskCompletionCheck{Invalid: true}
	}
	candidate := facts.Completion
	check := &storage.TaskCompletionCheck{ID: candidate.ID, Revision: facts.Task.Revision, Invalid: true}
	// 声明后可以有其他合法修订，但交付版本和操作身份必须仍与声明一致。
	var pinned sync.Map
	for _, file := range candidate.Files {
		pinned.Store(file.Path, file.SHA256)
	}
	files, err := captureDelivery(ctx, opts, facts, &pinned)
	if err != nil || len(files) != len(candidate.Files) {
		return check
	}
	for i, file := range files {
		if file != candidate.Files[i] {
			return check
		}
	}
	check.Invalid = false
	return check
}
