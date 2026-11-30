package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/storage"
)

// initGitRepo 创建带初始提交的临时 git 仓库（worktree 需要 HEAD 存在）。
func initGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "walle@test.local")
	run("config", "user.name", "walle-test")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")
	return dir
}

// gitIn 在指定目录执行 git 并返回合并输出。
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// newWorktreeTestManager 创建连库的 WorktreeManager（独立数据目录，返回 DB 以便测试直接 SQL）。
func newWorktreeTestManager(t *testing.T, workspace string) (*WorktreeManager, *storage.WorktreeRepo, *storage.DB) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	repo := storage.NewWorktreeRepo(db)
	return NewWorktreeManager(workspace, repo), repo, db
}

// TestWorktreePathAndBranch 覆盖路径/分支生成纯函数契约（M6 D2 固定约定 + 安全收敛）。
func TestWorktreePathAndBranch(t *testing.T) {
	ws := filepath.Join("F:", "ws")
	if got := worktreePath(ws, "subtask-1"); got != filepath.Join(ws, ".worktrees", "subtask-1") {
		t.Fatalf("worktreePath = %s", got)
	}
	if got := worktreeBranch("subtask-1"); got != "walle/task-subtask-1" {
		t.Fatalf("worktreeBranch = %s", got)
	}
	// 非法字符收敛为 '-'（防路径穿越与分支名注入）
	if got := sanitizeTaskID("a/b\\c d"); got != "a-b-c-d" {
		t.Fatalf("sanitizeTaskID = %s", got)
	}
	if got := sanitizeTaskID("  "); got != "unknown" {
		t.Fatalf("sanitizeTaskID(empty) = %s", got)
	}
}

