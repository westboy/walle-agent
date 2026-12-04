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
	ScheduleActive bool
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
	t.ScheduleActive = t.Type == TaskCron && t.Status != TaskCancelled
	_, err := r.db.ExecContext(ctx, `INSERT INTO tasks
		(id, type, status, conversation_id, run_id, preset_id, prompt, schedule_cron, schedule_active, idle_only, result_summary, next_run_at, created_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Type, t.Status, t.ConversationID, t.RunID, t.PresetID, t.Prompt, t.ScheduleCron, t.ScheduleActive, t.IdleOnly,
		t.ResultSummary, t.NextRunAt, t.CreatedAt, t.FinishedAt)
	if err != nil {
		return fmt.Errorf("insert task: %w", err)
	}
	return nil
}

// Get 按 ID 查任务；不存在返回 ErrNotFound。
func (r *TaskRepo) Get(ctx context.Context, id string) (*Task, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id = ?`, id)
	return scanTask(row)
}

// List 返回任务列表（可按类型过滤，最新在前）。
func (r *TaskRepo) List(ctx context.Context, typeFilter string) ([]Task, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if typeFilter != "" {
		rows, err = r.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE type = ? ORDER BY created_at DESC`, typeFilter)
	} else {
		rows, err = r.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks ORDER BY created_at DESC`)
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

// ListScheduled 恢复生效中的周期计划及尚未触发的一次性计划。
func (r *TaskRepo) ListScheduled(ctx context.Context) ([]Task, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks
		WHERE schedule_active = 1 OR (status = ? AND type IN (?, ?)) ORDER BY created_at DESC`, TaskPending, TaskIdle, TaskOnce)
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

// ClaimScheduled 原子认领一次触发，防止取消后的回调、重复触发或周期重入启动模型。
func (r *TaskRepo) ClaimScheduled(ctx context.Context, id string, at time.Time, next *time.Time) (*Task, error) {
	// 周期时间统一写入 UTC，cron 的秒级精度不依赖 SQLite 驱动追加的时区后缀。
	return scanTask(r.db.QueryRowContext(ctx, `UPDATE tasks
		SET status = ?, run_id = '', finished_at = NULL, result_summary = '', next_run_at = ?
		WHERE id = ? AND status <> ? AND (
			(type = ? AND schedule_active = 1 AND (next_run_at IS NULL OR julianday(substr(next_run_at, 1, 19)) <= julianday(?)))
			OR (type IN (?, ?) AND status = ?)
		) RETURNING `+taskColumns,
		TaskRunning, next, id, TaskRunning, TaskCron, at.UTC().Format(time.DateTime), TaskIdle, TaskOnce, TaskPending))
}

// AttachRun 关联实际运行 ID，供取消操作准确定位正在执行的 Agent Run。
func (r *TaskRepo) AttachRun(ctx context.Context, id, runID string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE tasks SET run_id = ?
		WHERE id = ? AND status = ? AND COALESCE(run_id, '') = ''`, runID, id, TaskRunning)
	if err != nil {
		return fmt.Errorf("attach task run: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("count attached task runs: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// CompleteRun 只允许当前运行写终态，避免晚到结果覆盖用户取消或另一轮结果。
func (r *TaskRepo) CompleteRun(ctx context.Context, id, runID, status, summary string) (bool, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE tasks SET status = ?, result_summary = ?, finished_at = ?
		WHERE id = ? AND status = ? AND COALESCE(run_id, '') = ?`,
		status, summary, time.Now().UTC(), id, TaskRunning, runID)
	if err != nil {
		return false, fmt.Errorf("complete task run: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("count completed task runs: %w", err)
	}
	return n > 0, nil
}

// Cancel 禁用周期计划并取消待执行或正在运行的任务，保留已结束周期的上次结果。
func (r *TaskRepo) Cancel(ctx context.Context, id string) (*Task, error) {
	return scanTask(r.db.QueryRowContext(ctx, `UPDATE tasks SET
		status = CASE WHEN status IN (?, ?) THEN ? ELSE status END,
		result_summary = CASE WHEN status IN (?, ?) THEN ? ELSE result_summary END,
		finished_at = CASE WHEN status IN (?, ?) THEN ? ELSE finished_at END,
		next_run_at = NULL, schedule_active = 0
		WHERE id = ? AND (status IN (?, ?) OR schedule_active = 1) RETURNING `+taskColumns,
		TaskPending, TaskRunning, TaskCancelled,
		TaskPending, TaskRunning, "已被用户取消",
		TaskPending, TaskRunning, time.Now().UTC(),
		id, TaskPending, TaskRunning))
}

// RecoverInterrupted 标记未提交终态的任务，保留周期计划下一次触发的资格。
func (r *TaskRepo) RecoverInterrupted(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `UPDATE tasks SET status = ?, result_summary = ?, finished_at = ?
		WHERE status = ? AND NOT EXISTS (
			SELECT 1 FROM messages WHERE run_id = tasks.run_id AND status = ?
		)`, TaskError, "任务在上次应用退出时中断", time.Now().UTC(), TaskRunning, StatusStreaming)
	if err != nil {
		return fmt.Errorf("recover interrupted tasks: %w", err)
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

const taskColumns = `id, type, status, conversation_id, COALESCE(run_id, ''), preset_id, prompt, schedule_cron, schedule_active, idle_only, result_summary, next_run_at, created_at, finished_at`

func scanTask(row interface{ Scan(...any) error }) (*Task, error) {
	var t Task
	if err := row.Scan(&t.ID, &t.Type, &t.Status, &t.ConversationID, &t.RunID, &t.PresetID, &t.Prompt, &t.ScheduleCron, &t.ScheduleActive,
		&t.IdleOnly, &t.ResultSummary, &t.NextRunAt, &t.CreatedAt, &t.FinishedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &t, nil
}

// Delete 删除任务，返回被删除记录以便管理器取消可能仍在执行的 Run。
func (r *TaskRepo) Delete(ctx context.Context, id string) (*Task, error) {
	return scanTask(r.db.QueryRowContext(ctx, `DELETE FROM tasks WHERE id = ? RETURNING `+taskColumns, id))
}
