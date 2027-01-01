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

// Run 状态常量。
const (
	RunPending     = "pending"
	RunRunning     = "running"
	RunDone        = "done"
	RunFailed      = "failed"
	RunCancelled   = "cancelled"
	RunInterrupted = "interrupted"
)

// RunFailureCode is a stable machine-readable attempt failure category.
type RunFailureCode string

const (
	RunFailureNone                    RunFailureCode = ""
	RunFailureIterationLimit          RunFailureCode = "iteration_limit"
	RunFailureNoProgress              RunFailureCode = "no_progress"
	RunFailureWriteRejectedRepeated   RunFailureCode = "write_rejected_repeated"
	RunFailureOperationFailedRepeated RunFailureCode = "operation_failed_repeated"
	RunFailureContextWindow           RunFailureCode = "context_window_exceeded"
	RunFailureContextSummary          RunFailureCode = "context_compression_failed"
	RunFailureBudgetExhausted         RunFailureCode = "budget_exhausted"
	RunFailureUserCancelled           RunFailureCode = "user_cancelled"
	RunFailureInterrupted             RunFailureCode = "interrupted"
	RunFailureWorkspaceChanged        RunFailureCode = "workspace_changed"
	RunFailureWorkspaceInspection     RunFailureCode = "workspace_inspection_failed"
	RunFailureWriteConflict           RunFailureCode = "write_conflict"
	RunFailureOperationUnknown        RunFailureCode = "operation_unknown"
	RunFailureAuthExpired             RunFailureCode = "authorization_expired"
	RunFailureAuthRevoked             RunFailureCode = "authorization_revoked"
	RunFailureProviderAuth            RunFailureCode = "provider_auth"
	RunFailureProviderQuota           RunFailureCode = "provider_quota"
	RunFailureProviderRateLimit       RunFailureCode = "provider_rate_limit"
	RunFailureProviderTimeout         RunFailureCode = "provider_timeout"
	RunFailureProviderNetwork         RunFailureCode = "provider_network"
	RunFailureProviderServer          RunFailureCode = "provider_server"
	RunFailureInvalidRequest          RunFailureCode = "provider_invalid_request"
	RunFailureModelNotFound           RunFailureCode = "model_not_found"
	// RunFailureProviderIncomplete 表示模型流未完整完成，已保留部分输出且不自动重放。
	RunFailureProviderIncomplete  RunFailureCode = "provider_incomplete"
	RunFailureModelRouteChanged   RunFailureCode = "model_route_changed"
	RunFailureToolFailed          RunFailureCode = "tool_failed"
	RunFailureToolBatchFailed     RunFailureCode = "tool_batch_failed"
	RunFailureOperationEvidence   RunFailureCode = "operation_evidence"
	RunFailureUsagePersistence    RunFailureCode = "usage_persistence"
	RunFailureTerminalPersistence RunFailureCode = "terminal_persistence"
	RunFailureTaskStateConflict   RunFailureCode = "task_state_conflict"
	RunFailureInternal            RunFailureCode = "internal"
	// RunFailureProviderTLS 表示模型接口证书校验失败（不可重试，需检查证书配置或系统时间）。
	RunFailureProviderTLS RunFailureCode = "provider_tls"
	// RunFailurePlanReadOnly 表示计划模式拦截了可执行 Hook，请求未发给模型。
	RunFailurePlanReadOnly RunFailureCode = "plan_read_only"
	// RunFailureContextLoadFailed 表示会话历史读取或任务上下文恢复失败（非领域冲突哨兵兜底）。
	RunFailureContextLoadFailed RunFailureCode = "context_load_failed"
	// RunFailureOperationEvidenceNotStarted 表示工具执行前证据登记/快照失败，工具未实际执行写入。
	RunFailureOperationEvidenceNotStarted RunFailureCode = "operation_evidence_not_started"
	// RunFailureOperationEvidenceUnconfirmed 表示工具已执行但完成回执/文件哈希证据未完整记账，副作用可能已发生。
	RunFailureOperationEvidenceUnconfirmed RunFailureCode = "operation_evidence_unconfirmed"
	// RunFailureRunPrepareFailed 表示 Run 已落库但未能进入模型执行阶段即收尾失败。
	RunFailureRunPrepareFailed RunFailureCode = "run_prepare_failed"
)

