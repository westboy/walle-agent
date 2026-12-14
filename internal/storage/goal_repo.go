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
	ID                string
	ConversationID    string
	Objective         string
	Criterion         string
	BudgetJSON        string
	ExecutionJSON     string
	Status            string
	ProgressJSON      string
	SchemaVersion     int
	CriterionRevision int64
	ExecutionRevision int64
	StopReason        string
	Revision          int64
	RequestID         string
	ActiveDurationMs  int64
	ActiveStartedAt   *time.Time
	ActiveHeartbeatAt *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// ErrGoalConflict 表示目标修订或状态已被其他请求更新。
var ErrGoalConflict = errors.New("goal revision conflict")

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

const goalColumns = `id, conversation_id, objective, criterion, budget_json, execution_json, status, progress_json,
	schema_version, criterion_revision, execution_revision, stop_reason, revision, request_id,
	active_duration_ms, active_started_at, active_heartbeat_at, created_at, updated_at`

// Create 插入 v1 目标；ID/时间/状态自动填充，v2 字段保持兼容默认值。
func (r *GoalRepo) Create(ctx context.Context, g *Goal) error {
	return r.create(ctx, g, 1)
}

// CreateV2 插入 v2 目标；requestID 用于同一会话内的创建幂等。
func (r *GoalRepo) CreateV2(ctx context.Context, g *Goal) error {
	if g.RequestID == "" {
		return fmt.Errorf("create v2 goal: request id is required")
	}
	return r.create(ctx, g, 2)
}

