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

// observedTaskRead 记录一次 file_read 观察到的整文件指纹及读取时该路径的写入序号。
// 只有序号等于声明时最新写入序号、且指纹仍等于当前磁盘内容时才可作为交付证明，防止拿写前旧读取冒充写后核验。
type observedTaskRead struct {
	sha256   string
	writeSeq uint64
}

func normalizeTaskDeliveryPath(path string) string {
	return taskEvidencePathKey(filepath.ToSlash(filepath.Clean(path)))
}

func loadObservedTaskRead(reads *sync.Map, key string) (observedTaskRead, bool) {
	if reads == nil {
		return observedTaskRead{}, false
	}
	value, ok := reads.Load(key)
	if !ok {
		return observedTaskRead{}, false
	}
	seen, ok := value.(observedTaskRead)
	return seen, ok
}

// 同一 Run 各工具可能并发执行，只记录主工作区读取过的内容指纹。
func (e *Engine) configureCompletionChecks(rc *tools.RunContext, options RunOptions) {
	var reads sync.Map
	var writeMu sync.Mutex
	writeSeq := make(map[string]uint64)
	currentSeq := func(pathKey string) uint64 {
		writeMu.Lock()
		defer writeMu.Unlock()
		return writeSeq[pathKey]
	}
	rc.ObserveTaskFileWrite = func(path string) {
		key := normalizeTaskDeliveryPath(path)
		writeMu.Lock()
		writeSeq[key]++
		writeMu.Unlock()
	}
	rc.ObserveTaskFileRead = func(path string, data []byte) {
		key := normalizeTaskDeliveryPath(path)
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		writeMu.Lock()
		seq := writeSeq[key]
		writeMu.Unlock()
		reads.Store(key, observedTaskRead{sha256: sum, writeSeq: seq})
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
		files, err := captureDelivery(ctx, options, facts, &reads, currentSeq, nil)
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

func captureDelivery(ctx context.Context, opts RunOptions, facts *storage.TaskResumeFacts, reads *sync.Map, currentSeq func(string) uint64, pinned map[string]storage.TaskFileEvidence) ([]storage.TaskFileEvidence, error) {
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
		pathKey := normalizeTaskDeliveryPath(path)
		var receipt tools.EffectEvidence
		if !filepath.IsLocal(filepath.FromSlash(path)) || json.Unmarshal([]byte(op.Evidence), &receipt) != nil {
			return nil, errDeliveryChanged
		}
		var expected string
		readVerified := false
		switch {
		case pinned != nil:
			// 终态复核只认声明时持久化的服务端证明，直接核对当前磁盘是否仍等于声明指纹，
			// 不能因为回执未过期就退回回执 SHA256 而放过声明后的外部改动。
			pin, ok := pinned[pathKey]
			if !ok {
				return nil, fmt.Errorf("%w: %s", errDeliveryChanged, path)
			}
			expected = pin.SHA256
			readVerified = pin.ReadVerified
		case op.EvidenceStale || receipt.SHA256 == "":
			// 已经失效的写入不能证明当前内容，要求这一轮在最后一次真实写入之后确实读取过当前版本。
			seen, ok := loadObservedTaskRead(reads, pathKey)
			if !ok || currentSeq == nil || seen.writeSeq != currentSeq(pathKey) {
				return nil, fmt.Errorf("%w: %s", errDeliveryChanged, path)
			}
			expected = seen.sha256
			readVerified = true
		default:
			expected = receipt.SHA256
		}
		_, matches, err := inspectTaskFile(ctx, root, path, expected)
		if err != nil {
			return nil, err
		}
		if !matches && pinned == nil && !readVerified {
			// 非过期回执的 SHA256 与当前磁盘不一致（常见于 Spotless 等外部格式化）：
			// 仅当本 Run 在最后一次真实写入之后读取过该文件、且读取指纹仍与当前磁盘一致时才接受。
			seen, ok := loadObservedTaskRead(reads, pathKey)
			if ok && currentSeq != nil && seen.writeSeq == currentSeq(pathKey) {
				seenExpected := seen.sha256
				_, seenMatches, inspectErr := inspectTaskFile(ctx, root, path, seenExpected)
				if inspectErr != nil {
					return nil, inspectErr
				}
				if seenMatches {
					expected = seenExpected
					readVerified = true
					matches = true
				}
			}
		}
		if !matches {
			return nil, fmt.Errorf("%w: %s", errDeliveryChanged, path)
		}
		files = append(files, storage.TaskFileEvidence{OperationID: op.ID, ResultRevision: op.ResultRevision, Path: path, SHA256: expected, ConfirmedTarget: declaredTarget(facts, op), ReadVerified: readVerified})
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
	pinned := make(map[string]storage.TaskFileEvidence, len(candidate.Files))
	for _, file := range candidate.Files {
		pinned[normalizeTaskDeliveryPath(file.Path)] = file
	}
	files, err := captureDelivery(ctx, opts, facts, nil, nil, pinned)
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
