package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TaskTerminalFacts 是一次执行收尾时已由仓储核实的事务内事实。
type TaskTerminalFacts struct {
	TaskLinked            bool
	CanAdopt              bool
	RunStatus             string
	RunSource             string
	FailureCode           RunFailureCode
	FailurePhase          string
	TaskSource            string
	StopReason            RunStopReason
	UnknownEffect         bool
	CheckpointUnavailable bool
	// CheckpointScopeChanged 表示 Run 终态与停因保持不变，仅终态检查发现主工作区身份真实变化需任务复核。
	CheckpointScopeChanged    bool
	CompletionRecorded        bool
	CompletionEvidenceReady   bool
	CompletionEvidenceInvalid bool
	ChecklistEmpty            bool
	OperationsSettled         bool
	HasSuccessfulFileWrite    bool
	OperationReview           *TaskOperationReviewDecision
}

// TaskTerminalDecision 只描述领域终态，不包含 SQL 或提交行为。
type TaskTerminalDecision struct {
	State         ConversationTaskState
	StopReason    RunStopReason
	ClearBaseline bool
}

// TaskTerminalPolicy 在事务内提供纯任务终态决策。
type TaskTerminalPolicy func(TaskTerminalFacts) TaskTerminalDecision

// TaskOperationTransition 描述工具回执或用户核验请求的当前事实。
type TaskOperationTransition struct {
	From, To                    TaskOperationStatus
	UserResolution              bool
	SameEvidence                bool
	AcceptedFailure, Superseded bool
	UnknownEffect               bool
	NotStarted                  bool
	ConflictVersion             string
	ReviewRequired              bool
	ToolName                    string
	TaskStopReason              RunStopReason
}

// TaskOperationDecision 描述操作转换、幂等性、失败结算及任务恢复决定。
type TaskOperationDecision struct {
	Allowed, Idempotent      bool
	AcceptFailure, Supersede bool
	RetryRejected            bool
	ResumeTask               bool
}

// TaskOperationPolicy 在事务内提供纯操作结果转换决策。
type TaskOperationPolicy func(TaskOperationTransition) TaskOperationDecision

// TaskWorkspaceReconciliationFacts 描述工作区恢复前由仓储核实的事务内事实。
type TaskWorkspaceReconciliationFacts struct {
	State               ConversationTaskState
	StopReason          RunStopReason
	ActiveRunID         string
	ExpectedActiveRunID string
	Revision            int64
	ExpectedRevision    int64
	UnknownEffect       bool
}

// TaskWorkspaceReconciliationDecision 描述内容变化能否被任务安全吸收。
type TaskWorkspaceReconciliationDecision struct {
	Allowed    bool
	State      ConversationTaskState
	StopReason RunStopReason
}

// TaskWorkspaceReconciliationPolicy 在事务内提供纯工作区恢复决策。
type TaskWorkspaceReconciliationPolicy func(TaskWorkspaceReconciliationFacts) TaskWorkspaceReconciliationDecision

// TaskPolicy 聚合任务收尾、操作结果与工作区恢复政策，避免存储层反向依赖领域包。
type TaskPolicy struct {
	Terminal       TaskTerminalPolicy
	Operation      TaskOperationPolicy
	Settlement     TaskSettlementPolicy
	Review         TaskOperationReviewPolicy
	Reconciliation TaskWorkspaceReconciliationPolicy
}

// ErrTaskPolicyRequired 表示真正需要任务决策时缺少应用装配的政策。
var ErrTaskPolicyRequired = errors.New("任务状态政策未配置")

func selectTaskPolicy(policies []TaskPolicy) TaskPolicy {
	if len(policies) == 0 {
		return TaskPolicy{}
	}
	return policies[0]
}

// TaskCompletionCheck 将终态前的现场验证绑定到本次候选及任务快照。
type TaskCompletionCheck struct {
	ID       string
	Revision int64
	Invalid  bool
}

