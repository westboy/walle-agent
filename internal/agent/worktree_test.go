package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	"walle-agent/internal/tools/builtin"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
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

func reviewedWorktreeSnapshot(t *testing.T, ctx context.Context, mgr *WorktreeManager, id string) string {
	t.Helper()
	diff, err := mgr.Diff(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return snapshotFromSummary(t, diff)
}

func snapshotFromSummary(t *testing.T, summary string) string {
	t.Helper()
	firstLine, _, _ := strings.Cut(summary, "\n")
	snapshot, ok := strings.CutPrefix(firstLine, "审阅快照 snapshot: ")
	if !ok || len(snapshot) != 64 {
		t.Fatalf("worktree review did not supply a snapshot:\n%s", summary)
	}
	return snapshot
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

func TestWorktreeRejectsUnsupportedSourceRoot(t *testing.T) {
	workspace := initGitRepo(t)
	otherRoot := t.TempDir()
	manager, _, db := newWorktreeTestManager(t, workspace)
	if !manager.SupportsWorkspace(workspace) {
		t.Fatal("manager should support its configured root")
	}
	if manager.SupportsWorkspace(otherRoot) {
		t.Fatal("manager must reject a different project root")
	}

	bus := eventbus.New(32)
	conversations := storage.NewConversationRepo(db)
	messages := storage.NewMessageRepo(db)
	modelCalls := 0
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: conversations, MsgRepo: messages,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) {
			modelCalls++
			return &probeModel{}, nil
		},
	})
	spawner := NewSubagentSpawner(engine, conversations, messages, bus)
	spawner.UseWorktrees(manager)
	parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m")}
	if err := conversations.Create(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{ConversationID: parent.ID, Workspace: otherRoot})
	if _, err := spawner.spawnOne(ctx, taskInput{Brief: "isolated"}, spawnOptions{worktree: true}); err == nil || !strings.Contains(err.Error(), "不支持") {
		t.Fatalf("unsupported worktree root error = %v", err)
	}
	if modelCalls != 0 {
		t.Fatal("unsupported worktree root must not start a child run")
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
	reviewTool, err := mgr.ReviewTool()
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
	review, err := reviewTool.InvokableRun(ctx, `{"id":"subtask-tool"}`)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotFromSummary(t, review)
	out, err := mergeTool.InvokableRun(ctx, fmt.Sprintf(`{"id":"subtask-tool","snapshot":%q}`, snapshot))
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
	snapshot := reviewedWorktreeSnapshot(t, ctx, mgr, wtMerge.ID)
	if err := mgr.Merge(ctx, wtMerge.ID, snapshot); err != nil {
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
	if err := mgr.Merge(ctx, wtMerge.ID, snapshot); err == nil {
		t.Fatal("expected error merging non-active worktree")
	}

	// 显式丢弃已提交成果时，主工作区不受影响、目录与分支清除。
	wtDiscard, err := mgr.Create(ctx, "subtask-discard")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDiscard.Path, "README.md"), []byte("discarded"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wtDiscard.Path, "add", "README.md")
	gitIn(t, wtDiscard.Path, "commit", "-m", "discard example")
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

	snapshot := reviewedWorktreeSnapshot(t, ctx, mgr, wt.ID)
	if err := mgr.Merge(ctx, wt.ID, snapshot); err == nil || !strings.Contains(err.Error(), "可能存在冲突") {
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

func TestWorktreeRejectsMergeAfterReviewChanges(t *testing.T) {
	ws := initGitRepo(t)
	mgr, repo, _ := newWorktreeTestManager(t, ws)
	ctx := context.Background()
	wt, err := mgr.Create(ctx, "subtask-stale-review")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := reviewedWorktreeSnapshot(t, ctx, mgr, wt.ID)
	gitIn(t, wt.Path, "commit", "--allow-empty", "-m", "source advanced")
	if err := mgr.Merge(ctx, wt.ID, snapshot); err == nil || !strings.Contains(err.Error(), "已过期") {
		t.Fatalf("expected changed source to invalidate review, got %v", err)
	}
	snapshot = reviewedWorktreeSnapshot(t, ctx, mgr, wt.ID)
	gitIn(t, ws, "switch", "-c", "another-target")
	if err := mgr.Merge(ctx, wt.ID, snapshot); err == nil || !strings.Contains(err.Error(), "已过期") {
		t.Fatalf("expected changed target branch to invalidate review, got %v", err)
	}
	row, err := repo.Get(ctx, wt.ID)
	if err != nil || row.Status != storage.WorktreeStatusActive {
		t.Fatalf("invalidated review must leave the worktree active, got %+v, %v", row, err)
	}
	if _, err := os.Stat(wt.Path); err != nil {
		t.Fatalf("invalidated review removed the checkout: %v", err)
	}
}

func TestWorktreePreservesLocalContentOnMergeAndCleanup(t *testing.T) {
	ws := initGitRepo(t)
	mgr, repo, db := newWorktreeTestManager(t, ws)
	ctx := context.Background()
	for _, scenario := range []struct {
		name  string
		files map[string]string
	}{
		{name: "tracked-and-untracked", files: map[string]string{"README.md": "changed", "new file.txt": "untracked"}},
		{name: "ignored", files: map[string]string{"local.cache": "ignored result"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			wt, err := mgr.Create(ctx, scenario.name)
			if err != nil {
				t.Fatal(err)
			}
			snapshot := reviewedWorktreeSnapshot(t, ctx, mgr, wt.ID)
			exclude := strings.TrimSpace(gitIn(t, wt.Path, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude"))
			file, err := os.OpenFile(exclude, os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := file.WriteString("\n*.cache\n"); err != nil {
				file.Close()
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			for name, contents := range scenario.files {
				if err := os.WriteFile(filepath.Join(wt.Path, name), []byte(contents), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := mgr.Merge(ctx, wt.ID, snapshot); err == nil || !strings.Contains(err.Error(), "已保留") {
				t.Fatalf("merge must retain local files, got %v", err)
			}
			if err := mgr.Discard(ctx, wt.ID); err == nil || !strings.Contains(err.Error(), "已保留") {
				t.Fatalf("discard must retain local files, got %v", err)
			}
			if _, err := mgr.Create(ctx, scenario.name); err == nil || !strings.Contains(err.Error(), "已保留") {
				t.Fatalf("repeat create must retain the existing checkout, got %v", err)
			}
			if _, err := db.SQL.ExecContext(ctx, `UPDATE worktrees SET created_at = ? WHERE id = ?`, time.Now().UTC().Add(-time.Hour), wt.ID); err != nil {
				t.Fatal(err)
			}
			mgr.CleanupStale(ctx, 30*time.Minute)
			row, err := repo.Get(ctx, wt.ID)
			if err != nil || row.Status != storage.WorktreeStatusActive {
				t.Fatalf("cleanup must leave the worktree active, got %+v, %v", row, err)
			}
			for name, want := range scenario.files {
				got, err := os.ReadFile(filepath.Join(wt.Path, name))
				if err != nil || string(got) != want {
					t.Fatalf("%s changed: %q, %v", name, got, err)
				}
			}
		})
	}
}

func TestWorktreeCleanupKeepsUnmergedCommits(t *testing.T) {
	ws := initGitRepo(t)
	mgr, repo, db := newWorktreeTestManager(t, ws)
	ctx := context.Background()
	wt, err := mgr.Create(ctx, "subtask-unmerged")
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt.Path, "commit", "--allow-empty", "-m", "unmerged result")
	if _, err := db.SQL.ExecContext(ctx, `UPDATE worktrees SET created_at = ? WHERE id = ?`, time.Now().UTC().Add(-time.Hour), wt.ID); err != nil {
		t.Fatal(err)
	}
	mgr.CleanupStale(ctx, 30*time.Minute)
	if got := strings.TrimSpace(gitIn(t, wt.Path, "log", "-1", "--format=%s")); got != "unmerged result" {
		t.Fatalf("automatic cleanup changed the unmerged commit: %q", got)
	}
	row, err := repo.Get(ctx, wt.ID)
	if err != nil || row.Status != storage.WorktreeStatusActive {
		t.Fatalf("unmerged work must stay active, got %+v, %v", row, err)
	}
}

func TestWorktreeCloseWaitsForRunningSubagent(t *testing.T) {
	ws := initGitRepo(t)
	mgr, _, _ := newWorktreeTestManager(t, ws)
	ctx := context.Background()
	wt, err := mgr.create(ctx, "subtask-running", true)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := reviewedWorktreeSnapshot(t, ctx, mgr, wt.ID)
	if err := mgr.Merge(ctx, wt.ID, snapshot); err == nil || !strings.Contains(err.Error(), "正在使用") {
		t.Fatalf("merge must wait for a running subagent, got %v", err)
	}
	if err := mgr.Discard(ctx, wt.ID); err == nil || !strings.Contains(err.Error(), "正在使用") {
		t.Fatalf("discard must wait for a running subagent, got %v", err)
	}
	mgr.release(wt.ID)
	if err := mgr.Discard(ctx, wt.ID); err != nil {
		t.Fatalf("finished worktree could not be discarded: %v", err)
	}
}

func TestWorktreeSubagentReadsItsCheckout(t *testing.T) {
	ws := initGitRepo(t)
	const checkedOut = "content committed to the child checkout"
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte(checkedOut), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, ws, "add", "a.txt")
	gitIn(t, ws, "commit", "-m", "worktree read fixture")
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("local parent edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr, _, db := newWorktreeTestManager(t, ws)
	bus := eventbus.New(32)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	reg := tools.NewRegistry()
	for name, newTool := range map[string]func(string) (tool.InvokableTool, error){
		"file_read": builtin.NewFileRead, "file_write": builtin.NewFileWrite, "shell_exec": builtin.NewShellExec,
	} {
		entry, err := newTool(ws)
		if err != nil {
			t.Fatal(err)
		}
		if err := reg.Register(tools.Entry{Name: name, Tool: entry, Risk: tools.RiskLow}); err != nil {
			t.Fatal(err)
		}
	}
	engine := NewEngine(EngineDeps{
		Bus: bus, ConvRepo: convRepo, MsgRepo: msgRepo, ToolReg: reg, Workspace: ws,
		ModelFactory: func(string, string) (model.ToolCallingChatModel, error) { return &probeModel{}, nil },
	})
	spawner := NewSubagentSpawner(engine, convRepo, msgRepo, bus)
	spawner.UseWorktrees(mgr)
	ctx := context.Background()
	parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(ctx, parent); err != nil {
		t.Fatal(err)
	}
	ch, unsub := bus.Subscribe("chat:event")
	defer unsub()
	ctx = tools.WithRunContext(ctx, &tools.RunContext{ConversationID: parent.ID, Workspace: ws})
	result, err := spawner.spawnOne(ctx, taskInput{Brief: "read file"}, spawnOptions{worktree: true})
	if err != nil || result.worktreeID == "" {
		t.Fatalf("isolated child did not run: %+v, %v", result, err)
	}
	for len(ch) > 0 {
		ev := (<-ch).(events.StreamEvent)
		if ev.Type != events.EventToolResult {
			continue
		}
		if out, _ := ev.Payload.(map[string]any)["output"].(string); !strings.Contains(out, checkedOut) {
			t.Fatalf("child read from the wrong checkout: %q", out)
		}
		return
	}
	t.Fatal("child tool result is missing")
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

type worktreeReceiptJournal struct {
	result storage.FinishTaskOperationInput
}

func (j *worktreeReceiptJournal) BeginOperation(_ context.Context, _ storage.TaskOperationInput) (*storage.TaskOperation, error) {
	return &storage.TaskOperation{ID: "operation"}, nil
}

func (j *worktreeReceiptJournal) FinishOperation(_ context.Context, result storage.FinishTaskOperationInput) error {
	j.result = result
	return nil
}

func TestWorktreeRegistrationFailurePreservesCreatedCheckout(t *testing.T) {
	ws := initGitRepo(t)
	mgr, repo, db := newWorktreeTestManager(t, ws)
	ctx := context.Background()
	if _, err := db.SQL.ExecContext(ctx, `CREATE TRIGGER reject_worktree_registration BEFORE INSERT ON worktrees
		BEGIN SELECT RAISE(ABORT, 'injected worktree registration failure'); END`); err != nil {
		t.Fatal(err)
	}

	const taskID = "subtask-register-failed"
	_, err := mgr.Create(ctx, taskID)
	if err == nil {
		t.Fatal("expected worktree registration failure")
	}
	var unknown interface {
		error
		worktreeRegistrationUnknown()
	}
	if !errors.As(err, &unknown) {
		t.Fatalf("error = %T %v, want typed worktree registration unknown", err, err)
	}
	if errors.Is(err, tools.ErrToolNotStarted) {
		t.Fatalf("registration failure must not claim the worktree was not started: %v", err)
	}
	for _, want := range []string{"登记结果未确认", ".worktrees/" + taskID, "walle/task-" + taskID, "不要原样重试"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %q, want %q", err, want)
		}
	}
	if strings.Contains(err.Error(), ws) {
		t.Fatalf("error must not expose the absolute workspace path: %q", err)
	}

	path := worktreePath(ws, taskID)
	if info, statErr := os.Stat(path); statErr != nil || !info.IsDir() {
		t.Fatalf("created worktree must be preserved: info=%+v err=%v", info, statErr)
	}
	if branches := gitIn(t, ws, "branch", "--list", worktreeBranch(taskID)); !strings.Contains(branches, worktreeBranch(taskID)) {
		t.Fatalf("created branch must be preserved: %q", branches)
	}
	if worktrees := gitIn(t, ws, "worktree", "list", "--porcelain"); !strings.Contains(worktrees, filepath.ToSlash(path)) {
		t.Fatalf("git worktree registration missing from git output: %q", worktrees)
	}
	rows, listErr := repo.ListByTask(ctx, taskID)
	if listErr != nil || len(rows) != 0 {
		t.Fatalf("failed registration must not create a DB row: rows=%+v err=%v", rows, listErr)
	}
}

func TestTaskBatchWorktreeRegistrationFailureReportsUnknown(t *testing.T) {
	ws := initGitRepo(t)
	mgr, _, db := newWorktreeTestManager(t, ws)
	ctx := context.Background()
	if _, err := db.SQL.ExecContext(ctx, `CREATE TRIGGER reject_worktree_registration BEFORE INSERT ON worktrees
		BEGIN SELECT RAISE(ABORT, 'injected worktree registration failure'); END`); err != nil {
		t.Fatal(err)
	}

	bus := eventbus.New(32)
	convRepo := storage.NewConversationRepo(db)
	msgRepo := storage.NewMessageRepo(db)
	spawner := NewSubagentSpawner(nil, convRepo, msgRepo, bus)
	spawner.UseWorktrees(mgr)
	batchTool, err := spawner.BatchTool()
	if err != nil {
		t.Fatal(err)
	}
	parent := &storage.Conversation{Title: "parent", ModelID: MakeModelRef("p", "m")}
	if err := convRepo.Create(ctx, parent); err != nil {
		t.Fatal(err)
	}
	journal := &worktreeReceiptJournal{}
	ctx = tools.WithRunContext(ctx, &tools.RunContext{
		PermissionMode: tools.PermAuto, RunID: "run", ConversationID: parent.ID, Workspace: ws, WorkspaceBound: true,
		OperationJournal: journal,
	})
	entry := tools.Entry{Name: "task_batch", Identity: "task_batch", Risk: tools.RiskMedium, Effect: tools.EffectOpaque, Tool: batchTool}
	out, err := tools.ExecuteGuarded(ctx, entry, `{"tasks":[{"brief":"isolated","worktree":true}],"maxParallel":1}`, nil)
	if err != nil {
		t.Fatalf("worktree registration uncertainty must remain non-fatal: %v", err)
	}
	if journal.result.Status != storage.TaskOperationUnknown || journal.result.NotStarted {
		t.Fatalf("receipt = %+v, want unknown/not not_started", journal.result)
	}
	var evidence tools.EffectEvidence
	if err := json.Unmarshal([]byte(journal.result.Evidence), &evidence); err != nil {
		t.Fatal(err)
	}
	if evidence.Reason != "worktree_registration_unknown" {
		t.Fatalf("evidence = %+v", evidence)
	}
	if !strings.Contains(out, "启动结果待核对") || strings.Contains(out, "未启动") || strings.Contains(out, ws) {
		t.Fatalf("unsafe or misleading batch result: %q", out)
	}
	if !strings.Contains(out, ".worktrees/") || !strings.Contains(out, "git worktree list") {
		t.Fatalf("batch result must retain safe inspection guidance: %q", out)
	}
	var childConversations int
	if err := db.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM conversations WHERE archived = 1`).Scan(&childConversations); err != nil {
		t.Fatal(err)
	}
	if childConversations != 0 {
		t.Fatalf("child conversation must not start after worktree registration uncertainty, got %d", childConversations)
	}
}
