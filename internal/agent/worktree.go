package agent

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/storage"
	workspacepkg "walle-agent/internal/workspace"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

// 并发 worktree 上限与启动时的安全清理阈值。
const (
	maxActiveWorktrees   = 5
	defaultStaleWorktree = 24 * time.Hour
	worktreesDirName     = ".worktrees"
	worktreeBranchPrefix = "walle/task-"
)

// ErrNotGitRepo 表示 workspace 不包含 Git 工作目录。
var ErrNotGitRepo = errors.New("workspace is not a git repository")

// worktreeRegistrationUnknown 表示 Git worktree 已创建、但 DB 登记结果未确认。
// 错误文本只暴露可安全核对的相对路径与分支；底层存储原因经诊断链保留。
type worktreeRegistrationUnknown struct {
	cause        error
	relativePath string
	branch       string
}

func (e *worktreeRegistrationUnknown) Error() string {
	return fmt.Sprintf("Git worktree 可能已创建，但登记结果未确认（相对路径 %s，分支 %s）。请先使用 git worktree list 和 git branch --list 核对现场，不要原样重试或自动删除。", e.relativePath, e.branch)
}

func (e *worktreeRegistrationUnknown) worktreeRegistrationUnknown() {}

func (e *worktreeRegistrationUnknown) DiagnosticCause() error { return e.cause }

// WorktreeManager 管理 Git Worktree 隔离（M6 T5）。
// 目录固定 <workspace>/.worktrees/<task-id>，分支固定 walle/task-<task-id>（M6 D2）：
// 管理器维护 Git checkout 与审阅快照，工具的执行根由子 Run 指定。
// 全部 git 调用以参数数组执行、不经 shell，防注入。
type WorktreeManager struct {
	workspace string
	repo      *storage.WorktreeRepo

	mu    sync.Mutex // 串行化创建、审阅、合并与清理，避免本进程的 Git 操作相互干扰
	inUse map[string]bool
}

// NewWorktreeManager 创建 Worktree 管理器。
func NewWorktreeManager(workspace string, repo *storage.WorktreeRepo) *WorktreeManager {
	return &WorktreeManager{workspace: workspace, repo: repo, inUse: make(map[string]bool)}
}

// SupportsWorkspace 判断管理器固定根是否与请求根相同。
func (m *WorktreeManager) SupportsWorkspace(path string) bool {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(m.workspace) == "" {
		return false
	}
	_, wantKey, err := workspacepkg.CanonicalizeDirectory(m.workspace)
	if err != nil {
		return false
	}
	_, gotKey, err := workspacepkg.CanonicalizeDirectory(path)
	if err != nil {
		return false
	}
	return wantKey == gotKey
}

// worktreePath 生成 worktree 目录：<workspace>/.worktrees/<task-id>（M6 D2 固定约定）。
func worktreePath(workspace, taskID string) string {
	return filepath.Join(workspace, worktreesDirName, sanitizeTaskID(taskID))
}

// worktreeBranch 生成分支名：walle/task-<task-id>。
func worktreeBranch(taskID string) string {
	return worktreeBranchPrefix + sanitizeTaskID(taskID)
}

// sanitizeTaskID 把任务 ID 收敛为安全路径/分支片段（仅保留字母数字与 . _ -）。
func sanitizeTaskID(taskID string) string {
	var sb strings.Builder
	for _, r := range strings.TrimSpace(taskID) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '_', r == '-':
			sb.WriteRune(r)
		default:
			sb.WriteRune('-')
		}
	}
	out := sb.String()
	if out == "" || out == "." || out == ".." {
		return "unknown"
	}
	return out
}

