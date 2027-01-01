package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ConversationTaskState is the durable state of one piece of work.
type ConversationTaskState string

const (
	ConversationTaskPending            ConversationTaskState = "pending"
	ConversationTaskRunning            ConversationTaskState = "running"
	ConversationTaskWaitingApproval    ConversationTaskState = "waiting_approval"
	ConversationTaskAwaitingPlan       ConversationTaskState = "awaiting_plan"
	ConversationTaskReady              ConversationTaskState = "ready"
	ConversationTaskNeedsReview        ConversationTaskState = "needs_review"
	ConversationTaskAwaitingAcceptance ConversationTaskState = "awaiting_acceptance"
	ConversationTaskCompleted          ConversationTaskState = "completed"
	ConversationTaskEnded              ConversationTaskState = "ended"
)

const (
	ConversationTaskSourceChat   = "chat"
	ConversationTaskSourcePlan   = "plan"
	ConversationTaskSourceGoal   = "goal"
	ConversationTaskSourceLegacy = "legacy"

	TaskStatusRunning   = "running"
	TaskStatusCompleted = "completed"

	DefaultTaskMaxTurns      = 10
	DefaultTaskMaxDurationMs = 30 * 60 * 1000
)

// RunStopReason explains why an attempt stopped, independently of the attempt status.
type RunStopReason string

const (
	RunStopIterationLimit        RunStopReason = "iteration_limit"
	RunStopNoProgress            RunStopReason = "no_progress"
	RunStopTemporaryFailure      RunStopReason = "temporary_failure"
	RunStopWorkspaceUnbound      RunStopReason = "workspace_unbound"
	RunStopCapabilityUnavailable RunStopReason = "capability_unavailable"
	RunStopUserCancelled         RunStopReason = "user_cancelled"
	RunStopInterrupted           RunStopReason = "interrupted"
	RunStopScopeChanged          RunStopReason = "scope_changed"
	RunStopWriteConflict         RunStopReason = "write_conflict"
	RunStopUnknownEffect         RunStopReason = "unknown_effect"
	RunStopBudgetExhausted       RunStopReason = "budget_exhausted"
	RunStopAuthorizationExpired  RunStopReason = "authorization_expired"
	RunStopAuthorizationRevoked  RunStopReason = "authorization_revoked"
)

var (
	// ErrTaskConflict requests a fresh task read before retrying a stale or busy command.
	ErrTaskConflict = errors.New("任务状态已变化，请刷新后重试")
	// ErrTaskNotApplicable distinguishes existing independent or legacy Run entry points.
	ErrTaskNotApplicable = errors.New("此执行不属于可续作对话任务")
)

// TaskConflictError 保留任务修订冲突的预期值与实际值，供本地日志定位并发写入。
type TaskConflictError struct {
	ExpectedRevision int64
	ActualRevision   int64
}

func (e *TaskConflictError) Error() string {
	return fmt.Sprintf("task revision conflict: expected %d, actual %d", e.ExpectedRevision, e.ActualRevision)
}

func (e *TaskConflictError) Unwrap() error { return ErrTaskConflict }

// ConversationTask describes a durable work scope owned by one conversation.
type ConversationTask struct {
	ID, ConversationID, ProjectID                          string
	WorkspacePath, WorkspaceMode, WorkspaceIdentity        string
	OriginalMessageID, OriginalRunID, OriginalRequest      string
	Title, Objective, CompletionCriteria, Source, SourceID string
	ActiveRunID, LatestRunID, CheckpointID                 string
	State                                                  ConversationTaskState
	StopReason                                             RunStopReason
	Status                                                 string
	Revision                                               int64
	MaxTurns                                               int
	MaxDurationMs                                          int64
	CreatedAt, UpdatedAt                                   time.Time
}

// TaskContinuationInput selects a task or explicitly adopts one historical Run.
type TaskContinuationInput struct {
	TaskID, LegacyRunID, RequestID string
	ExpectedRevision               int64
	Action                         string
	AttachmentIDs                  []string
}

const (
	TaskContinuationActionContinue   = "continue"
	TaskContinuationActionSupplement = "supplement"
)

// ConversationTaskRepo queries and transitions durable tasks.
type ConversationTaskRepo struct {
	db         *sql.DB
	taskPolicy TaskPolicy
}