func finishTaskAttempt(policy TaskPolicy, ctx context.Context, tx *sql.Tx, run *Run, status string, stop RunStopReason,
	failureCode RunFailureCode, failurePhase string, checkpointInput *TaskCheckpointInput, now time.Time, checkpointUnavailable bool, check *TaskCompletionCheck, taskScopeChanged ...bool,
) error {
	canAdopt := run.Status == RunRunning && run.UserMessageID != ""
	if run.ConversationTaskID == "" && !canAdopt {
		return nil
	}
	if policy.Terminal == nil {
		return ErrTaskPolicyRequired
	}
	if run.ConversationTaskID == "" {
		decision := policy.Terminal(TaskTerminalFacts{CanAdopt: true, RunStatus: status, RunSource: run.Source, StopReason: stop})
		if decision.State == "" {
			return nil
		}
		if _, err := ensureActiveTask(ctx, tx, run); err != nil {
			// A legacy or independently scoped attempt remains readable without a fabricated association.
			if errors.Is(err, ErrTaskNotApplicable) || errors.Is(err, ErrTaskConflict) {
				return nil
			}
			return err
		}
	}
	task, err := queryTask(ctx, tx, `t.id = ? AND t.conversation_id = ? AND t.active_run_id = ?`, run.ConversationTaskID, run.ConversationID, run.ID)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations SET status = 'unknown', updated_at = ?
		WHERE task_id = ? AND run_id = ? AND status = 'pending'`, now, task.ID, run.ID); err != nil {
		return err
	}
	unknown, err := taskHasReviewRequiredEffects(ctx, tx, task.ID)
	if err != nil {
		return err
	}
	facts := TaskTerminalFacts{
		TaskLinked: true, RunStatus: status, RunSource: run.Source, TaskSource: task.Source,
		FailureCode: failureCode, FailurePhase: failurePhase,
		StopReason: stop, UnknownEffect: unknown, CheckpointUnavailable: checkpointUnavailable,
		CheckpointScopeChanged: len(taskScopeChanged) > 0 && taskScopeChanged[0],
	}
	if !unknown && stop != RunStopScopeChanged && !checkpointUnavailable && (status == RunDone || status == RunFailed) &&
		(task.Source == ConversationTaskSourceChat || task.Source == ConversationTaskSourceLegacy) {
		review, err := loadTaskOperationReview(ctx, tx, policy, task)
		if err != nil {
			return err
		}
		facts.OperationReview = &review
		var hasItems, hasFileWrite bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+taskItemJoin+`)`,
			task.Revision, task.ConversationID, task.ID).Scan(&hasItems); err != nil {
			return err
		}
		blocker := ""
		facts.ChecklistEmpty = !hasItems
		if facts.ChecklistEmpty {
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations
				WHERE task_id = ? AND tool_name IN (?, ?) AND status IN ('succeeded','verified_applied') AND superseded = 0)`,
				task.ID, "file_write", "document_render").Scan(&hasFileWrite); err != nil {
				return err
			}
			facts.HasSuccessfulFileWrite = hasFileWrite
			facts.OperationsSettled = review.Settled
		}
		completion, err := getTaskCompletion(ctx, tx, task.ID, run.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && strings.TrimSpace(completion.Summary) != "" {
			facts.CompletionRecorded = true
			blocker, err = taskCompletionBlocker(ctx, tx, policy, task)
			if err != nil {
				return err
			}
			facts.CompletionEvidenceReady = blocker == ""
			if len(completion.Files) > 0 || check != nil {
				facts.CompletionEvidenceInvalid = check == nil || check.Invalid || check.ID != completion.ID || check.Revision != task.Revision
				facts.CompletionEvidenceReady = facts.CompletionEvidenceReady && !facts.CompletionEvidenceInvalid
			}
		}
	}
	decision := policy.Terminal(facts)
	if decision.State == "" {
		return ErrTaskConflict
	}
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return err
	}
	if checkpointInput == nil {
		ids, err := committedOperationIDs(ctx, tx, task.ID)
		if err != nil {
			return err
		}
		checkpointInput = &TaskCheckpointInput{Step: "attempt_finished", Summary: "保留已提交的工作项修订和可核验操作结果", OperationIDs: ids}
	}
	if decision.ClearBaseline {
		previous := *checkpointInput
		previous.BaselineDigest = ""
		previous.BaselineJSON = ""
		checkpointInput = &previous
	}
	if _, err := writeTaskCheckpoint(ctx, tx, task, run.ID, *checkpointInput, now); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state = ?, stop_reason = ?, active_run_id = NULL
		WHERE id = ? AND active_run_id = ? AND revision = ?`, decision.State, decision.StopReason, task.ID, run.ID, task.Revision)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrTaskConflict
	}
	_, err = tx.ExecContext(ctx, `UPDATE runs SET task_revision = ? WHERE id = ? AND conversation_task_id = ?`, task.Revision, run.ID, task.ID)
	return err
}

func loadTaskOperationReview(ctx context.Context, q taskQueryer, policy TaskPolicy, task *ConversationTask) (TaskOperationReviewDecision, error) {
	return reviewTaskOperations(ctx, q, policy, task)
}

func taskEmptyOperationsSettled(ctx context.Context, q taskQueryer, policy TaskPolicy, task *ConversationTask) (bool, error) {
	decision, err := loadTaskOperationReview(ctx, q, policy, task)
	return decision.Settled, err
}

func taskCompletionBlocker(ctx context.Context, q taskQueryer, policy TaskPolicy, task *ConversationTask) (string, error) {
	items, err := listTaskItems(ctx, q, task.ConversationID, task.ID, task.Revision)
	if err != nil {
		return "", err
	}
	for _, item := range items {
		if item.Status != WorkItemCompleted || item.NeedsReview {
			return "还有未完成或待核验的工作项，请先通过 TaskList 核对", nil
		}
	}
	decision, err := reviewTaskOperations(ctx, q, policy, task)
	if err != nil {
		return "", err
	}
	return decision.Blocker, nil
}

func committedOperationIDs(ctx context.Context, q taskQueryer, taskID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM conversation_task_operations WHERE task_id = ?
		AND status IN ('succeeded','failed','verified_applied','verified_not_applied') ORDER BY updated_at DESC,id ASC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// RecoverInterrupted reconciles any incomplete task bookkeeping after Run recovery.
// 每个任务独立事务；单条失败回滚该任务后继续，全局结算与过期处理也分别独立提交。
// The caller must hold the data directory execution lock.
func (r *ConversationTaskRepo) RecoverInterrupted(ctx context.Context) (int64, error) {
	report, err := r.RecoverInterruptedWithReport(ctx)
	return report.RecoveredTasks, err
}

// RecoverInterruptedWithReport 保留旧调用签名，同时返回可用于启动性能核验的安全计数。
func (r *ConversationTaskRepo) RecoverInterruptedWithReport(ctx context.Context) (TaskRecoveryReport, error) {
	report := TaskRecoveryReport{}
	pending, err := r.interruptedTaskRuns(ctx)
	if err != nil {
		return report, err
	}
	now := time.Now().UTC()
	var firstErr error
	for _, run := range pending {
		changed, err := r.recoverTaskAttempt(ctx, run, now)
		if err != nil {
			if ctx.Err() != nil {
				return report, ctx.Err()
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("recover task attempt %s: %w", run.ConversationTaskID, err)
			}
			continue
		}
		if changed {
			report.RecoveredTasks++
		}
	}
	supersessions, err := r.reconcileAutomaticSupersessions(ctx, now)
	report.SupersessionCandidates = supersessions.SupersessionCandidates
	report.SupersessionEligible = supersessions.SupersessionEligible
	report.SupersessionSettled = supersessions.SupersessionSettled
	report.SupersessionRevisionOrderSkip = supersessions.SupersessionRevisionOrderSkip
	report.SupersessionLegacyUnverifiable = supersessions.SupersessionLegacyUnverifiable
	report.SupersessionSuccessUnverifiable = supersessions.SupersessionSuccessUnverifiable
	report.SupersessionFactLoads = supersessions.SupersessionFactLoads
	report.SupersessionErrors = supersessions.SupersessionErrors
	report.SupersessionDuration = supersessions.SupersessionDuration
	if err != nil {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("recover task supersessions: %w", err)
		}
	}
	if err := r.recoverTaskMaintenance(ctx, func(ctx context.Context, tx *sql.Tx) error {
		return expireConflictRetries(ctx, tx, now)
	}); err != nil {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("recover task conflict retries: %w", err)
		}
	}
	return report, firstErr
}

func (r *ConversationTaskRepo) interruptedTaskRuns(ctx context.Context) ([]*Run, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+runColumns+` FROM runs r WHERE r.status IN ('interrupted','cancelled','failed','done')
		AND EXISTS(SELECT 1 FROM conversation_tasks t WHERE t.active_run_id = r.id AND t.id = r.conversation_task_id)
		ORDER BY r.created_at,r.id`)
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

func (r *ConversationTaskRepo) recoverTaskAttempt(ctx context.Context, run *Run, now time.Time) (bool, error) {
	var changed bool
	err := retryTransientSQLiteWrite(ctx, func() error {
		return r.recoverTaskAttemptOnce(ctx, run, now, &changed)
	})
	return changed, err
}

func (r *ConversationTaskRepo) recoverTaskAttemptOnce(ctx context.Context, run *Run, now time.Time, changed *bool) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var activeRunID string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(active_run_id,'') FROM conversation_tasks WHERE id=? AND conversation_id=?`,
		run.ConversationTaskID, run.ConversationID).Scan(&activeRunID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return tx.Commit()
		}
		return err
	}
	if activeRunID != run.ID {
		return tx.Commit()
	}
	*changed = true
	stop := run.StopReason
	if stop == "" {
		stop = RunStopInterrupted
	}
	failureCode := RunFailureCode(run.FailureCode)
	if failureCode == "" && run.Status == RunInterrupted {
		failureCode = RunFailureInterrupted
	}
	if err := finishTaskAttempt(r.taskPolicy, ctx, tx, run, run.Status, stop, failureCode, run.FailurePhase, nil, now, false, nil); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *ConversationTaskRepo) recoverTaskMaintenance(ctx context.Context, recover func(context.Context, *sql.Tx) error) error {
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

// 重启后不沿用旧的写冲突确认。已有 retry_of 的尝试交由实际回执或未知结果处理。
func expireConflictRetries(ctx context.Context, tx *sql.Tx, now time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT `+taskOperationColumns+taskOperationJoin+`
		WHERE o.status='retry_authorized' AND o.conflict_version<>'' AND t.state NOT IN ('ended','completed')
		AND NOT EXISTS(SELECT 1 FROM conversation_task_operations n WHERE n.retry_of=o.id)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var retries []*TaskOperation
	for rows.Next() {
		op, err := scanTaskOperation(rows)
		if err != nil {
			return err
		}
		retries = append(retries, op)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, op := range retries {
		task, err := queryTask(ctx, tx, `t.id=?`, op.TaskID)
		if err != nil {
			return err
		}
		if err := updateTaskOperation(ctx, tx, task, op, TaskOperationFailed, "写冲突确认已过期，请重新核对", true, op.TargetPath, now); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE conversation_tasks SET state=?,stop_reason=? WHERE id=? AND state=?`,
			ConversationTaskNeedsReview, RunStopWriteConflict, task.ID, ConversationTaskReady); err != nil {
			return err
		}
	}
	return nil
}