// IsGitRepo 判断 workspace 是否处于具有工作目录的 Git 仓库。
func (m *WorktreeManager) IsGitRepo() bool {
	if m.workspace == "" {
		return false
	}
	inside, err := m.gitOutput(context.Background(), m.workspace, "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(inside) == "true"
}

// Create 为子任务创建 worktree 与分支并落库；超并发上限或 git 失败时返回错误。
func (m *WorktreeManager) Create(ctx context.Context, taskID string) (*storage.Worktree, error) {
	return m.create(ctx, taskID, false)
}

func (m *WorktreeManager) create(ctx context.Context, taskID string, inUse bool) (*storage.Worktree, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, fmt.Errorf("taskID 不能为空")
	}
	if !m.IsGitRepo() {
		return nil, ErrNotGitRepo
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	active, err := m.repo.CountActive(ctx)
	if err != nil {
		return nil, err
	}
	if active >= maxActiveWorktrees {
		return nil, fmt.Errorf("活跃 worktree 已达上限 %d，拒绝新建（请先合并或丢弃）", maxActiveWorktrees)
	}

	path := worktreePath(m.workspace, taskID)
	branch := worktreeBranch(taskID)
	worktreesDir := filepath.Dir(path)
	if err := os.Mkdir(worktreesDir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("create .worktrees dir: %w", err)
	}
	if info, err := os.Lstat(worktreesDir); err != nil {
		return nil, fmt.Errorf("检查 worktree 根目录: %w", err)
	} else if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("worktree 根目录必须为真实目录: %s", worktreesDir)
	}
	if _, err := os.Lstat(path); err == nil {
		return nil, fmt.Errorf("worktree 路径已存在，已保留原目录: %s", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("检查 worktree 路径: %w", err)
	}
	m.excludeWorktreesDir()
	if err := m.git(ctx, m.workspace, "worktree", "add", path, "-b", branch); err != nil {
		return nil, fmt.Errorf("git worktree add: %w", err)
	}

	wt := &storage.Worktree{TaskID: taskID, Path: path, Branch: branch, Status: storage.WorktreeStatusActive}
	if err := m.repo.Create(ctx, wt); err != nil {
		return nil, &worktreeRegistrationUnknown{
			cause:        fmt.Errorf("登记 worktree 失败: %w", err),
			relativePath: filepath.ToSlash(filepath.Join(worktreesDirName, sanitizeTaskID(taskID))),
			branch:       branch,
		}
	}
	if inUse {
		m.inUse[wt.ID] = true
	}
	return wt, nil
}

func (m *WorktreeManager) release(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.inUse, id)
}

// excludeWorktreesDir 把 .worktrees/ 写入仓库本地 exclude（.git/info/exclude）：
// 只影响本机、不进用户版本库，避免 worktree 目录污染 git status（M6 D2 配套）。
func (m *WorktreeManager) excludeWorktreesDir() {
	gitDir, err := m.gitOutput(context.Background(), m.workspace, "rev-parse", "--git-dir")
	if err != nil {
		return
	}
	gitDir = strings.TrimSpace(gitDir)
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(m.workspace, gitDir)
	}
	excludePath := filepath.Join(gitDir, "info", "exclude")
	data, err := os.ReadFile(excludePath)
	if err == nil && strings.Contains(string(data), worktreesDirName+"/") {
		return
	}
	if err := os.MkdirAll(filepath.Dir(excludePath), 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(excludePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(worktreesDirName + "/\n")
}

// Diff 返回 worktree 相对分叉点的摘要。干净 checkout 会附带可用于合并的快照。
func (m *WorktreeManager) Diff(ctx context.Context, id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	wt, err := m.resolve(ctx, id)
	if err != nil {
		return "", err
	}
	snapshot, err := m.snapshot(ctx, wt)
	if err != nil {
		return "", err
	}
	base, err := m.gitOutput(ctx, wt.Path, "merge-base", snapshot.source, snapshot.target)
	if err != nil {
		return "", fmt.Errorf("git diff: %w", err)
	}
	diffArgs := []string{"diff", "--numstat", "-z", "--no-renames", strings.TrimSpace(base)}
	// 干净 checkout 的摘要严格绑定到两个已解析的提交。未提交变更仅供预览。
	if !snapshot.dirty {
		diffArgs = append(diffArgs, snapshot.source)
	}
	numstat, err := m.gitOutput(ctx, wt.Path, append(diffArgs, "--")...)
	if err != nil {
		return "", fmt.Errorf("git diff: %w", err)
	}
	var untracked string
	if snapshot.dirty {
		untracked, err = m.gitOutput(ctx, wt.Path, "ls-files", "-z", "--others", "--exclude-standard")
		if err != nil {
			return "", fmt.Errorf("git ls-files: %w", err)
		}
	}

	var sb strings.Builder
	if snapshot.dirty {
		sb.WriteString("含未提交、未跟踪或已忽略的内容。此摘要仅供预览，处理这些内容后请重新审阅。\n")
	} else {
		fmt.Fprintf(&sb, "审阅快照 snapshot: %s\n", snapshot.token(wt.ID))
		fmt.Fprintf(&sb, "源提交 %s，目标 %s（%s）\n", snapshot.source, strings.TrimPrefix(snapshot.targetBranch, "refs/heads/"), snapshot.target)
	}
	added, removed := 0, 0
	hasTracked := false
	for _, line := range strings.Split(numstat, "\x00") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) < 3 {
			continue
		}
		hasTracked = true
		fmt.Fprintf(&sb, "- %q (+%s/-%s)\n", fields[2], fields[0], fields[1])
		a, _ := parseCount(fields[0])
		r, _ := parseCount(fields[1])
		added += a
		removed += r
	}
	for _, name := range strings.Split(untracked, "\x00") {
		if name == "" {
			continue
		}
		fmt.Fprintf(&sb, "- %q (新增未跟踪)\n", name)
	}
	if !hasTracked && untracked == "" {
		sb.WriteString("（无文件变更）")
		return sb.String(), nil
	}
	fmt.Fprintf(&sb, "合计 +%d/-%d 行", added, removed)
	return sb.String(), nil
}

