package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Run 状态常量。
const (
	RunPending     = "pending"
	RunRunning     = "running"
	RunDone        = "done"
	RunFailed      = "failed"
	RunCancelled   = "cancelled"
	RunInterrupted = "interrupted"
)

// Run 来源常量。
const (
	RunSourceChat               = "chat"
	RunSourceGoal               = "goal"
	RunSourceTask               = "task"
	RunSourceCompare            = "compare"
	RunSourceSubagent           = "subagent"
	RunSourcePlanGeneration     = "plan_generation"
	RunSourcePlanImplementation = "plan_implementation"
)

// Run 是一次 Agent 执行的持久归属记录。
type Run struct {
	ID             string
	ConversationID string
	ProjectID      string
	Source         string
	Status         string
	PlanID         string
	PlanVersion    int
	ParentRunID    string
	FailurePhase   string
	FailureReason  string
	ModelRef       string
	EndpointID     string
	PresetID       string
	WorkspacePath  string
	WorkspaceMode  string
	ConfigJSON     string
	CreatedAt      time.Time
	ClaimedAt      *time.Time
	FinishedAt     *time.Time
	UpdatedAt      time.Time
}

// PrepareRunInput 是共同准备事务的输入。
type PrepareRunInput struct {
	RunID              string
	ConversationID     string
	ProjectID          string
	Source             string
	Status             string
	Content            string
	PlanID             string
	PlanVersion        int
	ParentRunID        string
	ModelRef           string
	EndpointID         string
	PresetID           string
	WorkspacePath      string
	WorkspaceMode      string
	ConfigJSON         string
	UserMessageID      string
	AssistantMessageID string
	FullAccess         *FullAccessAuthorization
}

// PreparedRunRecord 是准备事务成功提交后的持久记录。
type PreparedRunRecord struct {
	Run              *Run
	UserMessage      *Message
	AssistantMessage *Message
}

// FinishRunInput 是终态事务输入；MessageStatus 使用消息状态，Run 状态由仓储映射。
type FinishRunInput struct {
	RunID              string
	ConversationID     string
	AssistantMessageID string
	MessageStatus      string
	FailurePhase       string
	FailureReason      string
}

// RunRepo 提供 Run 准备、认领、终态和恢复数据访问。
type RunRepo struct{ db *sql.DB }

// NewRunRepo 创建 Run 仓储。
func NewRunRepo(db *DB) *RunRepo { return &RunRepo{db: db.SQL} }

const runColumns = `id, conversation_id, COALESCE(project_id, ''), source, status,
	COALESCE(plan_id, ''), COALESCE(plan_version, 0), COALESCE(parent_run_id, ''),
	COALESCE(failure_phase, ''), COALESCE(failure_reason, ''), COALESCE(model_ref, ''),
	COALESCE(endpoint_id, ''), COALESCE(preset_id, ''), COALESCE(workspace_path, ''),
	COALESCE(workspace_mode, ''), COALESCE(config_json, '{}'), created_at, claimed_at, finished_at, updated_at`