// TestWorktreeMergeDiscardTools 覆盖工具入口：入参解析、按 worktree ID 或任务 ID 定位、状态文案。
func TestWorktreeMergeDiscardTools(t *testing.T) {
	ws := initGitRepo(t)
	mgr, _, _ := newWorktreeTestManager(t, ws)
	ctx := context.Background()

	mergeTool, err := mgr.MergeTool()
	if err != nil {
		t.Fatal(err)
	}
	discardTool, err := mgr.DiscardTool()
	if err != nil {
		t.Fatal(err)
	}

	// 未知 ID 报错（不透传到 panic）
	if _, err := mergeTool.InvokableRun(ctx, `{"id":"nope"}`); err == nil {
		t.Fatal("expected error for unknown worktree id")
	}
	if _, err := discardTool.InvokableRun(ctx, `{"id":""}`); err == nil {
		t.Fatal("expected error for empty id")
	}

	// 按任务 ID（而非 UUID）走合并收尾
	wt, err := mgr.Create(ctx, "subtask-tool")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "README.md"), []byte("tool-merge"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt.Path, "add", ".")
	gitIn(t, wt.Path, "commit", "-m", "tool change")
	out, err := mergeTool.InvokableRun(ctx, `{"id":"subtask-tool"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, wt.Branch) {
		t.Fatalf("merge tool output should mention branch: %s", out)
	}
	data, _ := os.ReadFile(filepath.Join(ws, "README.md"))
	if string(data) != "tool-merge" {
		t.Fatalf("merge via tool should apply change: %q", data)
	}

	// 已合并的 worktree 再丢弃被拒绝（状态机约束）
	if _, err := discardTool.InvokableRun(ctx, `{"id":"subtask-tool"}`); err == nil {
		t.Fatal("expected error discarding merged worktree")
	}
}

// TestWorktreeCreateAndDiff 覆盖：git 仓库建 worktree → 落库 active → diff 摘要（含未跟踪文件）。
func TestWorktreeCreateAndDiff(t *testing.T) {
	ws := initGitRepo(t)
	mgr, repo, _ := newWorktreeTestManager(t, ws)

	if !mgr.IsGitRepo() {
		t.Fatal("expected git repo detection")
	}
	wt, err := mgr.Create(context.Background(), "subtask-1")
	if err != nil {
		t.Fatal(err)
	}
	if wt.Path != worktreePath(ws, "subtask-1") || wt.Branch != worktreeBranch("subtask-1") {
		t.Fatalf("unexpected worktree record: %+v", wt)
	}
	if wt.Status != storage.WorktreeStatusActive {
		t.Fatalf("status = %s", wt.Status)
	}
	if fi, err := os.Stat(wt.Path); err != nil || !fi.IsDir() {
		t.Fatalf("worktree dir missing: %v", err)
	}
	if branches := gitIn(t, ws, "branch", "--list", wt.Branch); !strings.Contains(branches, wt.Branch) {
		t.Fatalf("branch not created: %s", branches)
	}
	row, err := repo.Get(context.Background(), wt.ID)
	if err != nil || row.Status != storage.WorktreeStatusActive {
		t.Fatalf("repo row: %v %+v", err, row)
	}

	// worktree 内改动：修改已跟踪文件 + 新增未跟踪文件
	if err := os.WriteFile(filepath.Join(wt.Path, "README.md"), []byte("base\nmore"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "new.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff, err := mgr.Diff(context.Background(), wt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "README.md") || !strings.Contains(diff, "new.txt") || !strings.Contains(diff, "合计") {
		t.Fatalf("diff summary missing content:\n%s", diff)
	}

	// 已提交改动同样进摘要（基准为分叉点 merge-base，非 HEAD）
	gitIn(t, wt.Path, "add", ".")
	gitIn(t, wt.Path, "commit", "-m", "child commit")
	diff2, err := mgr.Diff(context.Background(), wt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff2, "README.md") || !strings.Contains(diff2, "new.txt") {
		t.Fatalf("committed changes should appear in diff:\n%s", diff2)
	}

	// worktree 目录被写入仓库本地 exclude，不污染主工作区 git status
	statusOut := gitIn(t, ws, "status", "--porcelain")
	if strings.Contains(statusOut, worktreesDirName) {
		t.Fatalf(".worktrees should be excluded from git status:\n%s", statusOut)
	}

	// 无改动时摘要明确提示
	empty, err := mgr.Create(context.Background(), "subtask-empty")
	if err != nil {
		t.Fatal(err)
	}
	diffEmpty, err := mgr.Diff(context.Background(), empty.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diffEmpty, "无文件变更") {
		t.Fatalf("expected empty diff notice, got:\n%s", diffEmpty)
	}
	// 清理
	if err := mgr.Discard(context.Background(), empty.ID); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Discard(context.Background(), wt.ID); err != nil {
		t.Fatal(err)
	}
}

// TestWorktreeMergeAndDiscard 覆盖：合并把提交带入主工作区并落 merged；丢弃删目录与分支落 discarded。
func TestWorktreeMergeAndDiscard(t *testing.T) {
	ws := initGitRepo(t)
	mgr, repo, _ := newWorktreeTestManager(t, ws)
	ctx := context.Background()

	// 合并路径：worktree 内提交 → merge → 主工作区可见、状态 merged、目录摘除
	wtMerge, err := mgr.Create(ctx, "subtask-merge")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtMerge.Path, "README.md"), []byte("merged-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wtMerge.Path, "add", ".")
	gitIn(t, wtMerge.Path, "commit", "-m", "change")
	if err := mgr.Merge(ctx, wtMerge.ID); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(ws, "README.md"))
	if err != nil || string(data) != "merged-content" {
		t.Fatalf("merge should bring change into workspace: %q %v", data, err)
	}
	row, _ := repo.Get(ctx, wtMerge.ID)
	if row.Status != storage.WorktreeStatusMerged || row.FinishedAt == nil {
		t.Fatalf("merged row wrong: %+v", row)
	}
	if _, err := os.Stat(wtMerge.Path); !os.IsNotExist(err) {
		t.Fatal("worktree dir should be removed after merge")
	}
	// 重复合并被拒绝（状态机约束）
	if err := mgr.Merge(ctx, wtMerge.ID); err == nil {
		t.Fatal("expected error merging non-active worktree")
	}

	// 丢弃路径：worktree 内改动 → discard → 主工作区不受影响、目录与分支清除
	wtDiscard, err := mgr.Create(ctx, "subtask-discard")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDiscard.Path, "README.md"), []byte("discarded"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Discard(ctx, wtDiscard.ID); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(ws, "README.md"))
	if string(data) != "merged-content" {
		t.Fatalf("discard must not touch workspace: %q", data)
	}
	if _, err := os.Stat(wtDiscard.Path); !os.IsNotExist(err) {
		t.Fatal("worktree dir should be removed after discard")
	}
	if branches := gitIn(t, ws, "branch", "--list", wtDiscard.Branch); strings.Contains(branches, wtDiscard.Branch) {
		t.Fatalf("branch should be deleted: %s", branches)
	}
	row, _ = repo.Get(ctx, wtDiscard.ID)
	if row.Status != storage.WorktreeStatusDiscarded {
		t.Fatalf("discarded row wrong: %+v", row)
	}
}

// TestWorktreeMergeConflict 覆盖：冲突即停、保留 worktree 与分支、状态保持 active 交人工（M6 风险对策）。
func TestWorktreeMergeConflict(t *testing.T) {
	ws := initGitRepo(t)
	mgr, repo, _ := newWorktreeTestManager(t, ws)
	ctx := context.Background()

	wt, err := mgr.Create(ctx, "subtask-conflict")
	if err != nil {
		t.Fatal(err)
	}
	// 主工作区先行提交一个冲突变更
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("main-side"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, ws, "add", ".")
	gitIn(t, ws, "commit", "-m", "main change")
	// worktree 侧对同一文件做不同变更并提交
	if err := os.WriteFile(filepath.Join(wt.Path, "README.md"), []byte("branch-side"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt.Path, "add", ".")
	gitIn(t, wt.Path, "commit", "-m", "branch change")

	if err := mgr.Merge(ctx, wt.ID); err == nil {
		t.Fatal("expected merge conflict error")
	}
	// 冲突后现场保留：目录在、分支在、状态仍 active
	if _, err := os.Stat(wt.Path); err != nil {
		t.Fatalf("worktree should be kept after conflict: %v", err)
	}
	row, _ := repo.Get(ctx, wt.ID)
	if row.Status != storage.WorktreeStatusActive {
		t.Fatalf("status should stay active after conflict, got %s", row.Status)
	}
	// 人工可丢弃收尾
	if err := mgr.Discard(ctx, wt.ID); err != nil {
		t.Fatal(err)
	}
}

// TestWorktreeNonGitRepoDegrade 覆盖：非 git 工作区 IsGitRepo=false、Create 返回 ErrNotGitRepo（M6 D2 降级）。
func TestWorktreeNonGitRepoDegrade(t *testing.T) {
	ws := t.TempDir()
	mgr, _, _ := newWorktreeTestManager(t, ws)
	if mgr.IsGitRepo() {
		t.Fatal("temp dir should not be a git repo")
	}
	if _, err := mgr.Create(context.Background(), "subtask-x"); !errors.Is(err, ErrNotGitRepo) {
		t.Fatalf("expected ErrNotGitRepo, got %v", err)
	}
}

// TestWorktreeConcurrencyCapAndCleanup 覆盖：并发上限 5 拒绝第 6 个；CleanupStale 清理超期 active。
func TestWorktreeConcurrencyCapAndCleanup(t *testing.T) {
	ws := initGitRepo(t)
	mgr, repo, db := newWorktreeTestManager(t, ws)
	ctx := context.Background()

	var ids []string
	for i := 1; i <= maxActiveWorktrees; i++ {
		wt, err := mgr.Create(ctx, "subtask-cap-"+string(rune('0'+i)))
		if err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
		ids = append(ids, wt.ID)
	}
	if _, err := mgr.Create(ctx, "subtask-cap-6"); err == nil {
		t.Fatal("expected cap error on 6th worktree")
	}
	n, _ := repo.CountActive(ctx)
	if n != maxActiveWorktrees {
		t.Fatalf("CountActive = %d, want %d", n, maxActiveWorktrees)
	}

	// 回填 created_at 模拟超期（repo 无此写方法，测试经底层连接执行）
	staleBefore := time.Now().UTC().Add(-time.Hour)
	if _, err := db.SQL.ExecContext(ctx, `UPDATE worktrees SET created_at = ? WHERE status = ?`,
		staleBefore, storage.WorktreeStatusActive); err != nil {
		t.Fatal(err)
	}
	mgr.CleanupStale(ctx, 30*time.Minute)
	n, _ = repo.CountActive(ctx)
	if n != 0 {
		t.Fatalf("CleanupStale should discard all stale, CountActive = %d", n)
	}
	for _, id := range ids {
		row, err := repo.Get(ctx, id)
		if err != nil || row.Status != storage.WorktreeStatusDiscarded {
			t.Fatalf("row %s should be discarded: %v %+v", id, err, row)
		}
	}
}