// Run 来源常量。
const (
	RunSourceChat               = "chat"
	RunSourceGoal               = "goal"
	RunSourceGoalCriteria       = "goal_criteria"
	RunSourceTask               = "task"
	RunSourceCompare            = "compare"
	RunSourceSubagent           = "subagent"
	RunSourcePlanGeneration     = "plan_generation"
	RunSourcePlanImplementation = "plan_implementation"
)

// Run 是一次 Agent 执行的持久归属记录。
type Run struct {
	ID                     string
	ConversationID         string
	ProjectID              string
	Source                 string
	Status                 string
	PlanID                 string
	PlanVersion            int
	ParentRunID            string
	FailurePhase           string
	FailureReason          string
	FailureCode            string
	ModelRef               string
	EndpointID             string
	PresetID               string
	WorkspacePath          string
	WorkspaceMode          string
	ConfigJSON             string
	CreatedAt              time.Time
	ClaimedAt              *time.Time
	FinishedAt             *time.Time
	UpdatedAt              time.Time
	ConversationTaskID     string
	ContinuationOfRunID    string
	CheckpointID           string
	TaskRevision           int64
	StopReason             RunStopReason
	WorkspaceIdentity      string
	GoalID                 string
	ScheduleTaskID         string
	UserMessageID          string
	AssistantMessageID     string
	ProgressVersion        int
	MeteringConversationID string
	// FinalizationPending 是查询投影，不是 runs 表字段；存在待同步意图时禁止按活动执行展示。
	FinalizationPending     bool
	FinalizationFailureCode RunFailureCode
}

// SubagentRun 是子任务列表所需的轻量持久状态，不携带诊断参数或结果。
type SubagentRun struct {
	ID             string
	ConversationID string
	ParentRunID    string
	Status         string
	FailureCode    string
	CreatedAt      time.Time
}

// PrepareRunInput 是共同准备事务的输入。
type PrepareRunInput struct {
	AttachmentIDs          []string
	AttachmentRefs         []RunAttachmentRefInput
	AttachmentEndpointHash string
	RunID                  string
	ConversationID         string
	ProjectID              string
	Source                 string
	Status                 string
	Content                string
	PlanID                 string
	PlanVersion            int
	ParentRunID            string
	ModelRef               string
	EndpointID             string
	PresetID               string
	WorkspacePath          string
	WorkspaceMode          string
	ConfigJSON             string
	UserMessageID          string
	AssistantMessageID     string
	FullAccess             *FullAccessAuthorization
	WorkspaceIdentity      string
	GoalID                 string
	ScheduleTaskID         string
	TaskContinuation       *TaskContinuationInput
	ProgressVersion        int
	// QueueClaim 仅由后端受信队列调度器传入；非空时与准备事务同事务物化队列项（§5.12）。
	QueueClaim *ChatQueueRunClaim
}

// PreparedRunRecord 是准备事务成功提交后的持久记录。
type PreparedRunRecord struct {
	Run              *Run
	UserMessage      *Message
	AssistantMessage *Message
	Checkpoint       *TaskCheckpoint
	Replayed         bool
	ProgressVersion  int
}

// FinishRunInput 是终态事务输入；MessageStatus 使用消息状态，Run 状态由仓储映射。
type FinishRunInput struct {
	FileConflicts             map[string]string
	RunID                     string
	ConversationID            string
	AssistantMessageID        string
	MessageStatus             string
	FailurePhase              string
	FailureReason             string
	FailureCode               string
	StopReason                RunStopReason
	Checkpoint                *TaskCheckpointInput
	TaskCheckpointUnavailable bool
	// TaskScopeChanged 仅用于终态检查点阶段发现主目录身份真实变化：不改变 Run 的 status/stop_reason/failure_code，
	// 只让任务终态策略把任务导向 needs_review/scope_changed（Run 终态与任务状态分别建模，§5.7）。
	TaskScopeChanged     bool
	CompletionCheck      *TaskCompletionCheck
	ProgressTail         *ProgressTextInput
	ProgressCommit       *ProgressCommit // Set only after the terminal transaction succeeds.
	UsageMetrics         *RunUsageMetricsInput
	UsageMetricsRevision *int64 // Set only after the terminal transaction succeeds.
	ProjectContext       *ProjectContextRunMetrics
}

// RunRepo 提供 Run 准备、认领、终态和恢复数据访问。
type RunRepo struct {
	db         *sql.DB
	taskPolicy TaskPolicy
}