// NewConversationTaskRepo 创建不持有执行权限、依赖显式领域政策的任务仓储。
func NewConversationTaskRepo(db *DB, policies ...TaskPolicy) *ConversationTaskRepo {
	return &ConversationTaskRepo{db: db.SQL, taskPolicy: selectTaskPolicy(policies)}
}

// conversationTaskStateExpression 让会话摘要与任务查询共享同一状态投影，避免 Plan/Goal 显示漂移。
const conversationTaskStateExpression = `CASE WHEN t.state IN ('needs_review','completed','ended') OR t.active_run_id IS NOT NULL THEN t.state
	WHEN t.source = 'plan' THEN COALESCE((SELECT CASE p.status
		WHEN 'awaiting' THEN 'awaiting_plan' WHEN 'needs_update' THEN 'ready' WHEN 'interrupted' THEN 'ready'
		WHEN 'done' THEN 'completed' WHEN 'cancelled' THEN 'ended' ELSE t.state END
		FROM plans p WHERE p.id = t.source_id AND p.conversation_id = t.conversation_id),t.state)
	WHEN t.source = 'goal' THEN COALESCE((SELECT CASE g.status
		WHEN 'active' THEN 'running' WHEN 'paused' THEN 'ready' WHEN 'blocked' THEN 'ready'
		WHEN 'awaiting_review' THEN 'awaiting_acceptance' WHEN 'completed' THEN 'completed'
		WHEN 'cancelled' THEN 'ended' WHEN 'failed' THEN 'ended' ELSE t.state END
		FROM goals g WHERE g.id = t.source_id AND g.conversation_id = t.conversation_id),t.state)
	ELSE t.state END`

const conversationTaskColumns = `t.id, t.conversation_id, COALESCE(t.project_id,''), t.workspace_path,
	t.workspace_mode, t.workspace_identity, t.original_message_id, t.original_run_id,
	COALESCE((SELECT GROUP_CONCAT(content,'') FROM (SELECT content FROM message_parts
		WHERE message_id = t.original_message_id AND type = 'text' ORDER BY seq)),''),
	t.title, t.objective, t.completion_criteria, t.source, t.source_id,
	COALESCE(t.active_run_id,''), t.latest_run_id, t.checkpoint_id,
	` + conversationTaskStateExpression + `, t.stop_reason,
	t.revision, t.max_turns, t.max_duration_ms, t.created_at, t.updated_at`

type taskQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func queryTask(ctx context.Context, q taskQueryer, predicate string, args ...any) (*ConversationTask, error) {
	return scanConversationTask(q.QueryRowContext(ctx, `SELECT `+conversationTaskColumns+` FROM conversation_tasks t WHERE `+predicate, args...))
}

