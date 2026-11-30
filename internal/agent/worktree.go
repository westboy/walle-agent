package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

// 并发 worktree 上限（M6 T5：防磁盘膨胀）与启动/批量结束时的 stale 清理阈值。
const (
	maxActiveWorktrees   = 5
	defaultStaleWorktree = 24 * time.Hour
	worktreesDirName     = ".worktrees"
	worktreeBranchPrefix = "walle/task-"
)

// ErrNotGitRepo 表示 workspace 不是 git 仓库（M6 D2：降级为共享执行）。
var ErrNotGitRepo = errors.New("workspace is not a git repository")

// WorktreeManager 管理 Git Worktree 隔离（M6 T5）。
// 目录固定 <workspace>/.worktrees/<task-id>，分支固定 walle/task-<task-id>（M6 D2）：
// worktree 天然落在 workspace 内，tools.ResolvePath 校验直接放行，内置工具零改动。
// 全部 git 调用以参数数组执行、不经 shell，防注入。
type WorktreeManager struct {
	workspace string
	repo      *storage.WorktreeRepo

	mu sync.Mutex // 串行化「查活跃数 → 建 worktree」，防并发超限
}

// NewWorktreeManager 创建 Worktree 管理器。
func NewWorktreeManager(workspace string, repo *storage.WorktreeRepo) *WorktreeManager {
	return &WorktreeManager{workspace: workspace, repo: repo}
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
	if out == "" {
		return "unknown"
	}
	return out
}

// IsGitRepo 判断 workspace 是否处于 git 工作区（非 git 目录降级共享执行，M6 D2）。
func (m *WorktreeManager) IsGitRepo() bool {
	if m.workspace == "" {
		return false
	}
	return exec.Command("git", "-C", m.workspace, "rev-parse", "--is-inside-work-tree").Run() == nil
}

// Create 为子任务创建 worktree 与分支并落库；超并发上限或 git 失败时返回错误。
func (m *WorktreeManager) Create(ctx context.Context, taskID string) (*storage.Worktree, error) {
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
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create .worktrees dir: %w", err)
	}
	m.excludeWorktreesDir()
	// 同 taskID 重试：先清理残留目录再建
	if _, err := os.Stat(path); err == nil {
		_ = m.git(ctx, m.workspace, "worktree", "remove", "--force", path)
		_ = os.RemoveAll(path)
	}
	if err := m.git(ctx, m.workspace, "worktree", "add", path, "-b", branch); err != nil {
		return nil, fmt.Errorf("git worktree add: %w", err)
	}

	wt := &storage.Worktree{TaskID: taskID, Path: path, Branch: branch, Status: storage.WorktreeStatusActive}
	if err := m.repo.Create(ctx, wt); err != nil {
		// 落库失败回滚 git 侧，避免残留目录
		_ = m.git(ctx, m.workspace, "worktree", "remove", "--force", path)
		_ = os.RemoveAll(path)
		return nil, err
	}
	return wt, nil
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

// Diff 返回 worktree 相对分叉点的变更摘要：文件清单 + 增删行数统计。
// 基准取 worktree 分支与主工作区当前分支的 merge-base，同时覆盖已提交与未提交改动。
func (m *WorktreeManager) Diff(ctx context.Context, id string) (string, error) {
	wt, err := m.resolve(ctx, id)
	if err != nil {
		return "", err
	}
	base, err := m.diffBase(ctx, wt)
	if err != nil {
		return "", fmt.Errorf("git diff: %w", err)
	}
	numstat, err := m.gitOutput(ctx, wt.Path, "diff", "--numstat", base)
	if err != nil {
		return "", fmt.Errorf("git diff: %w", err)
	}
	untracked, err := m.gitOutput(ctx, wt.Path, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return "", fmt.Errorf("git ls-files: %w", err)
	}

	var sb strings.Builder
	added, removed := 0, 0
	hasTracked := false
	for _, line := range strings.Split(strings.TrimSpace(numstat), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		hasTracked = true
		fmt.Fprintf(&sb, "- %s (+%s/-%s)\n", fields[2], fields[0], fields[1])
		a, _ := parseCount(fields[0])
		r, _ := parseCount(fields[1])
		added += a
		removed += r
	}
	for _, line := range strings.Split(strings.TrimSpace(untracked), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fmt.Fprintf(&sb, "- %s (新增未跟踪)\n", strings.TrimSpace(line))
	}
	if !hasTracked && sb.Len() == 0 {
		return "（无文件变更）", nil
	}
	fmt.Fprintf(&sb, "合计 +%d/-%d 行", added, removed)
	return sb.String(), nil
}