// NewRunRepo 创建 Run 仓储；任务终态政策由应用装配显式注入。
func NewRunRepo(db *DB, policies ...TaskPolicy) *RunRepo {
	return &RunRepo{db: db.SQL, taskPolicy: selectTaskPolicy(policies)}
}

const runColumns = `id, conversation_id, COALESCE(project_id, ''), source, status,
	COALESCE(plan_id, ''), COALESCE(plan_version, 0), COALESCE(parent_run_id, ''),
	COALESCE(failure_phase, ''), COALESCE(failure_reason, ''), COALESCE(failure_code, ''), COALESCE(model_ref, ''),
	COALESCE(endpoint_id, ''), COALESCE(preset_id, ''), COALESCE(workspace_path, ''),
	COALESCE(workspace_mode, ''), COALESCE(config_json, '{}'), created_at, claimed_at, finished_at, updated_at,
	COALESCE(conversation_task_id,''), COALESCE(continuation_of_run_id,''), COALESCE(checkpoint_id,''), task_revision,
	stop_reason, workspace_identity, COALESCE(goal_id,''), COALESCE(schedule_task_id,''), COALESCE(user_message_id,''), COALESCE(assistant_message_id,''),
	COALESCE((SELECT version FROM message_progress p WHERE p.message_id = assistant_message_id),0),COALESCE(metering_conversation_id,'')`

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
		WorkspaceIdentity: input.WorkspaceIdentity, GoalID: input.GoalID, ScheduleTaskID: input.ScheduleTaskID,
		UserMessageID: input.UserMessageID, AssistantMessageID: input.AssistantMessageID, ProgressVersion: input.ProgressVersion,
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
	if run.ScheduleTaskID != "" {
		var owned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE id = ? AND conversation_id = ?)`,
			run.ScheduleTaskID, run.ConversationID).Scan(&owned); err != nil {
			return nil, err
		}
		if run.Source != RunSourceTask || !owned {
			return nil, ErrNotFound
		}
	}
	if run.GoalID != "" {
		var owned bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM goals WHERE id = ? AND conversation_id = ?)`,
			run.GoalID, run.ConversationID).Scan(&owned); err != nil {
			return nil, err
		}
		if run.Source != RunSourceGoal || !owned {
			return nil, ErrNotFound
		}
	}
	if input.TaskContinuation != nil {
		replay, err := findTaskContinuation(ctx, tx, input.ConversationID, *input.TaskContinuation, []string{input.Content})
		if err == nil {
			if input.QueueClaim != nil {
				if bindErr := bindChatQueueRun(ctx, tx, input.QueueClaim, replay.Run.ID, now); bindErr != nil {
					return nil, bindErr
				}
			}
			return replay, tx.Commit()
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if _, err := prepareTaskContinuation(ctx, tx, run, input.TaskContinuation, input.Content, now, r.taskPolicy); err != nil {
			if errors.Is(err, ErrTaskNeedsReview) && input.TaskContinuation.LegacyRunID != "" {
				if commitErr := tx.Commit(); commitErr != nil {
					return nil, commitErr
				}
			}
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO runs
		(id, conversation_id, project_id, source, status, plan_id, plan_version, parent_run_id,
		 failure_phase, failure_reason, model_ref, endpoint_id, preset_id, workspace_path, workspace_mode,
		 config_json, created_at, claimed_at, finished_at, updated_at, conversation_task_id, continuation_of_run_id,
		 checkpoint_id, workspace_identity, goal_id, schedule_task_id, user_message_id, assistant_message_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.ConversationID, nullIfEmpty(run.ProjectID), run.Source, run.Status, nullIfEmpty(run.PlanID),
		nullablePlanVersion(run.PlanVersion), nullIfEmpty(run.ParentRunID), run.ModelRef, run.EndpointID,
		run.PresetID, run.WorkspacePath, run.WorkspaceMode, run.ConfigJSON, run.CreatedAt, nullableTime(run.ClaimedAt), run.UpdatedAt,
		nullIfEmpty(run.ConversationTaskID), nullIfEmpty(run.ContinuationOfRunID), nullIfEmpty(run.CheckpointID), run.WorkspaceIdentity,
		nullIfEmpty(run.GoalID), nullIfEmpty(run.ScheduleTaskID), run.UserMessageID, run.AssistantMessageID); err != nil {
		return nil, fmt.Errorf("insert run: %w", err)
	}
	run.MeteringConversationID, err = resolveMeteringConversation(ctx, tx, run)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE runs SET metering_conversation_id = ? WHERE id = ?`, run.MeteringConversationID, run.ID); err != nil {
		return nil, err
	}
	if err := insertMessage(ctx, tx, userMessage); err != nil {
		return nil, err
	}
	if err := insertMessagePart(ctx, tx, &MessagePart{MessageID: userMessage.ID, Seq: 1, Type: PartText, Content: input.Content, CreatedAt: now}); err != nil {
		return nil, err
	}
	queueItemID := ""
	if input.QueueClaim != nil {
		queueItemID = input.QueueClaim.ItemID
	}
	if err := claimAttachments(ctx, tx, userMessage, run.ID, input.AttachmentIDs, input.AttachmentRefs, input.AttachmentEndpointHash, queueItemID); err != nil {
		return nil, err
	}
	if err := insertMessage(ctx, tx, assistantMessage); err != nil {
		return nil, err
	}
	if err := insertProgressManifest(ctx, tx, ProgressOwner{ConversationID: run.ConversationID, RunID: run.ID,
		MessageID: assistantMessage.ID}, input.ProgressVersion); err != nil {
		return nil, err
	}
	if input.TaskContinuation != nil {
		if err := recordTaskContinuation(ctx, tx, run, *input.TaskContinuation, input.Content); err != nil {
			return nil, err
		}
	} else if source, _ := taskSource(run); source == ConversationTaskSourcePlan || source == ConversationTaskSourceGoal {
		if _, err := ensureActiveTask(ctx, tx, run); err != nil && !errors.Is(err, ErrTaskNotApplicable) {
			return nil, err
		}
	}
	if input.FullAccess != nil {
		if err := insertFullAccess(ctx, tx, run, userMessage.ID, assistantMessage.ID, *input.FullAccess); err != nil {
			return nil, err
		}
	}
	checkpoint, err := getTaskCheckpoint(ctx, tx, run.ConversationTaskID, run.CheckpointID)
	if err != nil {
		return nil, err
	}
	if input.QueueClaim != nil {
		if err := bindChatQueueRun(ctx, tx, input.QueueClaim, run.ID, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &PreparedRunRecord{Run: run, UserMessage: userMessage, AssistantMessage: assistantMessage, Checkpoint: checkpoint,
		ProgressVersion: run.ProgressVersion}, nil
}

// Get 按 ID 查询 Run。
func (r *RunRepo) Get(ctx context.Context, id string) (*Run, error) {
	return scanRun(r.db.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, id))
}

// GetMessageStatus 只读取指定 Run 的助手消息终态，用于后台对账而不加载完整历史。
func (r *RunRepo) GetMessageStatus(ctx context.Context, conversationID, runID string) (string, error) {
	var status string
	err := r.db.QueryRowContext(ctx, `SELECT m.status FROM runs r JOIN messages m ON m.id=r.assistant_message_id
		WHERE r.id=? AND r.conversation_id=? AND m.run_id=?`, runID, conversationID, runID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return status, err
}

// ListIDsByConversation 批量校验 Run 归属，避免历史列表逐 Run 查询。
func (r *RunRepo) ListIDsByConversation(ctx context.Context, conversationID string, runIDs []string) ([]string, error) {
	if conversationID == "" || len(runIDs) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(runIDs)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM runs
		WHERE conversation_id = ? AND id IN (SELECT value FROM json_each(?)) ORDER BY id ASC`, conversationID, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListSubagentRuns 按已授权的父 Run 集合读取子任务真实状态。
func (r *RunRepo) ListSubagentRuns(ctx context.Context, parentRunIDs []string) ([]SubagentRun, error) {
	if len(parentRunIDs) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(parentRunIDs)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, conversation_id, parent_run_id, status,
		COALESCE(failure_code, ''), created_at
		FROM runs WHERE source = ? AND parent_run_id IN (SELECT value FROM json_each(?))
		ORDER BY created_at ASC, id ASC`, RunSourceSubagent, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SubagentRun
	for rows.Next() {
		var run SubagentRun
		if err := rows.Scan(&run.ID, &run.ConversationID, &run.ParentRunID, &run.Status, &run.FailureCode, &run.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

// ListAttachmentRefs 按会话归属返回一次 Run 实际发送的附件引用。
func (r *RunRepo) ListAttachmentRefs(ctx context.Context, conversationID, runID string) ([]RunAttachmentRef, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT a.run_id,r.conversation_id,a.attachment_id,a.source,a.ordinal,a.endpoint_hash
		FROM run_attachment_refs a JOIN runs r ON r.id=a.run_id
		WHERE r.conversation_id=? AND a.run_id=? ORDER BY a.ordinal ASC`, conversationID, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunAttachmentRef
	for rows.Next() {
		var ref RunAttachmentRef
		if err := rows.Scan(&ref.RunID, &ref.ConversationID, &ref.AttachmentID, &ref.Source, &ref.Ordinal, &ref.EndpointHash); err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, rows.Err()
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
	WorkspaceIdentity  string
	ProgressVersion    int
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
	result, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, claimed_at = ?, updated_at = ?, user_message_id = ?, assistant_message_id = ?,
		metering_conversation_id = COALESCE(NULLIF(metering_conversation_id,''), conversation_id),
		workspace_identity = CASE WHEN ? = '' THEN workspace_identity ELSE ? END WHERE id = ? AND status = ?
		AND (workspace_identity = '' OR ? = '' OR workspace_identity = ?)`, RunRunning, now, now, input.UserMessageID, input.AssistantMessageID,
		input.WorkspaceIdentity, input.WorkspaceIdentity, input.RunID, RunPending, input.WorkspaceIdentity, input.WorkspaceIdentity)
	if err != nil {
		return nil, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return nil, ErrNotFound
	}
	planResult, err := tx.ExecContext(ctx, `UPDATE plans SET revision = revision + 1, updated_at = ?
		WHERE id = ? AND conversation_id = ? AND current_version = ? AND status = ?`, now, planID, input.ConversationID, planVersion, PlanConfirmed)
	if err != nil {
		return nil, err
	}
	if n, _ := planResult.RowsAffected(); n != 1 {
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
	if err := insertProgressManifest(ctx, tx, ProgressOwner{ConversationID: input.ConversationID, RunID: input.RunID,
		MessageID: assistantMessage.ID}, input.ProgressVersion); err != nil {
		return nil, err
	}
	run, err := scanRun(tx.QueryRowContext(ctx, `SELECT `+runColumns+` FROM runs WHERE id = ?`, input.RunID))
	if err != nil {
		return nil, err
	}
	if run.ConversationTaskID == "" {
		if _, err := ensureActiveTask(ctx, tx, run); err != nil && !errors.Is(err, ErrTaskNotApplicable) {
			return nil, err
		}
	} else {
		result, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state = 'running', revision = revision + 1, updated_at = ?
			WHERE id = ? AND active_run_id = ? AND state = 'pending'`, now, run.ConversationTaskID, run.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return nil, ErrTaskConflict
		}
	}
	checkpoint, err := getTaskCheckpoint(ctx, tx, run.ConversationTaskID, run.CheckpointID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &PreparedRunRecord{Run: run, UserMessage: userMessage, AssistantMessage: assistantMessage, Checkpoint: checkpoint,
		ProgressVersion: run.ProgressVersion}, nil
}

// MarkInterrupted 把已取消但实际由停机导致的 Run 与消息恢复为可判定中断。
func (r *RunRepo) MarkInterrupted(ctx context.Context, runID, conversationID, reason string) (bool, error) {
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
	result, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, failure_phase = 'shutdown', failure_reason = ?, stop_reason = ?, finished_at = ?, updated_at = ?
		WHERE id = ? AND conversation_id = ? AND status IN (?, ?)`, RunInterrupted, reason, RunStopInterrupted, now, now, runID, conversationID, RunRunning, RunCancelled)
	if err != nil {
		return false, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET status = ? WHERE run_id = ? AND conversation_id = ? AND status IN (?, ?)`, StatusError, runID, conversationID, StatusCancelled, StatusStreaming); err != nil {
		return false, err
	}
	if _, err := finalizeMessageProgress(ctx, tx, ProgressOwner{ConversationID: conversationID, RunID: runID, MessageID: run.AssistantMessageID},
		nil, ProgressReasonInterrupted); err != nil {
		return false, err
	}
	if run.Status == RunRunning {
		if err := finishTaskAttempt(r.taskPolicy, ctx, tx, run, RunInterrupted, RunStopInterrupted, RunFailureInterrupted, "shutdown", nil, now, false, nil); err != nil {
			return false, err
		}
	} else if run.ConversationTaskID != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET stop_reason = ?, revision = revision + 1, updated_at = ?
			WHERE id = ? AND latest_run_id = ? AND active_run_id IS NULL AND state = ? AND stop_reason = ?`,
			RunStopInterrupted, now, run.ConversationTaskID, run.ID, ConversationTaskReady, RunStopUserCancelled); err != nil {
			return false, err
		}
	}
	return true, tx.Commit()
}

// Finish 原子提交 Run 终态、助手消息终态和会话更新时间；瞬时 SQLite 锁冲突有界重试。
func (r *RunRepo) Finish(ctx context.Context, input FinishRunInput) error {
	return r.finishWithRetry(ctx, input)
}

func (r *RunRepo) finishOnce(ctx context.Context, input FinishRunInput) error {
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
	if input.StopReason == "" && input.MessageStatus == StatusCancelled {
		input.StopReason = RunStopUserCancelled
	}
	run, err := getRunIn(ctx, tx, input.ConversationID, input.RunID)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, failure_phase = ?, failure_reason = ?, failure_code = ?, stop_reason = ?,
		finished_at = ?, updated_at = ? WHERE id = ? AND conversation_id = ? AND status IN (?, ?)`,
		runStatus, input.FailurePhase, input.FailureReason, input.FailureCode, input.StopReason, now, now, input.RunID, input.ConversationID, RunPending, RunRunning)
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
			unstarted := ProgressReasonRunEnded
			switch runStatus {
			case RunFailed:
				unstarted = ProgressReasonRunFailed
			case RunCancelled:
				unstarted = ProgressReasonCancelledBeforeStart
			}
			progress, err := finalizeMessageProgress(ctx, tx, ProgressOwner{ConversationID: input.ConversationID, RunID: input.RunID,
				MessageID: input.AssistantMessageID}, input.ProgressTail, unstarted)
			if err != nil {
				return err
			}
			if input.ProgressCommit != nil && progress != nil {
				*input.ProgressCommit = *progress
			}
			if err := deleteRunFinalization(ctx, tx, input.RunID); err != nil {
				return err
			}
			return tx.Commit()
		}
	}
	for path, reason := range input.FileConflicts {
		if _, err := tx.ExecContext(ctx, `UPDATE run_files SET undo_blocker=?
			WHERE run_id=? AND workspace_path=? AND relative_path=? AND source='file_write' AND undo_state='available'`,
			reason, run.ID, run.WorkspacePath, path); err != nil {
			return fmt.Errorf("mark snapshot conflict: %w", err)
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
	unstarted := ProgressReasonRunEnded
	switch runStatus {
	case RunFailed:
		unstarted = ProgressReasonRunFailed
	case RunCancelled:
		unstarted = ProgressReasonCancelledBeforeStart
	}
	progress, err := finalizeMessageProgress(ctx, tx, ProgressOwner{ConversationID: input.ConversationID, RunID: input.RunID,
		MessageID: input.AssistantMessageID}, input.ProgressTail, unstarted)
	if err != nil {
		return err
	}
	if err := finishTaskAttempt(r.taskPolicy, ctx, tx, run, runStatus, input.StopReason, RunFailureCode(input.FailureCode), input.FailurePhase, input.Checkpoint, now, input.TaskCheckpointUnavailable, input.CompletionCheck, input.TaskScopeChanged); err != nil {
		return err
	}
	var metricsRevision int64
	if input.UsageMetrics != nil {
		metricsRevision, err = writeRunUsageMetrics(ctx, tx, run.ID, *input.UsageMetrics)
		if err != nil {
			return err
		}
	}
	if input.ProjectContext != nil {
		metrics := *input.ProjectContext
		metrics.RunID = run.ID
		writeProjectContextRunMetricsBestEffort(ctx, tx, &metrics, now)
	}
	if err := deleteRunFinalization(ctx, tx, input.RunID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if progress != nil && input.ProgressCommit != nil {
		*input.ProgressCommit = *progress
	}
	if metricsRevision > 0 && input.UsageMetricsRevision != nil {
		*input.UsageMetricsRevision = metricsRevision
	}
	return nil
}

// RecoverInterrupted 将失去执行者的待启动和实施中 Run 转为中断。
// 终态意图、每个孤儿 Run 和全局维护分别隔离；单条失败只回滚该记录，不中断其余恢复。
func (r *RunRepo) RecoverInterrupted(ctx context.Context) (int64, error) {
	pending, err := r.pendingFinalizations(ctx)
	if err != nil {
		return 0, err
	}
	for _, finalization := range pending {
		if _, err := r.RetryFinalization(ctx, finalization.ConversationID, finalization.RunID, nil); err != nil && ctx.Err() != nil {
			return 0, ctx.Err()
		}
	}
	orphaned, err := r.interruptedRuns(ctx)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	var recovered int64
	var firstErr error
	for _, run := range orphaned {
		changed, err := r.recoverInterruptedRun(ctx, run, now)
		if err != nil {
			if ctx.Err() != nil {
				return recovered, ctx.Err()
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("recover run %s: %w", run.ID, err)
			}
			continue
		}
		if changed {
			recovered++
		}
	}
	if err := r.recoverRunMaintenance(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return recoverFullAccessSessions(ctx, tx, now)
	}); err != nil {
		if ctx.Err() != nil {
			return recovered, ctx.Err()
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("recover run full access: %w", err)
		}
	}
	if err := r.recoverRunMaintenance(ctx, func(ctx context.Context, tx *sql.Tx) error {
		_, err := recoverUsageAttempts(ctx, tx)
		return err
	}); err != nil {
		if ctx.Err() != nil {
			return recovered, ctx.Err()
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("recover run usage: %w", err)
		}
	}
	return recovered, firstErr
}

func (r *RunRepo) interruptedRuns(ctx context.Context) ([]*Run, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+runColumns+` FROM runs WHERE status IN (?, ?) ORDER BY created_at,id`, RunPending, RunRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, run)
	}
	return result, rows.Err()
}