func scanConversationTask(row interface{ Scan(...any) error }) (*ConversationTask, error) {
	var task ConversationTask
	err := row.Scan(&task.ID, &task.ConversationID, &task.ProjectID, &task.WorkspacePath, &task.WorkspaceMode, &task.WorkspaceIdentity,
		&task.OriginalMessageID, &task.OriginalRunID, &task.OriginalRequest, &task.Title, &task.Objective, &task.CompletionCriteria,
		&task.Source, &task.SourceID, &task.ActiveRunID, &task.LatestRunID, &task.CheckpointID, &task.State, &task.StopReason,
		&task.Revision, &task.MaxTurns, &task.MaxDurationMs, &task.CreatedAt, &task.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err == nil {
		task.Status = string(task.State)
	}
	return &task, err
}

// Get returns a task only to its owning conversation.
func (r *ConversationTaskRepo) Get(ctx context.Context, conversationID, taskID string) (*ConversationTask, error) {
	return queryTask(ctx, r.db, `t.conversation_id = ? AND t.id = ?`, conversationID, taskID)
}

// GetByLegacyRun returns the already adopted task for the exact historical source.
func (r *ConversationTaskRepo) GetByLegacyRun(ctx context.Context, conversationID, runID string) (*ConversationTask, error) {
	return queryTask(ctx, r.db, `t.conversation_id = ? AND t.source = 'legacy' AND t.source_id = ?`, conversationID, runID)
}

// GetByRun returns the task associated with an active or latest execution.
func (r *ConversationTaskRepo) GetByRun(ctx context.Context, conversationID, runID string) (*ConversationTask, error) {
	return queryTask(ctx, r.db, `t.conversation_id = ? AND (t.active_run_id = ? OR t.latest_run_id = ?)`, conversationID, runID, runID)
}

// List returns current task views. Old standalone Runs are queried through the Run API.
func (r *ConversationTaskRepo) List(ctx context.Context, conversationID string, includeCompleted ...bool) ([]ConversationTask, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+conversationTaskColumns+` FROM conversation_tasks t
		WHERE t.conversation_id = ? ORDER BY t.updated_at DESC, t.id ASC`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []ConversationTask
	for rows.Next() {
		task, err := scanConversationTask(rows)
		if err != nil {
			return nil, err
		}
		if len(includeCompleted) > 0 && !includeCompleted[0] && task.State == ConversationTaskCompleted {
			continue
		}
		result = append(result, *task)
	}
	return result, rows.Err()
}

// End preserves evidence and makes the task terminal after its current attempt stops.
func (r *ConversationTaskRepo) End(ctx context.Context, conversationID, taskID string, expectedRevision int64) (*ConversationTask, error) {
	return r.end(ctx, conversationID, taskID, expectedRevision, "")
}

// EndWithReason preserves evidence and records why the Harness terminalized the task.
func (r *ConversationTaskRepo) EndWithReason(ctx context.Context, conversationID, taskID string, expectedRevision int64, reason RunStopReason) (*ConversationTask, error) {
	return r.end(ctx, conversationID, taskID, expectedRevision, reason)
}

func (r *ConversationTaskRepo) end(ctx context.Context, conversationID, taskID string, expectedRevision int64, reason RunStopReason) (*ConversationTask, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.id = ?`, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	if task.State == ConversationTaskEnded {
		return task, tx.Commit()
	}
	if task.Revision != expectedRevision || task.ActiveRunID != "" || task.State == ConversationTaskCompleted ||
		task.Source == ConversationTaskSourcePlan || task.Source == ConversationTaskSourceGoal {
		return nil, ErrTaskConflict
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state = ?, stop_reason = CASE WHEN ? = '' THEN stop_reason ELSE ? END,
		revision = revision + 1, updated_at = ? WHERE id = ?`, ConversationTaskEnded, reason, reason, time.Now().UTC(), taskID); err != nil {
		return nil, err
	}
	return commitTask(ctx, tx, taskID)
}

// MarkScopeChanged preserves the task and requires an explicit workspace recheck.
func (r *ConversationTaskRepo) MarkScopeChanged(ctx context.Context, conversationID, taskID string, expectedRevision int64) (*ConversationTask, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.id = ?`, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	if task.Revision != expectedRevision || task.ActiveRunID != "" || task.State != ConversationTaskReady {
		return nil, ErrTaskConflict
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state = ?, stop_reason = ?, revision = revision + 1, updated_at = ? WHERE id = ?`,
		ConversationTaskNeedsReview, RunStopScopeChanged, now, taskID); err != nil {
		return nil, err
	}
	return commitTask(ctx, tx, taskID)
}

// TaskBudgetUsage 只包含自动续作需要的执行次数和活动时长。
type TaskBudgetUsage struct {
	Runs       int
	ActiveTime time.Duration
}

// BudgetUsage 按 Run 统计活动时长，排除两次执行之间的等待。
func (r *ConversationTaskRepo) BudgetUsage(ctx context.Context, conversationID, taskID string) (TaskBudgetUsage, error) {
	var usage TaskBudgetUsage
	rows, err := r.db.QueryContext(ctx, `SELECT claimed_at, finished_at FROM runs
		WHERE conversation_id = ? AND conversation_task_id = ?`, conversationID, taskID)
	if err != nil {
		return usage, err
	}
	defer rows.Close()
	for rows.Next() {
		var start, end sql.NullTime
		if err := rows.Scan(&start, &end); err != nil {
			return TaskBudgetUsage{}, err
		}
		usage.Runs++
		if start.Valid && end.Valid && end.Time.After(start.Time) {
			usage.ActiveTime += end.Time.Sub(start.Time)
		}
	}
	return usage, rows.Err()
}

func commitTask(ctx context.Context, tx *sql.Tx, taskID string) (*ConversationTask, error) {
	task, err := queryTask(ctx, tx, `t.id = ?`, taskID)
	if err != nil {
		return nil, err
	}
	return task, tx.Commit()
}

func taskSource(run *Run) (string, string) {
	switch {
	case run.ParentRunID != "":
		return "", ""
	case run.Source == RunSourceChat:
		return ConversationTaskSourceChat, run.ID
	case (run.Source == RunSourcePlanImplementation || run.Source == RunSourcePlanGeneration) && run.PlanID != "":
		return ConversationTaskSourcePlan, run.PlanID
	case run.Source == RunSourceGoal && run.GoalID != "":
		return ConversationTaskSourceGoal, run.GoalID
	default:
		return "", ""
	}
}

