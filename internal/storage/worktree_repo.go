package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Worktree 状态常量（M6 T5）。
const (
	WorktreeStatusActive    = "active"    // 已创建，子任务执行中/待人工收尾
	WorktreeStatusMerged    = "merged"    // 已合并回工作区分支
	WorktreeStatusDiscarded = "discarded" // 已丢弃（目录与分支已清理）
	WorktreeStatusFailed    = "failed"    // 终态失败（合并冲突等）
)

// Worktree Git Worktree 隔离登记（M6 T5，迁移 0010）。
// 一条记录对应一个 <workspace>/.worktrees/<task-id> 目录与 walle/task-<task-id> 分支。
type Worktree struct {
	ID         string     // 主键（UUID）
	TaskID     string     // 子任务 ID（决定目录与分支名）
	RunID      string     // 子智能体 Run ID
	ConvID     string     // 隐藏子会话 ID
	Path       string     // worktree 绝对路径
	Branch     string     // 分支名
	Status     string     // active / merged / discarded / failed
	Summary    string     // diff 变更摘要
	CreatedAt  time.Time  // 创建时间（UTC）
	FinishedAt *time.Time // 终态时间；active 为 NULL
}

// WorktreeRepo Worktree 登记数据访问。
type WorktreeRepo struct{ db *sql.DB }

// NewWorktreeRepo 创建 repo。
func NewWorktreeRepo(db *DB) *WorktreeRepo { return &WorktreeRepo{db: db.SQL} }

// Create 插入登记；ID/状态/时间缺省时补齐。
func (r *WorktreeRepo) Create(ctx context.Context, wt *Worktree) error {
	if wt.ID == "" {
		wt.ID = uuid.NewString()
	}
	if wt.Status == "" {
		wt.Status = WorktreeStatusActive
	}
	if wt.CreatedAt.IsZero() {
		wt.CreatedAt = time.Now().UTC()
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO worktrees
		(id, task_id, run_id, conv_id, path, branch, status, summary, created_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		wt.ID, wt.TaskID, wt.RunID, wt.ConvID, wt.Path, wt.Branch, wt.Status, wt.Summary,
		wt.CreatedAt, wt.FinishedAt)
	if err != nil {
		return fmt.Errorf("insert worktree: %w", err)
	}
	return nil
}

// Get 按 ID 查登记。
func (r *WorktreeRepo) Get(ctx context.Context, id string) (*Worktree, error) {
	row := r.db.QueryRowContext(ctx, worktreeColumns+` FROM worktrees WHERE id = ?`, id)
	wt, err := scanWorktree(row)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	return wt, err
}

// GetByTask 按子任务 ID 查最新一条登记。
func (r *WorktreeRepo) GetByTask(ctx context.Context, taskID string) (*Worktree, error) {
	row := r.db.QueryRowContext(ctx, worktreeColumns+` FROM worktrees WHERE task_id = ? ORDER BY created_at DESC LIMIT 1`, taskID)
	wt, err := scanWorktree(row)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	return wt, err
}

// ListByTask 返回子任务的全部登记（按创建时间）。
func (r *WorktreeRepo) ListByTask(ctx context.Context, taskID string) ([]Worktree, error) {
	rows, err := r.db.QueryContext(ctx, worktreeColumns+` FROM worktrees WHERE task_id = ? ORDER BY created_at ASC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Worktree
	for rows.Next() {
		wt, err := scanWorktree(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *wt)
	}
	return out, rows.Err()
}

// ListByStatus 按状态查登记（按创建时间）。
func (r *WorktreeRepo) ListByStatus(ctx context.Context, status string) ([]Worktree, error) {
	rows, err := r.db.QueryContext(ctx, worktreeColumns+` FROM worktrees WHERE status = ? ORDER BY created_at ASC`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Worktree
	for rows.Next() {
		wt, err := scanWorktree(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *wt)
	}
	return out, rows.Err()
}

// ListStaleActive 返回创建时间早于 before 的 active 登记（启动/定期清理用）。
func (r *WorktreeRepo) ListStaleActive(ctx context.Context, before time.Time) ([]Worktree, error) {
	rows, err := r.db.QueryContext(ctx, worktreeColumns+` FROM worktrees WHERE status = ? AND created_at < ? ORDER BY created_at ASC`,
		WorktreeStatusActive, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Worktree
	for rows.Next() {
		wt, err := scanWorktree(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *wt)
	}
	return out, rows.Err()
}

// CountActive 统计 active 登记数（并发上限控制）。
func (r *WorktreeRepo) CountActive(ctx context.Context) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM worktrees WHERE status = ?`, WorktreeStatusActive).Scan(&n); err != nil {
		return 0, fmt.Errorf("count active worktrees: %w", err)
	}
	return n, nil
}

// UpdateStatus 更新状态与摘要；转入非 active 状态时落 finished_at。
func (r *WorktreeRepo) UpdateStatus(ctx context.Context, id, status, summary string) error {
	var finishedAt any
	if status != WorktreeStatusActive {
		now := time.Now().UTC()
		finishedAt = now
	}
	_, err := r.db.ExecContext(ctx, `UPDATE worktrees SET status = ?, summary = ?, finished_at = ? WHERE id = ?`,
		status, summary, finishedAt, id)
	if err != nil {
		return fmt.Errorf("update worktree status: %w", err)
	}
	return nil
}

// AttachRun 回填子智能体 Run 与隐藏会话 ID。
func (r *WorktreeRepo) AttachRun(ctx context.Context, id, runID, convID string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE worktrees SET run_id = ?, conv_id = ? WHERE id = ?`, runID, convID, id)
	if err != nil {
		return fmt.Errorf("attach worktree run: %w", err)
	}
	return nil
}

const worktreeColumns = `SELECT id, task_id, run_id, conv_id, path, branch, status, summary, created_at, finished_at`

func scanWorktree(row interface{ Scan(...any) error }) (*Worktree, error) {
	var wt Worktree
	var finishedAt sql.NullTime
	if err := row.Scan(&wt.ID, &wt.TaskID, &wt.RunID, &wt.ConvID, &wt.Path, &wt.Branch,
		&wt.Status, &wt.Summary, &wt.CreatedAt, &finishedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if finishedAt.Valid {
		t := finishedAt.Time
		wt.FinishedAt = &t
	}
	return &wt, nil
}