type worktreeSnapshot struct {
	source       string
	target       string
	targetBranch string
	dirty        bool
}

func (s worktreeSnapshot) token(worktreeID string) string {
	identity := strings.Join([]string{worktreeID, s.source, s.target, s.targetBranch}, "\n")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(identity)))
}

func (m *WorktreeManager) snapshot(ctx context.Context, wt *storage.Worktree) (worktreeSnapshot, error) {
	source, dirty, err := m.worktreeState(ctx, wt)
	if err != nil {
		return worktreeSnapshot{}, err
	}
	targetBranch, err := m.gitOutput(ctx, m.workspace, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return worktreeSnapshot{}, fmt.Errorf("获取目标分支: %w", err)
	}
	target, err := m.gitOutput(ctx, m.workspace, "rev-parse", "--verify", strings.TrimSpace(targetBranch))
	if err != nil {
		return worktreeSnapshot{}, fmt.Errorf("获取目标提交: %w", err)
	}
	return worktreeSnapshot{source: source, target: strings.TrimSpace(target), targetBranch: strings.TrimSpace(targetBranch), dirty: dirty}, nil
}

func (m *WorktreeManager) worktreeState(ctx context.Context, wt *storage.Worktree) (commit string, dirty bool, err error) {
	branch, err := m.gitOutput(ctx, wt.Path, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "", false, fmt.Errorf("检查 worktree 分支，已保留目录: %w", err)
	}
	if strings.TrimSpace(branch) != "refs/heads/"+wt.Branch {
		return "", false, fmt.Errorf("worktree 当前分支与登记分支 %s 不一致，已保留目录", wt.Branch)
	}
	head, err := m.gitOutput(ctx, wt.Path, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", false, fmt.Errorf("获取 worktree 提交: %w", err)
	}
	// 把忽略文件也视为本机成果；Git 的普通 worktree remove 仍可能删除这些文件。
	status, err := m.gitOutput(ctx, wt.Path, "status", "--porcelain=v1", "--untracked-files=all", "--ignored=matching", "--ignore-submodules=none")
	if err != nil {
		return "", false, fmt.Errorf("检查 worktree 状态，已保留目录: %w", err)
	}
	if status != "" {
		return strings.TrimSpace(head), true, nil
	}
	// Git 状态可以跳过标记为 skip-worktree 或 assume-unchanged 的路径。
	flags, err := m.gitOutput(ctx, wt.Path, "ls-files", "-v", "-z")
	if err != nil {
		return "", false, fmt.Errorf("检查 worktree 索引，已保留目录: %w", err)
	}
	for _, entry := range strings.Split(flags, "\x00") {
		if entry != "" && (entry[0] == 'S' || (entry[0] >= 'a' && entry[0] <= 'z')) {
			return strings.TrimSpace(head), true, nil
		}
	}
	return strings.TrimSpace(head), false, nil
}

