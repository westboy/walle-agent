package storage

import (
	"context"
	"errors"
	"testing"
	"time"
)

func newWorktreeTestRepo(t *testing.T) *WorktreeRepo {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return NewWorktreeRepo(db)
}

// TestWorktreeRepoCRUD 覆盖登记生命周期：默认值、查询、状态流转与 finished_at 语义。
func TestWorktreeRepoCRUD(t *testing.T) {
	repo := newWorktreeTestRepo(t)
	ctx := context.Background()

	wt := &Worktree{TaskID: "subtask-1", Path: "/ws/.worktrees/subtask-1", Branch: "walle/task-subtask-1"}
	if err := repo.Create(ctx, wt); err != nil {
		t.Fatal(err)
	}
	if wt.ID == "" {
		t.Fatal("Create should assign ID")
	}
	if wt.Status != WorktreeStatusActive || wt.CreatedAt.IsZero() || wt.FinishedAt != nil {
		t.Fatalf("unexpected defaults: %+v", wt)
	}

	got, err := repo.Get(ctx, wt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TaskID != "subtask-1" || got.Path != wt.Path || got.Branch != wt.Branch {
		t.Fatalf("round-trip mismatch: %+v", got)
	}

	byTask, err := repo.GetByTask(ctx, "subtask-1")
	if err != nil {
		t.Fatal(err)
	}
	if byTask.ID != wt.ID {
		t.Fatalf("GetByTask returned %s, want %s", byTask.ID, wt.ID)
	}

	if err := repo.AttachRun(ctx, wt.ID, "run-1", "conv-1"); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.Get(ctx, wt.ID)
	if got.RunID != "run-1" || got.ConvID != "conv-1" {
		t.Fatalf("AttachRun not persisted: %+v", got)
	}

	active, err := repo.CountActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if active != 1 {
		t.Fatalf("CountActive = %d, want 1", active)
	}

	// 终态落 finished_at，并退出 active 统计
	if err := repo.UpdateStatus(ctx, wt.ID, WorktreeStatusMerged, "+3/-1"); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.Get(ctx, wt.ID)
	if got.Status != WorktreeStatusMerged || got.Summary != "+3/-1" || got.FinishedAt == nil {
		t.Fatalf("merged state wrong: %+v", got)
	}
	active, _ = repo.CountActive(ctx)
	if active != 0 {
		t.Fatalf("CountActive after merge = %d, want 0", active)
	}

	// 回到 active 时 finished_at 清空
	if err := repo.UpdateStatus(ctx, wt.ID, WorktreeStatusActive, ""); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.Get(ctx, wt.ID)
	if got.FinishedAt != nil {
		t.Fatal("FinishedAt should be cleared back to active")
	}

	// 不存在 ID 返回 ErrNotFound
	if _, err := repo.Get(ctx, "no-such-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

// TestWorktreeRepoListAndStale 覆盖按任务/状态列表与超期 active 查询（CleanupStale 的取数来源）。
func TestWorktreeRepoListAndStale(t *testing.T) {
	repo := newWorktreeTestRepo(t)
	ctx := context.Background()

	old := &Worktree{TaskID: "t-old", Path: "/p1", Branch: "b1", CreatedAt: time.Now().UTC().Add(-48 * time.Hour)}
	if err := repo.Create(ctx, old); err != nil {
		t.Fatal(err)
	}
	fresh := &Worktree{TaskID: "t-fresh", Path: "/p2", Branch: "b2"}
	if err := repo.Create(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateStatus(ctx, fresh.ID, WorktreeStatusDiscarded, ""); err != nil {
		t.Fatal(err)
	}

	byTask, err := repo.ListByTask(ctx, "t-old")
	if err != nil || len(byTask) != 1 || byTask[0].ID != old.ID {
		t.Fatalf("ListByTask: %v %+v", err, byTask)
	}

	actives, err := repo.ListByStatus(ctx, WorktreeStatusActive)
	if err != nil {
		t.Fatal(err)
	}
	if len(actives) != 1 || actives[0].ID != old.ID {
		t.Fatalf("ListByStatus(active) = %+v", actives)
	}

	stale, err := repo.ListStaleActive(ctx, time.Now().UTC().Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) != 1 || stale[0].ID != old.ID {
		t.Fatalf("ListStaleActive should return only the 48h-old row, got %+v", stale)
	}

	// 同一任务多条登记时 GetByTask 取最新
	second := &Worktree{TaskID: "t-old", Path: "/p3", Branch: "b3", CreatedAt: time.Now().UTC()}
	if err := repo.Create(ctx, second); err != nil {
		t.Fatal(err)
	}
	latest, err := repo.GetByTask(ctx, "t-old")
	if err != nil {
		t.Fatal(err)
	}
	if latest.ID != second.ID {
		t.Fatalf("GetByTask should return latest, got %s want %s", latest.ID, second.ID)
	}
}