func (r *RunRepo) recoverInterruptedRun(ctx context.Context, run *Run, now time.Time) (bool, error) {
	var changed bool
	err := retryTransientSQLiteWrite(ctx, func() error {
		return r.recoverInterruptedRunOnce(ctx, run, now, &changed)
	})
	return changed, err
}

func (r *RunRepo) recoverInterruptedRunOnce(ctx context.Context, run *Run, now time.Time, changed *bool) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE runs SET status = ?, failure_phase = 'recovery', failure_code = ?, stop_reason = 'interrupted',
		failure_reason = '应用在上次退出时中断', finished_at = ?, updated_at = ?
		WHERE id = ? AND conversation_id = ? AND status IN (?, ?)`,
		RunInterrupted, RunFailureInterrupted, now, now, run.ID, run.ConversationID, RunPending, RunRunning)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return tx.Commit()
	}
	*changed = true
	// 清理未能成功重放的终态意图暂存，避免消息/任务永久被投影为 retry_finalization。
	if err := deleteRunFinalization(ctx, tx, run.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET status = ?
		WHERE run_id = ? AND conversation_id = ? AND role = ? AND status = ?`,
		StatusError, run.ID, run.ConversationID, RoleAssistant, StatusStreaming); err != nil {
		return err
	}
	if _, err := finalizeMessageProgress(ctx, tx, ProgressOwner{ConversationID: run.ConversationID, RunID: run.ID,
		MessageID: run.AssistantMessageID}, nil, ProgressReasonInterrupted); err != nil {
		return err
	}
	if err := finishTaskAttempt(r.taskPolicy, ctx, tx, run, RunInterrupted, RunStopInterrupted, RunFailureInterrupted, "recovery", nil, now, false, nil); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *RunRepo) recoverRunMaintenance(ctx context.Context, recover func(context.Context, *sql.Tx) error) error {
	return retryTransientSQLiteWrite(ctx, func() error {
		tx, err := r.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := recover(ctx, tx); err != nil {
			return err
		}
		return tx.Commit()
	})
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
		&run.PlanID, &run.PlanVersion, &run.ParentRunID, &run.FailurePhase, &run.FailureReason, &run.FailureCode,
		&run.ModelRef, &run.EndpointID, &run.PresetID, &run.WorkspacePath, &run.WorkspaceMode,
		&run.ConfigJSON, &run.CreatedAt, &claimedAt, &finishedAt, &run.UpdatedAt, &run.ConversationTaskID, &run.ContinuationOfRunID,
		&run.CheckpointID, &run.TaskRevision, &run.StopReason, &run.WorkspaceIdentity, &run.GoalID, &run.ScheduleTaskID,
		&run.UserMessageID, &run.AssistantMessageID, &run.ProgressVersion, &run.MeteringConversationID); err != nil {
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