// Merge 把 worktree 分支合并回当前工作区；冲突时返回错误并保留 worktree 待人工处理（M6 T5 风险对策）。
func (m *WorktreeManager) Merge(ctx context.Context, id, reviewedSnapshot string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	wt, err := m.resolve(ctx, id)
	if err != nil {
		return err
	}
	if wt.Status != storage.WorktreeStatusActive {
		return fmt.Errorf("worktree %s 状态为 %s，不能合并", wt.ID, wt.Status)
	}
	if m.inUse[wt.ID] {
		return fmt.Errorf("子任务正在使用 worktree %s，请等待完成后重新审阅", wt.ID)
	}
	snapshot, err := m.snapshot(ctx, wt)
	if err != nil {
		return err
	}
	if snapshot.dirty {
		return fmt.Errorf("worktree 含未提交、未跟踪或已忽略的内容，已保留目录，请处理后重新审阅")
	}
	if reviewedSnapshot != snapshot.token(wt.ID) {
		return fmt.Errorf("审阅快照缺失或已过期，请用 worktree_review 重新审阅")
	}
	if err := m.git(ctx, m.workspace, "merge", "--no-ff", "--no-overwrite-ignore", "-m", "walle: merge "+wt.Branch, snapshot.source); err != nil {
		// 冲突即停：不 force、不动 worktree，状态保持 active 交人工
		return fmt.Errorf("合并 %s 失败（可能存在冲突，worktree 已保留待人工处理）: %w", wt.Branch, err)
	}
	if err := m.repo.UpdateStatus(ctx, wt.ID, storage.WorktreeStatusMerged, ""); err != nil {
		return fmt.Errorf("提交已合并，但登记状态更新失败，已保留 worktree: %w", err)
	}
	source, dirty, err := m.worktreeState(ctx, wt)
	if err != nil {
		return fmt.Errorf("提交已合并，已保留 worktree 供检查: %w", err)
	}
	if dirty || source != snapshot.source {
		return fmt.Errorf("已合并审阅快照，worktree 在合并期间发生变更，已保留目录: %s", wt.Path)
	}
	if err := m.git(ctx, m.workspace, "worktree", "remove", wt.Path); err != nil {
		return fmt.Errorf("提交已合并，但 Git 未能移除 worktree，已保留供检查: %w", err)
	}
	return nil
}

// Discard 丢弃 worktree：删除目录与分支，状态落库 discarded。
func (m *WorktreeManager) Discard(ctx context.Context, id string) error {
	return m.discard(ctx, id, false)
}

func (m *WorktreeManager) discard(ctx context.Context, id string, stale bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	wt, err := m.resolve(ctx, id)
	if err != nil {
		return err
	}
	if wt.Status != storage.WorktreeStatusActive && wt.Status != storage.WorktreeStatusFailed {
		return fmt.Errorf("worktree %s 状态为 %s，不能丢弃", wt.ID, wt.Status)
	}
	if m.inUse[wt.ID] {
		return fmt.Errorf("子任务正在使用 worktree %s，请等待完成后再丢弃", wt.ID)
	}

	source, dirty, err := m.worktreeState(ctx, wt)
	if err != nil {
		return err
	}
	if dirty {
		return fmt.Errorf("worktree 含未提交、未跟踪或已忽略的内容，已保留目录: %s", wt.Path)
	}
	branchDeleteFlag := "-D"
	if stale {
		if err := m.git(ctx, m.workspace, "merge-base", "--is-ancestor", source, "HEAD"); err != nil {
			return fmt.Errorf("无法确认 worktree 的提交已包含在当前分支，已保留目录: %w", err)
		}
		branchDeleteFlag = "-d"
	}
	if err := m.git(ctx, m.workspace, "worktree", "remove", wt.Path); err != nil {
		return fmt.Errorf("Git 未能移除 worktree，已保留供检查: %w", err)
	}
	if err := m.git(ctx, m.workspace, "branch", branchDeleteFlag, wt.Branch); err != nil {
		return fmt.Errorf("删除分支 %s 失败: %w", wt.Branch, err)
	}
	return m.repo.UpdateStatus(ctx, wt.ID, storage.WorktreeStatusDiscarded, "")
}