func taskWorkspaceMatches(task *ConversationTask, run *Run) bool {
	return task.ConversationID == run.ConversationID && task.ProjectID == run.ProjectID &&
		task.WorkspaceMode == run.WorkspaceMode && task.WorkspacePath == run.WorkspacePath && task.WorkspaceIdentity == run.WorkspaceIdentity
}

func createConversationTask(ctx context.Context, tx *sql.Tx, run *Run, source, sourceID, originalMessageID,
	request string, state ConversationTaskState, stop RunStopReason, now time.Time,
) (*ConversationTask, error) {
	id := uuid.NewString()
	title := truncateTaskText(strings.Join(strings.Fields(request), " "), 80)
	if title == "" {
		return nil, ErrTaskNotApplicable
	}
	var activeID any
	latestRunID := run.ID
	if state == ConversationTaskRunning || state == ConversationTaskPending {
		activeID = run.ID
	}
	criteria := ""
	if source == ConversationTaskSourceChat || source == ConversationTaskSourceLegacy {
		criteria = "所有工作项完成，无未决操作，并提交明确完成证据。"
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_tasks
		(id,conversation_id,project_id,workspace_path,workspace_mode,workspace_identity,original_message_id,original_run_id,
		 title,objective,completion_criteria,source,source_id,state,stop_reason,active_run_id,latest_run_id,created_at,updated_at)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, run.ConversationID, nullIfEmpty(run.ProjectID),
		run.WorkspacePath, run.WorkspaceMode, run.WorkspaceIdentity, originalMessageID, run.ID, title, truncateTaskText(request, 8000),
		criteria, source, sourceID, state, stop, activeID, latestRunID, now, now); err != nil {
		return nil, fmt.Errorf("create conversation task: %w", err)
	}
	if source == ConversationTaskSourceGoal {
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET
		title = (SELECT SUBSTR(objective,1,80) FROM goals WHERE id = ? AND conversation_id = ?),
		objective = (SELECT objective FROM goals WHERE id = ? AND conversation_id = ?),
		completion_criteria = (SELECT criterion FROM goals WHERE id = ? AND conversation_id = ?) WHERE id = ?`,
			sourceID, run.ConversationID, sourceID, run.ConversationID, sourceID, run.ConversationID, id); err != nil {
			return nil, err
		}
	}
	return queryTask(ctx, tx, `t.id = ?`, id)
}

func truncateTaskText(value string, limit int) string {
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}

func getRunIn(ctx context.Context, q taskQueryer, conversationID, runID string) (*Run, error) {
	return scanRun(q.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ? AND conversation_id = ?`, runID, conversationID))
}

func readTaskMessageText(ctx context.Context, q taskQueryer, conversationID, messageID string) (string, error) {
	var text string
	err := q.QueryRowContext(ctx, `SELECT COALESCE((SELECT GROUP_CONCAT(content,'') FROM
		(SELECT content FROM message_parts WHERE message_id = m.id AND type = 'text' ORDER BY seq)), '')
		FROM messages m WHERE m.id = ? AND m.conversation_id = ? AND m.role = 'user'`, messageID, conversationID).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(text) != "" {
		return text, nil
	}
	// 纯附件消息没有文本片段，仍要建立可续作任务，避免首轮工具调用因缺少任务归属而失败。
	names, err := readTaskMessageAttachmentNames(ctx, q, conversationID, messageID)
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", ErrNotFound
	}
	return "附件：" + strings.Join(names, "、"), nil
}

