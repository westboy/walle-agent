package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// TaskTerminalFacts 是一次执行收尾时已由仓储核实的事务内事实。
type TaskTerminalFacts struct {
	TaskLinked                bool
	CanAdopt                  bool
	RunStatus                 string
	RunSource                 string
	TaskSource                string
	StopReason                RunStopReason
	UnknownEffect             bool
	CheckpointUnavailable     bool
	CompletionRecorded        bool
	CompletionEvidenceReady   bool
	CompletionEvidenceInvalid bool
	ChecklistEmpty            bool
	OperationsSettled         bool
	HasSuccessfulFileWrite    bool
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

func finishTaskAttempt(policy TaskTerminalPolicy, ctx context.Context, tx *sql.Tx, run *Run, status string, stop RunStopReason,
	checkpointInput *TaskCheckpointInput, now time.Time, checkpointUnavailable bool, check *TaskCompletionCheck,
) error {
	canAdopt := run.Status == RunRunning && run.UserMessageID != ""
	if run.ConversationTaskID == "" && !canAdopt {
		return nil
	}
	if policy == nil {
		return ErrTaskPolicyRequired
	}
	if run.ConversationTaskID == "" {
		decision := policy(TaskTerminalFacts{CanAdopt: true, RunStatus: status, RunSource: run.Source, StopReason: stop})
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
		StopReason: stop, UnknownEffect: unknown, CheckpointUnavailable: checkpointUnavailable,
	}
	if !unknown && stop != RunStopScopeChanged && !checkpointUnavailable && (status == RunDone || status == RunFailed) &&
		(task.Source == ConversationTaskSourceChat || task.Source == ConversationTaskSourceLegacy) {
		var hasItems, hasFileWrite bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1`+taskItemJoin+`)`,
			task.Revision, task.ConversationID, task.ID).Scan(&hasItems); err != nil {
			return err
		}
		blocker := ""
		facts.ChecklistEmpty = !hasItems
		if facts.ChecklistEmpty {
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations
				WHERE task_id = ? AND tool_name = 'file_write' AND status IN ('succeeded','verified_applied') AND superseded = 0)`,
				task.ID).Scan(&hasFileWrite); err != nil {
				return err
			}
			facts.HasSuccessfulFileWrite = hasFileWrite
			facts.OperationsSettled, err = taskEmptyOperationsSettled(ctx, tx, task.ID)
			if err != nil {
				return err
			}
		}
		completion, err := getTaskCompletion(ctx, tx, task.ID, run.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && strings.TrimSpace(completion.Summary) != "" {
			facts.CompletionRecorded = true
			if !facts.ChecklistEmpty {
				blocker, err = taskCompletionBlocker(ctx, tx, task)
				if err != nil {
					return err
				}
			}
			facts.CompletionEvidenceReady = blocker == ""
			if len(completion.Files) > 0 || check != nil {
				facts.CompletionEvidenceInvalid = check == nil || check.Invalid || check.ID != completion.ID || check.Revision != task.Revision
				facts.CompletionEvidenceReady = facts.CompletionEvidenceReady && !facts.CompletionEvidenceInvalid
			}
		}
	}
	decision := policy(facts)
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

func taskEmptyOperationsSettled(ctx context.Context, q taskQueryer, taskID string) (bool, error) {
	var blocked bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations o
		WHERE o.task_id = ? AND (
			(o.status IN ('pending','unknown') AND o.review_required = 1)
			OR o.status IN ('retry_authorized','verified_not_applied')
		) AND NOT EXISTS (SELECT 1 FROM conversation_task_operations next WHERE next.retry_of = o.id))`, taskID).Scan(&blocked)
	return !blocked, err
}

func taskCompletionBlocker(ctx context.Context, q taskQueryer, task *ConversationTask) (string, error) {
	items, err := listTaskItems(ctx, q, task.ConversationID, task.ID, task.Revision)
	if err != nil {
		return "", err
	}
	for _, item := range items {
		if item.Status != WorkItemCompleted || item.NeedsReview {
			return "还有未完成或待核验的工作项，请先通过 TaskList 核对", nil
		}
	}
	rows, err := q.QueryContext(ctx, `SELECT o.id, o.tool_name, o.status FROM conversation_task_operations o
		WHERE o.task_id = ? AND (
			(o.status IN ('pending','unknown') AND `+taskOperationReviewFilter+`) OR
			o.status IN ('retry_authorized','verified_not_applied') OR
			(o.status = 'failed' AND o.accepted_failure = 0 AND o.superseded = 0)
		) AND NOT EXISTS (SELECT 1 FROM conversation_task_operations next WHERE next.retry_of = o.id)
		ORDER BY o.created_at, o.id`, task.ID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var failed []string
	for rows.Next() {
		var id, name string
		var status TaskOperationStatus
		if err := rows.Scan(&id, &name, &status); err != nil {
			return "", err
		}
		if name != "shell_exec" || status != TaskOperationFailed {
			return "仍有未解决的操作，请核对结果，勿重复提交完成或重放操作", nil
		}
		failed = append(failed, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(failed) > 0 {
		return "尚有失败的命令，操作 ID 为 " + strings.Join(failed, ", ") + "。仅在已通过后续操作替代并验证时，重新调用 TaskComplete，在 supersededOperationIds 数组列出已替代的 ID 并在 evidence 中说明依据。否则说明阻塞并停止", nil
	}
	return "", nil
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
// The caller must hold the data directory execution lock.
func (r *ConversationTaskRepo) RecoverInterrupted(ctx context.Context) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+runColumns+` FROM runs r WHERE r.status IN ('interrupted','cancelled','failed','done')
		AND EXISTS(SELECT 1 FROM conversation_tasks t WHERE t.active_run_id = r.id AND t.id = r.conversation_task_id)`)
	if err != nil {
		return 0, err
	}
	var pending []*Run
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		pending = append(pending, run)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	for _, run := range pending {
		stop := run.StopReason
		if stop == "" {
			stop = RunStopInterrupted
		}
		if err := finishTaskAttempt(r.taskPolicy.Terminal, ctx, tx, run, run.Status, stop, nil, now, false, nil); err != nil {
			return 0, err
		}
	}
	if err := expireConflictRetries(ctx, tx, now); err != nil {
		return 0, err
	}
	return int64(len(pending)), tx.Commit()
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
