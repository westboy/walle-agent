package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Goal 目标驱动执行的一次任务（M3）。
type Goal struct {
	ID             string
	ConversationID string
	Objective      string
	Criterion      string
	BudgetJSON     string
	ExecutionJSON  string
	Status         string
	ProgressJSON   string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Goal 状态常量。
const (
	GoalActive         = "active"
	GoalPaused         = "paused"
	GoalBlocked        = "blocked"
	GoalAwaitingReview = "awaiting_review"
	GoalCompleted      = "completed"
	GoalFailed         = "failed"
	GoalCancelled      = "cancelled"
)

// GoalRepo 目标数据访问。
type GoalRepo struct{ db *sql.DB }

// NewGoalRepo 创建目标 repo。
func NewGoalRepo(db *DB) *GoalRepo { return &GoalRepo{db: db.SQL} }

// Create 插入目标；ID/时间/状态自动填充。
func (r *GoalRepo) Create(ctx context.Context, g *Goal) error {
	if g.ID == "" {
		g.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if g.CreatedAt.IsZero() {
		g.CreatedAt = now
	}
	g.UpdatedAt = now
	if g.Status == "" {
		g.Status = GoalActive
	}
	if g.BudgetJSON == "" {
		g.BudgetJSON = "{}"
	}
	if g.ProgressJSON == "" {
		g.ProgressJSON = "{}"
	}
	if g.ExecutionJSON == "" {
		g.ExecutionJSON = "{}"
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO goals
		(id, conversation_id, objective, criterion, budget_json, execution_json, status, progress_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.ConversationID, g.Objective, g.Criterion, g.BudgetJSON, g.ExecutionJSON, g.Status, g.ProgressJSON, g.CreatedAt, g.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert goal: %w", err)
	}
	return nil
}

// Get 按 ID 查目标；不存在返回 ErrNotFound。
func (r *GoalRepo) Get(ctx context.Context, id string) (*Goal, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, conversation_id, objective, criterion, budget_json, execution_json, status, progress_json, created_at, updated_at
		FROM goals WHERE id = ?`, id)
	return scanGoal(row)
}

// ListByConversation 返回会话的全部目标（新到旧）。
func (r *GoalRepo) ListByConversation(ctx context.Context, conversationID string) ([]Goal, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, conversation_id, objective, criterion, budget_json, execution_json, status, progress_json, created_at, updated_at
		FROM goals WHERE conversation_id = ? ORDER BY created_at DESC`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Goal
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

// ListActive 返回全部进行中的目标（启动恢复用）。
func (r *GoalRepo) ListActive(ctx context.Context) ([]Goal, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, conversation_id, objective, criterion, budget_json, execution_json, status, progress_json, created_at, updated_at
		FROM goals WHERE status = ?`, GoalActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Goal
	for rows.Next() {
		g, err := scanGoal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

// RecoverInterrupted 将失去执行者的活动目标转为 paused，并保留累计进度。
// 原截止时间由创建时间和预算决定，不因恢复而延长。
func (r *GoalRepo) RecoverInterrupted(ctx context.Context) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT id, progress_json FROM goals WHERE status = ?`, GoalActive)
	if err != nil {
		return 0, err
	}
	type interruptedGoal struct {
		id       string
		progress string
	}
	var goals []interruptedGoal
	for rows.Next() {
		var goal interruptedGoal
		if err := rows.Scan(&goal.id, &goal.progress); err != nil {
			rows.Close()
			return 0, err
		}
		goals = append(goals, goal)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	var recovered int64
	for _, goal := range goals {
		var progress map[string]any
		if err := json.Unmarshal([]byte(goal.progress), &progress); err != nil {
			return 0, fmt.Errorf("decode goal %s progress: %w", goal.id, err)
		}
		if progress == nil {
			progress = make(map[string]any)
		}
		progress["detail"] = "目标在上次应用退出时中断，等待人工继续"
		payload, err := json.Marshal(progress)
		if err != nil {
			return 0, fmt.Errorf("encode goal %s progress: %w", goal.id, err)
		}
		res, err := tx.ExecContext(ctx, `UPDATE goals SET status = ?, progress_json = ?, updated_at = CURRENT_TIMESTAMP
			WHERE id = ? AND status = ?`, GoalPaused, string(payload), goal.id, GoalActive)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		recovered += n
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return recovered, nil
}

// UpdateStatus 更新目标状态。
func (r *GoalRepo) UpdateStatus(ctx context.Context, id, status string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE goals SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Transition 状态与进度一起更新，保护刚发生的暂停、终止或人工确认。
func (r *GoalRepo) Transition(ctx context.Context, id, from, to, progressJSON string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE goals SET status = ?,
		progress_json = COALESCE(NULLIF(?, ''), progress_json), updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND status = ?`, to, progressJSON, id, from)
	if err != nil {
		return fmt.Errorf("transition goal: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("transition goal result: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateProgress 更新进度 JSON（轮次/token/指纹等）。
func (r *GoalRepo) UpdateProgress(ctx context.Context, id, progressJSON string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE goals SET progress_json = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, progressJSON, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanGoal(row interface{ Scan(...any) error }) (*Goal, error) {
	var g Goal
	if err := row.Scan(&g.ID, &g.ConversationID, &g.Objective, &g.Criterion, &g.BudgetJSON, &g.ExecutionJSON,
		&g.Status, &g.ProgressJSON, &g.CreatedAt, &g.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &g, nil
}