// Prepare 在一个事务中建立 Run、用户消息、正文和助手占位。
func (r *RunRepo) Prepare(ctx context.Context, input PrepareRunInput) (*PreparedRunRecord, error) {
	if input.ConversationID == "" {
		return nil, fmt.Errorf("conversation ID is required")
	}
	if input.RunID == "" {
		input.RunID = uuid.NewString()
	}
	if input.UserMessageID == "" {
		input.UserMessageID = uuid.NewString()
	}
	if input.AssistantMessageID == "" {
		input.AssistantMessageID = uuid.NewString()
	}
	if input.Source == "" {
		input.Source = RunSourceChat
	}
	if input.Status == "" {
		input.Status = RunRunning
	}
	if input.ConfigJSON == "" {
		input.ConfigJSON = "{}"
	}
	now := time.Now().UTC()
	run := &Run{
		ID: input.RunID, ConversationID: input.ConversationID, ProjectID: input.ProjectID,
		Source: input.Source, Status: input.Status, PlanID: input.PlanID, PlanVersion: input.PlanVersion,
		ParentRunID: input.ParentRunID, ModelRef: input.ModelRef, EndpointID: input.EndpointID,
		PresetID: input.PresetID, WorkspacePath: input.WorkspacePath, WorkspaceMode: input.WorkspaceMode,
		ConfigJSON: input.ConfigJSON, CreatedAt: now, UpdatedAt: now,
	}
	if input.Status == RunRunning {
		run.ClaimedAt = &now
	}
	userMessage := &Message{ID: input.UserMessageID, ConversationID: input.ConversationID, Role: RoleUser, Status: StatusDone, CreatedAt: now}
	assistantMessage := &Message{ID: input.AssistantMessageID, ConversationID: input.ConversationID, Role: RoleAssistant, Status: StatusStreaming, RunID: input.RunID, CreatedAt: now}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO runs
		(id, conversation_id, project_id, source, status, plan_id, plan_version, parent_run_id,
		 failure_phase, failure_reason, model_ref, endpoint_id, preset_id, workspace_path, workspace_mode,
		 config_json, created_at, claimed_at, finished_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)`,
		run.ID, run.ConversationID, nullIfEmpty(run.ProjectID), run.Source, run.Status, nullIfEmpty(run.PlanID),
		nullablePlanVersion(run.PlanVersion), nullIfEmpty(run.ParentRunID), run.ModelRef, run.EndpointID,
		run.PresetID, run.WorkspacePath, run.WorkspaceMode, run.ConfigJSON, run.CreatedAt, nullableTime(run.ClaimedAt), run.UpdatedAt); err != nil {
		return nil, fmt.Errorf("insert run: %w", err)
	}
	if err := insertMessage(ctx, tx, userMessage); err != nil {
		return nil, err
	}
	if err := insertMessagePart(ctx, tx, &MessagePart{MessageID: userMessage.ID, Seq: 1, Type: PartText, Content: input.Content, CreatedAt: now}); err != nil {
		return nil, err
	}
	if err := insertMessage(ctx, tx, assistantMessage); err != nil {
		return nil, err
	}
	if input.FullAccess != nil {
		if err := insertFullAccess(ctx, tx, run, userMessage.ID, assistantMessage.ID, *input.FullAccess); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &PreparedRunRecord{Run: run, UserMessage: userMessage, AssistantMessage: assistantMessage}, nil
}

// Get 按 ID 查询 Run。
func (r *RunRepo) Get(ctx context.Context, id string) (*Run, error) {
	return scanRun(r.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, id))
}

// GetPlanImplementation 查询该计划版本唯一的实施身份，供重复确认回读。
func (r *RunRepo) GetPlanImplementation(ctx context.Context, planID string, version int) (*Run, error) {
	return scanRun(r.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE plan_id = ? AND plan_version = ? AND source = ?`,
		planID, version, RunSourcePlanImplementation))
}

// ListByConversation 返回会话的全部 Run（新到旧）。
func (r *RunRepo) ListByConversation(ctx context.Context, conversationID string) ([]Run, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE conversation_id = ? ORDER BY created_at DESC`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *run)
	}
	return out, rows.Err()
}

// ListByPlan 返回计划链的全部 Run（新到旧）。
func (r *RunRepo) ListByPlan(ctx context.Context, planID string) ([]Run, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE plan_id = ? ORDER BY created_at DESC`, planID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *run)
	}
	return out, rows.Err()
}