// CleanupStale 清理超期且提交已经进入当前分支的干净 checkout。
func (m *WorktreeManager) CleanupStale(ctx context.Context, maxAge time.Duration) {
	if maxAge <= 0 {
		maxAge = defaultStaleWorktree
	}
	stale, err := m.repo.ListStaleActive(ctx, time.Now().UTC().Add(-maxAge))
	if err != nil {
		return
	}
	for i := range stale {
		if err := m.discard(ctx, stale[i].ID, true); err != nil {
			continue
		}
	}
}

// resolve 按 worktree ID 或子任务 ID 定位登记（工具入参两种都接受）。
func (m *WorktreeManager) resolve(ctx context.Context, idOrTask string) (*storage.Worktree, error) {
	idOrTask = strings.TrimSpace(idOrTask)
	if idOrTask == "" {
		return nil, fmt.Errorf("缺少 worktree ID")
	}
	wt, err := m.repo.Get(ctx, idOrTask)
	if err == nil {
		return wt, nil
	}
	if !errors.Is(err, storage.ErrNotFound) {
		return nil, err
	}
	list, err := m.repo.ListByTask(ctx, idOrTask)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("worktree %s 不存在: %w", idOrTask, storage.ErrNotFound)
	}
	return &list[len(list)-1], nil
}

// AttachRun 回填子智能体 Run 与隐藏会话 ID（执行开始后可调用）。
func (m *WorktreeManager) AttachRun(ctx context.Context, id, runID, convID string) error {
	return m.repo.AttachRun(ctx, id, runID, convID)
}

// git 执行 git 命令（参数数组、不经 shell）；stderr 一并包进错误便于人工定位。
func (m *WorktreeManager) git(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// gitOutput 执行 git 命令并返回 stdout。
func (m *WorktreeManager) gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}

// parseCount 解析 numstat 的计数字段（二进制文件为 "-" 时按 0）。
func parseCount(s string) (int, error) {
	if s == "-" {
		return 0, nil
	}
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return 0, err
	}
	return n, nil
}

type worktreeIDInput struct {
	ID string `json:"id" jsonschema_description:"worktree ID 或子任务 ID（subagent 事件回传的 worktreeId/taskId）"`
}

type worktreeMergeInput struct {
	ID       string `json:"id" jsonschema_description:"worktree ID 或子任务 ID"`
	Snapshot string `json:"snapshot" jsonschema_description:"审阅摘要中的完整 snapshot 值"`
}

// ReviewTool 创建 worktree_review 工具，返回待合并快照的摘要或当前改动预览。
func (m *WorktreeManager) ReviewTool() (tool.InvokableTool, error) {
	return utils.InferTool("worktree_review", "审阅并行子任务的 Git worktree。只有干净的已提交成果才会返回可用于合并的 snapshot。",
		func(ctx context.Context, in worktreeIDInput) (string, error) {
			return m.Diff(ctx, in.ID)
		})
}

// MergeTool 创建 worktree_merge 工具（高风险：逐次审批，M6 T5）。
func (m *WorktreeManager) MergeTool() (tool.InvokableTool, error) {
	return utils.InferTool("worktree_merge",
		"把已审阅的 Git worktree 提交合并回当前分支。提交或目标分支变化后应先重新审阅。冲突时保留现场。",
		func(ctx context.Context, in worktreeMergeInput) (string, error) {
			wt, err := m.resolve(ctx, in.ID)
			if err != nil {
				return "", err
			}
			if err := m.Merge(ctx, wt.ID, in.Snapshot); err != nil {
				return "", err
			}
			return fmt.Sprintf("已合并分支 %s 并清理 worktree %s", wt.Branch, wt.ID), nil
		})
}

// DiscardTool 创建 worktree_discard 工具（高风险：逐次审批，M6 T5）。
func (m *WorktreeManager) DiscardTool() (tool.InvokableTool, error) {
	return utils.InferTool("worktree_discard",
		"丢弃并行子任务的 Git worktree 与分支。存在未提交、未跟踪或已忽略内容时会保留目录。",
		func(ctx context.Context, in worktreeIDInput) (string, error) {
			wt, err := m.resolve(ctx, in.ID)
			if err != nil {
				return "", err
			}
			if err := m.Discard(ctx, wt.ID); err != nil {
				return "", err
			}
			return fmt.Sprintf("已丢弃 worktree %s（分支 %s）", wt.ID, wt.Branch), nil
		})
}