// CreateV2WithCriteria 在一个事务中创建 v2 目标及首个标准修订。
func (r *GoalRepo) CreateV2WithCriteria(ctx context.Context, g *Goal, set GoalCriterionSet) error {
	if g.RequestID == "" {
		return fmt.Errorf("create v2 goal: request id is required")
	}
	now := time.Now().UTC()
	prepareGoal(g, 2, now)
	if set.GoalID == "" {
		set.GoalID = g.ID
	}
	if set.GoalID != g.ID || set.Revision != g.CriterionRevision {
		return fmt.Errorf("goal criterion set does not match goal revision")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertGoal(ctx, tx, g); err != nil {
		return err
	}
	if err := (&GoalEvidenceRepo{db: r.db}).saveCriterionSetTx(ctx, tx, set); err != nil {
		return err
	}
	return tx.Commit()
}

// EvidenceRepo 返回同一数据库上的目标证据仓储。
func (r *GoalRepo) EvidenceRepo() *GoalEvidenceRepo { return &GoalEvidenceRepo{db: r.db} }

func (r *GoalRepo) create(ctx context.Context, g *Goal, schemaVersion int) error {
	prepareGoal(g, schemaVersion, time.Now().UTC())
	return insertGoal(ctx, r.db, g)
}

func prepareGoal(g *Goal, schemaVersion int, now time.Time) {
	if g.ID == "" {
		g.ID = uuid.NewString()
	}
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
	g.SchemaVersion = schemaVersion
	if g.CriterionRevision == 0 {
		g.CriterionRevision = 1
	}
	if g.ExecutionRevision == 0 {
		g.ExecutionRevision = 1
	}
	if schemaVersion == 1 {
		g.StopReason = ""
		g.Revision = 0
		g.RequestID = ""
		g.ActiveDurationMs = 0
		g.ActiveStartedAt = nil
		g.ActiveHeartbeatAt = nil
	}
}

type goalExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func insertGoal(ctx context.Context, exec goalExecer, g *Goal) error {
	_, err := exec.ExecContext(ctx, `INSERT INTO goals
		(id, conversation_id, objective, criterion, budget_json, execution_json, status, progress_json,
		 schema_version, criterion_revision, execution_revision, stop_reason, revision, request_id,
		 active_duration_ms, active_started_at, active_heartbeat_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.ConversationID, g.Objective, g.Criterion, g.BudgetJSON, g.ExecutionJSON, g.Status, g.ProgressJSON,
		g.SchemaVersion, g.CriterionRevision, g.ExecutionRevision, g.StopReason, g.Revision, g.RequestID,
		g.ActiveDurationMs, g.ActiveStartedAt, g.ActiveHeartbeatAt, g.CreatedAt, g.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert goal: %w", err)
	}
	return nil
}

// Get 按 ID 查目标；不存在返回 ErrNotFound。
func (r *GoalRepo) Get(ctx context.Context, id string) (*Goal, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+goalColumns+` FROM goals WHERE id = ?`, id)
	return scanGoal(row)
}

// GetOwned 按会话与目标 ID 查询目标，跨会话访问统一返回 ErrNotFound。
func (r *GoalRepo) GetOwned(ctx context.Context, conversationID, goalID string) (*Goal, error) {
	if conversationID == "" || goalID == "" {
		return nil, ErrNotFound
	}
	row := r.db.QueryRowContext(ctx, `SELECT `+goalColumns+` FROM goals WHERE id = ? AND conversation_id = ?`, goalID, conversationID)
	return scanGoal(row)
}

// GetByRequest 查询同一会话内 requestID 对应的 v2 目标；不存在返回 ErrNotFound。
func (r *GoalRepo) GetByRequest(ctx context.Context, conversationID, requestID string) (*Goal, error) {
	if conversationID == "" || requestID == "" {
		return nil, ErrNotFound
	}
	row := r.db.QueryRowContext(ctx, `SELECT `+goalColumns+` FROM goals
		WHERE conversation_id = ? AND request_id = ? AND schema_version = 2`, conversationID, requestID)
	return scanGoal(row)
}

// ListByConversation 返回会话的全部目标（新到旧）。
func (r *GoalRepo) ListByConversation(ctx context.Context, conversationID string) ([]Goal, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+goalColumns+` FROM goals WHERE conversation_id = ? ORDER BY created_at DESC`, conversationID)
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
	rows, err := r.db.QueryContext(ctx, `SELECT `+goalColumns+` FROM goals WHERE status = ?`, GoalActive)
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

// RecoverInterrupted 将失去执行者的活动目标转为 paused；v2 只累计到心跳。
func (r *GoalRepo) RecoverInterrupted(ctx context.Context) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT id, progress_json, schema_version, active_duration_ms, active_started_at, active_heartbeat_at
		FROM goals WHERE status = ?`, GoalActive)
	if err != nil {
		return 0, err
	}
	type interruptedGoal struct {
		id                string
		progress          string
		schemaVersion     int
		activeDurationMs  int64
		activeStartedAt   sql.NullTime
		activeHeartbeatAt sql.NullTime
	}
	var goals []interruptedGoal
	for rows.Next() {
		var goal interruptedGoal
		if err := rows.Scan(&goal.id, &goal.progress, &goal.schemaVersion, &goal.activeDurationMs, &goal.activeStartedAt, &goal.activeHeartbeatAt); err != nil {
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
		if goal.schemaVersion == 2 {
			activeDurationMs := goal.activeDurationMs
			if goal.activeStartedAt.Valid && goal.activeHeartbeatAt.Valid {
				if delta := goal.activeHeartbeatAt.Time.Sub(goal.activeStartedAt.Time); delta > 0 {
					activeDurationMs += delta.Milliseconds()
				}
			}
			res, err := tx.ExecContext(ctx, `UPDATE goals SET status = ?, stop_reason = ?, progress_json = ?,
				active_duration_ms = ?, active_started_at = NULL, active_heartbeat_at = ?, revision = revision + 1, updated_at = CURRENT_TIMESTAMP
				WHERE id = ? AND status = ? AND schema_version = 2`, GoalPaused, "process_interrupted", string(payload), activeDurationMs, goal.activeHeartbeatAt, goal.id, GoalActive)
			if err != nil {
				return 0, err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return 0, err
			}
			recovered += n
			continue
		}
		res, err := tx.ExecContext(ctx, `UPDATE goals SET status = ?, progress_json = ?, updated_at = CURRENT_TIMESTAMP
			WHERE id = ? AND status = ? AND schema_version = 1`, GoalPaused, string(payload), goal.id, GoalActive)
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

// TransitionV2 在修订匹配时原子更新 v2 状态、停因、进度和活动计时字段。
func (r *GoalRepo) TransitionV2(ctx context.Context, id, from, to string, expectedRevision int64, stopReason, progressJSON string, activeDurationMs int64, activeStartedAt, activeHeartbeatAt *time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE goals SET status = ?, stop_reason = ?,
		progress_json = COALESCE(NULLIF(?, ''), progress_json), active_duration_ms = ?,
		active_started_at = ?, active_heartbeat_at = ?, revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND status = ? AND revision = ?`, to, stopReason, progressJSON, activeDurationMs,
		activeStartedAt, activeHeartbeatAt, id, from, expectedRevision)
	if err != nil {
		return fmt.Errorf("transition goal: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("transition goal result: %w", err)
	}
	if n == 0 {
		return ErrGoalConflict
	}
	return nil
}

// HeartbeatV2 更新活动时长与心跳，不推进状态修订。
func (r *GoalRepo) HeartbeatV2(ctx context.Context, id string, activeDurationMs int64, heartbeatAt time.Time) error {
	res, err := r.db.ExecContext(ctx, `UPDATE goals SET active_duration_ms = ?, active_heartbeat_at = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND schema_version = 2 AND status = ?`, activeDurationMs, heartbeatAt, id, GoalActive)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateCriteriaV2 在一个事务中更新目标文本并发布新的标准修订。
func (r *GoalRepo) UpdateCriteriaV2(ctx context.Context, id string, expectedRevision, criterionRevision int64, objective, criterion, status, stopReason, progressJSON string, activeMs int64, set GoalCriterionSet) error {
	if set.GoalID != id || set.Revision != criterionRevision {
		return fmt.Errorf("goal criterion set does not match goal revision")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE goals SET objective = ?, criterion = ?, criterion_revision = ?,
		status = ?, stop_reason = ?, progress_json = COALESCE(NULLIF(?, ''), progress_json),
		active_duration_ms = ?, active_started_at = NULL, active_heartbeat_at = NULL,
		revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND revision = ?`, objective, criterion, criterionRevision, status, stopReason, progressJSON, activeMs, id, expectedRevision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrGoalConflict
	}
	if err := (&GoalEvidenceRepo{db: r.db}).saveCriterionSetTx(ctx, tx, set); err != nil {
		return err
	}
	return tx.Commit()
}

// ConfirmCriteriaV2 确认当前标准修订并保持目标暂停。
func (r *GoalRepo) ConfirmCriteriaV2(ctx context.Context, id string, expectedRevision, criterionRevision int64) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE goals SET status = ?, stop_reason = '', revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND revision = ?`, GoalPaused, id, expectedRevision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrGoalConflict
	}
	set, err := tx.ExecContext(ctx, `UPDATE goal_criterion_sets SET confirmed_by_user = 1
		WHERE goal_id = ? AND revision = ?`, id, criterionRevision)
	if err != nil {
		return err
	}
	if n, _ := set.RowsAffected(); n != 1 {
		return ErrGoalConflict
	}
	return tx.Commit()
}

// UpdateBudgetV2 暂停目标并发布新的执行预算修订。
func (r *GoalRepo) UpdateBudgetV2(ctx context.Context, id string, expectedRevision, executionRevision int64, budgetJSON, stopReason string, activeMs int64) error {
	res, err := r.db.ExecContext(ctx, `UPDATE goals SET budget_json = ?, execution_revision = ?, status = ?,
		stop_reason = ?, active_duration_ms = ?, active_started_at = NULL, active_heartbeat_at = NULL,
		revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND revision = ?`, budgetJSON, executionRevision, GoalPaused, stopReason, activeMs, id, expectedRevision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrGoalConflict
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
		&g.Status, &g.ProgressJSON, &g.SchemaVersion, &g.CriterionRevision, &g.ExecutionRevision, &g.StopReason,
		&g.Revision, &g.RequestID, &g.ActiveDurationMs, &g.ActiveStartedAt, &g.ActiveHeartbeatAt, &g.CreatedAt, &g.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &g, nil
}
