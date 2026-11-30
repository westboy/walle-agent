package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Task 后台/调度任务（M3）。
type Task struct {
	ID             string
	Type           string // background / cron / idle / once
	Status         string // pending / running / done / error / cancelled
	ConversationID string // 目标会话（调度任务执行时投递到这里）
	RunID          string
	PresetID       string
	Prompt         string
	ScheduleCron   string
	IdleOnly       bool
	ResultSummary  string
	NextRunAt      *time.Time
	CreatedAt      time.Time
	FinishedAt     *time.Time
}

// 任务类型与状态常量。
const (
	TaskBackground = "background"
	TaskCron       = "cron"
	TaskIdle       = "idle"
	TaskOnce       = "once"

	TaskPending   = "pending"
	TaskRunning   = "running"
	TaskDone      = "done"
	TaskError     = "error"
	TaskCancelled = "cancelled"
)

// TaskRepo 任务数据访问。
type TaskRepo struct{ db *sql.DB }

// NewTaskRepo 创建任务 repo。
func NewTaskRepo(db *DB) *TaskRepo { return &TaskRepo{db: db.SQL} }

// Create 插入任务；ID/时间自动填充。
func (r *TaskRepo) Create(ctx context.Context, t *Task) error {
	if t.ID == "" {
		t.ID = uuid.NewString()
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now().UTC()
	}
	if t.Status == "" {
		t.Status = TaskPending
	}
	if t.PresetID == "" {
		t.PresetID = "standard"
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO tasks
		(id, type, status, conversation_id, run_id, preset_id, prompt, schedule_cron, idle_only, result_summary, next_run_at, created_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Type, t.Status, t.ConversationID, t.RunID, t.PresetID, t.Prompt, t.ScheduleCron, t.IdleOnly,
		t.ResultSummary, t.NextRunAt, t.CreatedAt, t.FinishedAt)
	if err != nil {
		return fmt.Errorf("insert task: %w", err)
	}
	return nil
}

// Get 按 ID 查任务；不存在返回 ErrNotFound。
func (r *TaskRepo) Get(ctx context.Context, id string) (*Task, error) {
	row := r.db.QueryRowContext(ctx, taskColumns+` FROM tasks WHERE id = ?`, id)
	return scanTask(row)
}

// List 返回任务列表（可按类型过滤，最新在前）。
func (r *TaskRepo) List(ctx context.Context, typeFilter string) ([]Task, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if typeFilter != "" {
		rows, err = r.db.QueryContext(ctx, taskColumns+` FROM tasks WHERE type = ? ORDER BY created_at DESC`, typeFilter)
	} else {
		rows, err = r.db.QueryContext(ctx, taskColumns+` FROM tasks ORDER BY created_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// ListPending 返回待触发任务（调度器启动恢复用）。
func (r *TaskRepo) ListPending(ctx context.Context) ([]Task, error) {
	rows, err := r.db.QueryContext(ctx, taskColumns+` FROM tasks WHERE status = ? ORDER BY created_at DESC`, TaskPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// UpdateStatus 更新任务状态与运行 ID。
func (r *TaskRepo) UpdateStatus(ctx context.Context, id, status, runID string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE tasks SET status = ?, run_id = ? WHERE id = ?`, status, runID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Finish 标记任务终态（done/error/cancelled）+ 结果摘要 + 完成时间。
func (r *TaskRepo) Finish(ctx context.Context, id, status, summary string) error {
	now := time.Now().UTC()
	res, err := r.db.ExecContext(ctx, `UPDATE tasks SET status = ?, result_summary = ?, finished_at = ? WHERE id = ?`,
		status, summary, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetNextRunAt 更新下次触发时间（调度器用）。
func (r *TaskRepo) SetNextRunAt(ctx context.Context, id string, at *time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE tasks SET next_run_at = ? WHERE id = ?`, at, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const taskColumns = `SELECT id, type, status, conversation_id, run_id, preset_id, prompt, schedule_cron, idle_only, result_summary, next_run_at, created_at, finished_at`

func scanTask(row interface{ Scan(...any) error }) (*Task, error) {
	var t Task
	if err := row.Scan(&t.ID, &t.Type, &t.Status, &t.ConversationID, &t.RunID, &t.PresetID, &t.Prompt, &t.ScheduleCron,
		&t.IdleOnly, &t.ResultSummary, &t.NextRunAt, &t.CreatedAt, &t.FinishedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &t, nil
}

// Delete 删除任务。
func (r *TaskRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