// diffBase 取 diff 基准：worktree 分支与主工作区当前分支的 merge-base（分叉点）。
// 取不到（detached HEAD 等）时退化为 "HEAD"——仅统计未提交改动。
func (m *WorktreeManager) diffBase(ctx context.Context, wt *storage.Worktree) (string, error) {
	mainBranch, err := m.gitOutput(ctx, m.workspace, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "HEAD", nil
	}
	mainBranch = strings.TrimSpace(mainBranch)
	if mainBranch == "" || mainBranch == "HEAD" {
		return "HEAD", nil
	}
	base, err := m.gitOutput(ctx, wt.Path, "merge-base", "HEAD", mainBranch)
	if err != nil {
		return "HEAD", nil
	}
	if base = strings.TrimSpace(base); base != "" {
		return base, nil
	}
	return "HEAD", nil
}

// Merge 把 worktree 分支合并回当前工作区；冲突时返回错误并保留 worktree 待人工处理（M6 T5 风险对策）。
func (m *WorktreeManager) Merge(ctx context.Context, id string) error {
	wt, err := m.resolve(ctx, id)
	if err != nil {
		return err
	}
	if wt.Status != storage.WorktreeStatusActive {
		return fmt.Errorf("worktree %s 状态为 %s，不能合并", wt.ID, wt.Status)
	}
	if err := m.git(ctx, m.workspace, "merge", "--no-ff", "-m", "walle: merge "+wt.Branch, wt.Branch); err != nil {
		// 冲突即停：不 force、不动 worktree，状态保持 active 交人工
		return fmt.Errorf("合并 %s 失败（可能存在冲突，worktree 已保留待人工处理）: %w", wt.Branch, err)
	}
	// 合并成功后摘除 worktree 目录（提交已在主仓库历史中，不丢代码）
	if err := m.git(ctx, m.workspace, "worktree", "remove", "--force", wt.Path); err != nil {
		_ = os.RemoveAll(wt.Path)
	}
	return m.repo.UpdateStatus(ctx, wt.ID, storage.WorktreeStatusMerged, "")
}

// Discard 丢弃 worktree：删除目录与分支，状态落库 discarded。
func (m *WorktreeManager) Discard(ctx context.Context, id string) error {
	wt, err := m.resolve(ctx, id)
	if err != nil {
		return err
	}
	if wt.Status != storage.WorktreeStatusActive && wt.Status != storage.WorktreeStatusFailed {
		return fmt.Errorf("worktree %s 状态为 %s，不能丢弃", wt.ID, wt.Status)
	}

	removeErr := m.git(ctx, m.workspace, "worktree", "remove", "--force", wt.Path)
	if _, statErr := os.Stat(wt.Path); statErr == nil {
		// git 元数据异常时兜底删目录
		_ = os.RemoveAll(wt.Path)
	}
	if removeErr != nil {
		if _, statErr := os.Stat(wt.Path); statErr == nil {
			return fmt.Errorf("清理 worktree 目录 %s 失败: %w", wt.Path, removeErr)
		}
	}
	// 分支删除尽力而为：分支不存在（仓库被重建）不视为失败
	if err := m.git(ctx, m.workspace, "branch", "-D", wt.Branch); err != nil &&
		!strings.Contains(err.Error(), "not found") {
		return fmt.Errorf("删除分支 %s 失败: %w", wt.Branch, err)
	}
	return m.repo.UpdateStatus(ctx, wt.ID, storage.WorktreeStatusDiscarded, "")
}

// CleanupStale 清理创建超过 maxAge 的 active worktree（启动与每次批量结束时调用，M6 T5）。
func (m *WorktreeManager) CleanupStale(ctx context.Context, maxAge time.Duration) {
	if maxAge <= 0 {
		maxAge = defaultStaleWorktree
	}
	stale, err := m.repo.ListStaleActive(ctx, time.Now().UTC().Add(-maxAge))
	if err != nil {
		return
	}
	for i := range stale {
		if err := m.Discard(ctx, stale[i].ID); err != nil {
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

// MergeTool 创建 worktree_merge 工具（高风险：逐次审批，M6 T5）。
func (m *WorktreeManager) MergeTool() (tool.InvokableTool, error) {
	return utils.InferTool("worktree_merge",
		"把并行子任务的 Git worktree 分支合并回当前工作区。冲突时返回错误并保留现场，不要重复合并。",
		func(ctx context.Context, in worktreeIDInput) (string, error) {
			wt, err := m.resolve(ctx, in.ID)
			if err != nil {
				return "", err
			}
			if err := m.Merge(ctx, wt.ID); err != nil {
				return "", err
			}
			return fmt.Sprintf("已合并分支 %s 并清理 worktree %s", wt.Branch, wt.ID), nil
		})
}

// DiscardTool 创建 worktree_discard 工具（高风险：逐次审批，M6 T5）。
func (m *WorktreeManager) DiscardTool() (tool.InvokableTool, error) {
	return utils.InferTool("worktree_discard",
		"丢弃并行子任务的 Git worktree：删除目录与分支，其上的未提交改动一并丢失。",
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
