package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Plan 状态常量。
const (
	PlanDraft       = "draft"
	PlanRefining    = "refining"
	PlanAwaiting    = "awaiting"
	PlanConfirmed   = "confirmed"
	PlanNeedsUpdate = "needs_update"
	PlanInterrupted = "interrupted"
	PlanDone        = "done"
	PlanCancelled   = "cancelled"
)

// Plan 是会话内同一件计划工作的持久链。
type Plan struct {
	ID              string
	ConversationID  string
	ProjectID       string
	CurrentVersion  int
	Status          string
	GenerationRunID string
	Revision        int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// PlanVersion 是不可变的计划版本；更新操作由数据库触发器拒绝。
type PlanVersion struct {
	PlanID         string
	Version        int
	Body           string
	StructuredJSON string
	PlanningRunID  string
	WorkspacePath  string
	WorkspaceMode  string
	BaselineJSON   string
	ConfigJSON     string
	CreatedAt      time.Time
}

// PlanRepo 提供计划链与版本数据访问。
type PlanRepo struct {
	db         *sql.DB
	taskPolicy TaskPolicy
}

// NewPlanRepo 创建计划仓储；计划实施中的任务政策由应用装配显式注入。
func NewPlanRepo(db *DB, policies ...TaskPolicy) *PlanRepo {
	return &PlanRepo{db: db.SQL, taskPolicy: selectTaskPolicy(policies)}
}

const planColumns = `id, conversation_id, COALESCE(project_id, ''), current_version, status, COALESCE(generation_run_id, ''), revision, created_at, updated_at`

// Create 插入计划链；每个会话最多一条未结束计划由数据库唯一索引保护。
func (r *PlanRepo) Create(ctx context.Context, p *Plan) error {
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.Status == "" {
		p.Status = PlanDraft
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO plans
		(id, conversation_id, project_id, current_version, status, generation_run_id, revision, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.ConversationID, nullIfEmpty(p.ProjectID), p.CurrentVersion, p.Status, nullIfEmpty(p.GenerationRunID), p.Revision, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert plan: %w", err)
	}
	return nil
}

// Get 按 ID 查询计划链。
func (r *PlanRepo) Get(ctx context.Context, id string) (*Plan, error) {
	return scanPlan(r.db.QueryRowContext(ctx, `SELECT `+planColumns+` FROM plans WHERE id = ?`, id))
}

// GetActiveByConversation 查询会话当前未结束的计划链。
func (r *PlanRepo) GetActiveByConversation(ctx context.Context, conversationID string) (*Plan, error) {
	return scanPlan(r.db.QueryRowContext(ctx, `SELECT `+planColumns+` FROM plans
		WHERE conversation_id = ? AND status NOT IN (?, ?) ORDER BY updated_at DESC LIMIT 1`, conversationID, PlanDone, PlanCancelled))
}

// ListByConversation 返回会话的全部计划链（新到旧）。
func (r *PlanRepo) ListByConversation(ctx context.Context, conversationID string) ([]Plan, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+planColumns+` FROM plans WHERE conversation_id = ? ORDER BY updated_at DESC`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Plan
	for rows.Next() {
		plan, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *plan)
	}
	return out, rows.Err()
}

// AddVersion 追加不可变计划版本。
func (r *PlanRepo) AddVersion(ctx context.Context, version *PlanVersion) error {
	if version.PlanID == "" || version.Version <= 0 {
		return fmt.Errorf("plan ID and positive version are required")
	}
	if version.StructuredJSON == "" {
		version.StructuredJSON = "{}"
	}
	if version.BaselineJSON == "" {
		version.BaselineJSON = "{}"
	}
	if version.ConfigJSON == "" {
		version.ConfigJSON = "{}"
	}
	if version.CreatedAt.IsZero() {
		version.CreatedAt = time.Now().UTC()
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO plan_versions
		(plan_id, version, body, structured_json, planning_run_id, workspace_path, workspace_mode, baseline_json, config_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		version.PlanID, version.Version, version.Body, version.StructuredJSON, nullIfEmpty(version.PlanningRunID),
		version.WorkspacePath, version.WorkspaceMode, version.BaselineJSON, version.ConfigJSON, version.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert plan version: %w", err)
	}
	return nil
}

// GetVersion 查询指定计划版本。
func (r *PlanRepo) GetVersion(ctx context.Context, planID string, version int) (*PlanVersion, error) {
	return scanPlanVersion(r.db.QueryRowContext(ctx, `SELECT plan_id, version, body, structured_json,
		COALESCE(planning_run_id, ''), workspace_path, workspace_mode, baseline_json, config_json, created_at
		FROM plan_versions WHERE plan_id = ? AND version = ?`, planID, version))
}

// ListVersions 返回计划链的全部版本（版本号升序）。
func (r *PlanRepo) ListVersions(ctx context.Context, planID string) ([]PlanVersion, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT plan_id, version, body, structured_json,
		COALESCE(planning_run_id, ''), workspace_path, workspace_mode, baseline_json, config_json, created_at
		FROM plan_versions WHERE plan_id = ? ORDER BY version ASC`, planID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlanVersion
	for rows.Next() {
		version, err := scanPlanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *version)
	}
	return out, rows.Err()
}

// Transition 更新指定版本的状态与生成 Run，防止旧请求覆盖同状态的新版本。
func (r *PlanRepo) Transition(ctx context.Context, planID, from, to string, currentVersion int, generationRunID string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE plans
		SET status = ?, generation_run_id = ?, revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND status = ? AND current_version = ?`, to, nullIfEmpty(generationRunID), planID, from, currentVersion)
	if err != nil {
		return fmt.Errorf("transition plan: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetGenerationRun 条件更新当前生成 Run，拒绝过期异步结果。
func (r *PlanRepo) SetGenerationRun(ctx context.Context, planID string, expectedVersion int, fromStatus, runID string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE plans SET generation_run_id = ?, revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND current_version = ? AND status = ?`, nullIfEmpty(runID), planID, expectedVersion, fromStatus)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	return nil
}

// ConfirmPlanInput 是确认事务输入；Run ID 由服务端预分配。
type ConfirmPlanInput struct {
	PlanID            string
	ExpectedVersion   int
	ExpectedRevision  int64
	RunID             string
	ConversationID    string
	ProjectID         string
	ModelRef          string
	EndpointID        string
	PresetID          string
	WorkspacePath     string
	WorkspaceMode     string
	WorkspaceIdentity string
	ConfigJSON        string
}

// ConfirmVersion 在一个事务中把待确认版本转为已确认并预留唯一实施 Run。
func (r *PlanRepo) ConfirmVersion(ctx context.Context, input ConfirmPlanInput) error {
	if input.PlanID == "" || input.RunID == "" || input.ExpectedVersion <= 0 {
		return fmt.Errorf("plan ID, run ID and positive version are required")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var conversationID, projectID, status string
	var currentVersion int
	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT conversation_id, COALESCE(project_id, ''), current_version, status, revision FROM plans WHERE id = ?`, input.PlanID).
		Scan(&conversationID, &projectID, &currentVersion, &status, &revision); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if conversationID != input.ConversationID || currentVersion != input.ExpectedVersion || status != PlanAwaiting || input.ExpectedRevision > 0 && revision != input.ExpectedRevision {
		return ErrNotFound
	}
	if input.ProjectID == "" {
		input.ProjectID = projectID
	}
	result, err := tx.ExecContext(ctx, `UPDATE plans SET status = ?, revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND status = ? AND current_version = ? AND revision = ?`, PlanConfirmed, input.PlanID, PlanAwaiting, input.ExpectedVersion, revision)
	if err != nil {
		return fmt.Errorf("confirm plan: %w", err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	now := time.Now().UTC()
	var taskRun Run
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.source = 'plan' AND t.source_id = ?`, input.ConversationID, input.PlanID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if task != nil {
		if input.WorkspaceIdentity == "" {
			input.WorkspaceIdentity = task.WorkspaceIdentity
		}
		taskRun = Run{ID: input.RunID, ConversationID: input.ConversationID, ProjectID: input.ProjectID, WorkspaceMode: input.WorkspaceMode,
			WorkspacePath: input.WorkspacePath, WorkspaceIdentity: input.WorkspaceIdentity, Status: RunPending, ConversationTaskID: task.ID}
		if err := claimConversationTask(ctx, tx, task, &taskRun, now); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO runs
		(id, conversation_id, project_id, source, status, plan_id, plan_version, parent_run_id,
		 failure_phase, failure_reason, model_ref, endpoint_id, preset_id, workspace_path, workspace_mode,
		 config_json, created_at, claimed_at, finished_at, updated_at, conversation_task_id, continuation_of_run_id, checkpoint_id, workspace_identity)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', '', '', ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?, ?, ?, ?, ?)`,
		input.RunID, input.ConversationID, nullIfEmpty(input.ProjectID), RunSourcePlanImplementation, RunPending,
		input.PlanID, input.ExpectedVersion, input.ModelRef, input.EndpointID, input.PresetID,
		input.WorkspacePath, input.WorkspaceMode, input.ConfigJSON, now, now, nullIfEmpty(taskRun.ConversationTaskID),
		nullIfEmpty(taskRun.ContinuationOfRunID), nullIfEmpty(taskRun.CheckpointID), input.WorkspaceIdentity); err != nil {
		return fmt.Errorf("reserve implementation run: %w", err)
	}
	return tx.Commit()
}

// CancelPendingImplementation 原子取消待启动实施 Run 与对应计划。
func (r *PlanRepo) CancelPendingImplementation(ctx context.Context, planID string, version int, runID, conversationID string) (bool, error) {
	return r.finishPendingImplementation(ctx, planID, version, runID, conversationID, RunCancelled, PlanCancelled, "", "", RunStopUserCancelled)
}

// FailPendingImplementation 原子记录实施未启动，保留原确认和 Run ID。
// RunFailed 停因默认 temporary_failure；仅工作区/基线身份真实变化时由调用方显式传入 scope_changed。
func (r *PlanRepo) FailPendingImplementation(ctx context.Context, planID string, version int, runID, conversationID, reason string, stopReasons ...RunStopReason) (bool, error) {
	stop := RunStopTemporaryFailure
	if len(stopReasons) > 0 && stopReasons[0] != "" {
		stop = stopReasons[0]
	}
	return r.finishPendingImplementation(ctx, planID, version, runID, conversationID, RunFailed, PlanNeedsUpdate, "implementation_not_started", reason, stop)
}

// InterruptPendingImplementation 原子记录停机时尚未认领的实施。
func (r *PlanRepo) InterruptPendingImplementation(ctx context.Context, planID string, version int, runID, conversationID, reason string) (bool, error) {
	return r.finishPendingImplementation(ctx, planID, version, runID, conversationID, RunInterrupted, PlanInterrupted, "shutdown", reason, RunStopInterrupted)
}

func (r *PlanRepo) finishPendingImplementation(ctx context.Context, planID string, version int, runID, conversationID, runStatus, planStatus, phase, reason string, stop RunStopReason) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	run, err := getRunIn(ctx, tx, conversationID, runID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	failureCode := RunFailureNone
	switch runStatus {
	case RunCancelled:
		stop = RunStopUserCancelled
	case RunInterrupted:
		stop = RunStopInterrupted
		failureCode = RunFailureInterrupted
	case RunFailed:
		if stop == "" {
			stop = RunStopTemporaryFailure
		}
		failureCode = RunFailureRunPrepareFailed
	}
	result, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, failure_phase = ?, failure_reason = ?, failure_code = ?, stop_reason = ?, finished_at = ?, updated_at = ?
		WHERE id = ? AND conversation_id = ? AND plan_id = ? AND plan_version = ? AND source = ? AND status = ?`,
		runStatus, phase, reason, string(failureCode), stop, now, now, runID, conversationID, planID, version, RunSourcePlanImplementation, RunPending)
	if err != nil {
		return false, fmt.Errorf("finish pending implementation: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	planResult, err := tx.ExecContext(ctx, `UPDATE plans SET status = ?, revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND conversation_id = ? AND current_version = ? AND status = ?`, planStatus, planID, conversationID, version, PlanConfirmed)
	if err != nil {
		return false, fmt.Errorf("finish pending implementation plan: %w", err)
	}
	n, err = planResult.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, nil
	}
	if err := finishTaskAttempt(r.taskPolicy, ctx, tx, run, runStatus, stop, failureCode, phase, nil, now, false, nil); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// RecoverConfirmedFromRuns 在 Run 恢复后同步已确认计划的终态。
func (r *PlanRepo) RecoverConfirmedFromRuns(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE plans SET status = CASE
		WHEN (SELECT status FROM runs WHERE plan_id = plans.id AND plan_version = plans.current_version AND source = ? ORDER BY created_at DESC LIMIT 1) = ? THEN ?
		WHEN (SELECT status FROM runs WHERE plan_id = plans.id AND plan_version = plans.current_version AND source = ? ORDER BY created_at DESC LIMIT 1) = ? THEN ?
		WHEN (SELECT status FROM runs WHERE plan_id = plans.id AND plan_version = plans.current_version AND source = ? ORDER BY created_at DESC LIMIT 1) = ? THEN ?
		ELSE ? END,
		revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE status = ? AND EXISTS (SELECT 1 FROM runs WHERE plan_id = plans.id AND plan_version = plans.current_version
			AND source = ? AND status IN (?, ?, ?, ?))`,
		RunSourcePlanImplementation, RunDone, PlanDone,
		RunSourcePlanImplementation, RunFailed, PlanNeedsUpdate,
		RunSourcePlanImplementation, RunCancelled, PlanCancelled,
		PlanInterrupted, PlanConfirmed, RunSourcePlanImplementation, RunDone, RunFailed, RunCancelled, RunInterrupted)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PublishVersionInput 是计划版本发布事务的输入。
type PublishVersionInput struct {
	PlanID          string
	ExpectedVersion int
	FromStatus      string
	ToStatus        string
	GenerationRunID string
	Version         PlanVersion
}

// PublishVersion 在一个事务中追加不可变版本并推进计划链状态。
func (r *PlanRepo) PublishVersion(ctx context.Context, input PublishVersionInput) error {
	if input.PlanID == "" || input.Version.PlanID != input.PlanID || input.Version.Version <= 0 {
		return fmt.Errorf("plan ID and positive version are required")
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var currentVersion int
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT current_version, status FROM plans WHERE id = ?`, input.PlanID).Scan(&currentVersion, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if currentVersion != input.ExpectedVersion || status != input.FromStatus {
		return ErrNotFound
	}
	if input.Version.StructuredJSON == "" {
		input.Version.StructuredJSON = "{}"
	}
	if input.Version.BaselineJSON == "" {
		input.Version.BaselineJSON = "{}"
	}
	if input.Version.ConfigJSON == "" {
		input.Version.ConfigJSON = "{}"
	}
	if input.Version.CreatedAt.IsZero() {
		input.Version.CreatedAt = time.Now().UTC()
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO plan_versions
		(plan_id, version, body, structured_json, planning_run_id, workspace_path, workspace_mode, baseline_json, config_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		input.Version.PlanID, input.Version.Version, input.Version.Body, input.Version.StructuredJSON,
		nullIfEmpty(input.Version.PlanningRunID), input.Version.WorkspacePath, input.Version.WorkspaceMode,
		input.Version.BaselineJSON, input.Version.ConfigJSON, input.Version.CreatedAt); err != nil {
		return fmt.Errorf("publish plan version: %w", err)
	}
	result, err := tx.ExecContext(ctx, `UPDATE plans SET status = ?, current_version = ?, generation_run_id = ?,
		revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND status = ? AND current_version = ?`, input.ToStatus, input.Version.Version,
		nullIfEmpty(input.GenerationRunID), input.PlanID, input.FromStatus, input.ExpectedVersion)
	if err != nil {
		return fmt.Errorf("advance published plan: %w", err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrNotFound
	}
	return tx.Commit()
}

// UpdateStatus 无条件更新计划状态并递增修订号，供恢复和取消流程使用。
func (r *PlanRepo) UpdateStatus(ctx context.Context, planID, status string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE plans SET status = ?, revision = revision + 1, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, status, planID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RecoverInterrupted 将遗留的生成和细化计划转为中断；待确认版本保持不变。
func (r *PlanRepo) RecoverInterrupted(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE plans
		SET status = ?, revision = revision + 1, updated_at = CURRENT_TIMESTAMP
		WHERE status IN (?, ?)`, PlanInterrupted, PlanDraft, PlanRefining)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanPlan(row interface{ Scan(...any) error }) (*Plan, error) {
	var plan Plan
	if err := row.Scan(&plan.ID, &plan.ConversationID, &plan.ProjectID, &plan.CurrentVersion, &plan.Status,
		&plan.GenerationRunID, &plan.Revision, &plan.CreatedAt, &plan.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &plan, nil
}

func scanPlanVersion(row interface{ Scan(...any) error }) (*PlanVersion, error) {
	var version PlanVersion
	if err := row.Scan(&version.PlanID, &version.Version, &version.Body, &version.StructuredJSON,
		&version.PlanningRunID, &version.WorkspacePath, &version.WorkspaceMode, &version.BaselineJSON,
		&version.ConfigJSON, &version.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &version, nil
}