func readTaskMessageAttachmentNames(ctx context.Context, q taskQueryer, conversationID, messageID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT name FROM chat_attachments
		WHERE conversation_id = ? AND message_id = ? ORDER BY ordinal, id`, conversationID, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func ensureActiveTask(ctx context.Context, tx *sql.Tx, run *Run) (*ConversationTask, error) {
	if run.Status != RunRunning {
		return nil, ErrTaskConflict
	}
	if run.ConversationTaskID != "" {
		return queryTask(ctx, tx, `t.id = ? AND t.conversation_id = ? AND t.active_run_id = ?`, run.ConversationTaskID, run.ConversationID, run.ID)
	}
	source, sourceID := taskSource(run)
	if source == "" || run.UserMessageID == "" || run.WorkspacePath != "" && run.WorkspaceIdentity == "" {
		return nil, ErrTaskNotApplicable
	}
	if source == ConversationTaskSourcePlan {
		var owned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM plans WHERE id = ? AND conversation_id = ?)`,
			sourceID, run.ConversationID).Scan(&owned); err != nil {
			return nil, err
		}
		if !owned {
			return nil, ErrNotFound
		}
	}
	request, err := readTaskMessageText(ctx, tx, run.ConversationID, run.UserMessageID)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrTaskNotApplicable
	}
	if err != nil {
		return nil, err
	}
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.source = ? AND t.source_id = ?`, run.ConversationID, source, sourceID)
	if errors.Is(err, ErrNotFound) {
		task, err = createConversationTask(ctx, tx, run, source, sourceID, run.UserMessageID, request, ConversationTaskRunning, "", time.Now().UTC())
	} else if err == nil {
		err = claimConversationTask(ctx, tx, task, run, time.Now().UTC())
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE runs SET conversation_task_id = ?, continuation_of_run_id = ?, checkpoint_id = ? WHERE id = ?`,
		task.ID, nullIfEmpty(run.ContinuationOfRunID), nullIfEmpty(run.CheckpointID), run.ID); err != nil {
		return nil, err
	}
	run.ConversationTaskID = task.ID
	return task, nil
}

func claimConversationTask(ctx context.Context, tx *sql.Tx, task *ConversationTask, run *Run, now time.Time) error {
	if task.ActiveRunID != "" || task.State == ConversationTaskCompleted || task.State == ConversationTaskEnded {
		return ErrTaskConflict
	}
	if task.State == ConversationTaskNeedsReview && run.Source != RunSourcePlanGeneration {
		blocked, err := taskReviewBlocksResume(ctx, tx, task)
		if err != nil {
			return err
		}
		if blocked {
			return ErrTaskNeedsReview
		}
	}
	if !taskWorkspaceMatches(task, run) {
		firstBinding, err := confirmedFirstTaskBinding(ctx, tx, task, run)
		if err != nil {
			return err
		}
		if firstBinding {
			task.WorkspaceMode, task.WorkspacePath, task.WorkspaceIdentity = run.WorkspaceMode, run.WorkspacePath, run.WorkspaceIdentity
		} else if run.Source != RunSourceChat || task.WorkspaceMode == WorkspaceUnbound ||
			(task.Source != ConversationTaskSourceChat && task.Source != ConversationTaskSourceLegacy) {
			// 仅普通会话续作可保留原范围并在启动前记录范围失效。计划和目标仍须严格匹配。
			return ErrTaskConflict
		}
	}
	var busy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversation_tasks WHERE conversation_id = ? AND active_run_id IS NOT NULL)`, run.ConversationID).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrTaskConflict
	}
	state := ConversationTaskRunning
	if run.Status == RunPending {
		state = ConversationTaskPending
	}
	result, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET active_run_id = ?, latest_run_id = ?, state = ?,
		workspace_mode = ?, workspace_path = ?, workspace_identity = ?, stop_reason = '', revision = revision + 1, updated_at = ?
		WHERE id = ? AND revision = ? AND active_run_id IS NULL`, run.ID, run.ID, state, task.WorkspaceMode,
		task.WorkspacePath, task.WorkspaceIdentity, now, task.ID, task.Revision)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrTaskConflict
	}
	run.CheckpointID, run.ContinuationOfRunID = task.CheckpointID, task.LatestRunID
	task.ActiveRunID, task.LatestRunID, task.State, task.StopReason = run.ID, run.ID, state, ""
	task.Revision++
	return nil
}

func confirmedFirstTaskBinding(ctx context.Context, tx *sql.Tx, task *ConversationTask, run *Run) (bool, error) {
	if task.ConversationID != run.ConversationID || task.ProjectID != run.ProjectID || task.WorkspaceMode != WorkspaceUnbound ||
		task.WorkspacePath != "" || task.WorkspaceIdentity != "" || run.WorkspaceMode != WorkspaceBound || run.WorkspacePath == "" || run.WorkspaceIdentity == "" {
		return false, nil
	}
	var explicitlyBound bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversations WHERE id = ? AND workspace_mode = ?
		AND workspace_path = ? AND COALESCE(project_id, '') = ?)`, run.ConversationID, WorkspaceBound, run.WorkspacePath, run.ProjectID).Scan(&explicitlyBound)
	return explicitlyBound, err
}