// ListByPlanVersion 返回指定计划版本的 Run。
func (r *RunRepo) ListByPlanVersion(ctx context.Context, planID string, version int) ([]Run, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE plan_id = ? AND plan_version = ? ORDER BY created_at ASC`, planID, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *run)
	}
	return out, rows.Err()
}

// ClaimPending 将待启动 Run 条件更新为实施中；只有原认领者可以成功。
func (r *RunRepo) ClaimPending(ctx context.Context, runID, conversationID string) (bool, error) {
	now := time.Now().UTC()
	res, err := r.db.ExecContext(ctx, `UPDATE runs SET status = ?, claimed_at = ?, updated_at = ?
		WHERE id = ? AND conversation_id = ? AND status = ?`, RunRunning, now, now, runID, conversationID, RunPending)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ClaimPendingInput 是实施 Run 认领事务输入。
type ClaimPendingInput struct {
	RunID              string
	ConversationID     string
	Content            string
	UserMessageID      string
	AssistantMessageID string
}

// ClaimPendingWithMessages 原子认领待启动 Run 并建立初始消息。
func (r *RunRepo) ClaimPendingWithMessages(ctx context.Context, input ClaimPendingInput) (*PreparedRunRecord, error) {
	if input.RunID == "" || input.ConversationID == "" {
		return nil, fmt.Errorf("run ID and conversation ID are required")
	}
	if input.UserMessageID == "" {
		input.UserMessageID = uuid.NewString()
	}
	if input.AssistantMessageID == "" {
		input.AssistantMessageID = uuid.NewString()
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var source, planID, status string
	var planVersion int
	if err := tx.QueryRowContext(ctx, `SELECT source, COALESCE(plan_id, ''), COALESCE(plan_version, 0), status FROM runs WHERE id = ? AND conversation_id = ?`, input.RunID, input.ConversationID).
		Scan(&source, &planID, &planVersion, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if status != RunPending {
		return nil, ErrNotFound
	}
	if source != RunSourcePlanImplementation || planID == "" || planVersion <= 0 {
		return nil, fmt.Errorf("run is not a pending plan implementation")
	}
	var planStatus string
	var currentVersion int
	if err := tx.QueryRowContext(ctx, `SELECT status, current_version FROM plans WHERE id = ? AND conversation_id = ?`, planID, input.ConversationID).
		Scan(&planStatus, &currentVersion); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if planStatus != PlanConfirmed || currentVersion != planVersion {
		return nil, ErrNotFound
	}
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, claimed_at = ?, updated_at = ? WHERE id = ? AND status = ?`, RunRunning, now, now, input.RunID, RunPending)
	if err != nil {
		return nil, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return nil, ErrNotFound
	}
	userMessage := &Message{ID: input.UserMessageID, ConversationID: input.ConversationID, Role: RoleUser, Status: StatusDone, CreatedAt: now}
	assistantMessage := &Message{ID: input.AssistantMessageID, ConversationID: input.ConversationID, Role: RoleAssistant, Status: StatusStreaming, RunID: input.RunID, CreatedAt: now}
	if err := insertMessage(ctx, tx, userMessage); err != nil {
		return nil, err
	}
	if err := insertMessagePart(ctx, tx, &MessagePart{MessageID: userMessage.ID, Seq: 1, Type: PartText, Content: input.Content, CreatedAt: now}); err != nil {
		return nil, err
	}
	if err := insertMessage(ctx, tx, assistantMessage); err != nil {
		return nil, err
	}
	run, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, input.RunID))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &PreparedRunRecord{Run: run, UserMessage: userMessage, AssistantMessage: assistantMessage}, nil
}

// MarkInterrupted 把已取消但实际由停机导致的 Run 与消息恢复为可判定中断。
func (r *RunRepo) MarkInterrupted(ctx context.Context, runID, conversationID, reason string) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, failure_phase = 'shutdown', failure_reason = ?, finished_at = ?, updated_at = ?
		WHERE id = ? AND conversation_id = ? AND status IN (?, ?)`, RunInterrupted, reason, now, now, runID, conversationID, RunRunning, RunCancelled)
	if err != nil {
		return false, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET status = ? WHERE run_id = ? AND conversation_id = ? AND status IN (?, ?)`, StatusError, runID, conversationID, StatusCancelled, StatusStreaming); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Finish 原子提交 Run 终态、助手消息终态和会话更新时间。
func (r *RunRepo) Finish(ctx context.Context, input FinishRunInput) error {
	runStatus := RunDone
	switch input.MessageStatus {
	case StatusError:
		runStatus = RunFailed
	case StatusCancelled:
		runStatus = RunCancelled
	}
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, failure_phase = ?, failure_reason = ?,
		finished_at = ?, updated_at = ? WHERE id = ? AND status IN (?, ?)`,
		runStatus, input.FailurePhase, input.FailureReason, now, now, input.RunID, RunPending, RunRunning)
	if err != nil {
		return fmt.Errorf("finish run: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var conversationID, status string
		if err := tx.QueryRowContext(ctx, `SELECT conversation_id, status FROM runs WHERE id = ?`, input.RunID).Scan(&conversationID, &status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if conversationID != input.ConversationID {
			return ErrNotFound
		}
		if status != RunPending && status != RunRunning {
			return tx.Commit()
		}
	}
	messageResult, err := tx.ExecContext(ctx, `UPDATE messages SET status = ? WHERE id = ? AND conversation_id = ? AND run_id = ?`, input.MessageStatus, input.AssistantMessageID, input.ConversationID, input.RunID)
	if err != nil {
		return fmt.Errorf("finish assistant message: %w", err)
	}
	if n, _ := messageResult.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	conversationResult, err := tx.ExecContext(ctx, `UPDATE conversations SET updated_at = ? WHERE id = ?`, now, input.ConversationID)
	if err != nil {
		return fmt.Errorf("touch conversation: %w", err)
	}
	if n, _ := conversationResult.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE run_full_access SET
		state = CASE WHEN state = 'active' THEN 'ended' ELSE state END,
		reason = CASE WHEN state = 'active' THEN 'run_finished' ELSE reason END,
		outcome = CASE WHEN state = 'active' AND outcome = 'pending' AND ? = 'done' THEN 'checked' ELSE 'needs_review' END,
		finished_at = ?, revision = revision + 1 WHERE run_id = ? AND finished_at IS NULL`, runStatus, now, input.RunID); err != nil {
		return err
	}
	return tx.Commit()
}

// RecoverInterrupted 将失去执行者的待启动和实施中 Run 转为中断。
func (r *RunRepo) RecoverInterrupted(ctx context.Context) (int64, error) {
	now := time.Now().UTC()
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, failure_phase = 'recovery',
		failure_reason = '应用在上次退出时中断', finished_at = ?, updated_at = ?
		WHERE status IN (?, ?)`, RunInterrupted, now, now, RunPending, RunRunning)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE run_full_access SET
		state = CASE WHEN state = 'active' THEN 'ended' ELSE state END,
		reason = CASE WHEN state = 'active' THEN 'interrupted' ELSE reason END,
		outcome = 'needs_review', finished_at = ?, revision = revision + 1 WHERE finished_at IS NULL`, now); err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

func nullablePlanVersion(version int) any {
	if version <= 0 {
		return nil
	}
	return version
}

func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return *value
}

func scanRun(row interface{ Scan(...any) error }) (*Run, error) {
	var run Run
	var claimedAt, finishedAt sql.NullTime
	if err := row.Scan(&run.ID, &run.ConversationID, &run.ProjectID, &run.Source, &run.Status,
		&run.PlanID, &run.PlanVersion, &run.ParentRunID, &run.FailurePhase, &run.FailureReason,
		&run.ModelRef, &run.EndpointID, &run.PresetID, &run.WorkspacePath, &run.WorkspaceMode,
		&run.ConfigJSON, &run.CreatedAt, &claimedAt, &finishedAt, &run.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if claimedAt.Valid {
		value := claimedAt.Time
		run.ClaimedAt = &value
	}
	if finishedAt.Valid {
		value := finishedAt.Time
		run.FinishedAt = &value
	}
	return &run, nil
}
