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

// TaskCompletionInput is the explicit completion candidate produced inside an admitted Run.
type TaskCompletionInput struct {
	Summary                string
	Evidence               string
	SupersededOperationIDs []string
}

// TaskCompletion is durable evidence that the model explicitly declared the task complete.
type TaskCompletion struct {
	ID        string
	TaskID    string
	RunID     string
	Summary   string
	Evidence  string
	CreatedAt time.Time
}

// RecordCompletion validates and stores one explicit completion candidate for the active Run.
func (r *WorkItemRepo) RecordCompletion(ctx context.Context, conversationID, runID string, input TaskCompletionInput) (*TaskCompletion, error) {
	summary := strings.TrimSpace(input.Summary)
	evidence := strings.TrimSpace(input.Evidence)
	if summary == "" || !validTaskEvidence(summary, 2000) || !validTaskEvidence(evidence, 4000) {
		return nil, ErrTaskConflict
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	run, err := getRunIn(ctx, tx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	task, err := ensureActiveTask(ctx, tx, run)
	if err != nil {
		return nil, err
	}
	if task.State == ConversationTaskNeedsReview {
		return nil, ErrTaskNeedsReview
	}
	existing, err := getTaskCompletion(ctx, tx, task.ID, runID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	now := time.Now().UTC()
	if existing == nil && len(input.SupersededOperationIDs) != 0 {
		if evidence == "" || task.Source != ConversationTaskSourceChat && task.Source != ConversationTaskSourceLegacy {
			return nil, fmt.Errorf("需要在 evidence 中说明本次普通任务的替代操作和验证结果: %w", ErrTaskConflict)
		}
		for _, id := range input.SupersededOperationIDs {
			if err := supersedeFailedOperation(ctx, tx, task, id, evidence, now); err != nil {
				return nil, err
			}
		}
	}
	blocker, err := taskCompletionBlocker(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	if blocker != "" {
		return nil, fmt.Errorf("%w。%s", ErrTaskConflict, blocker)
	}
	if existing != nil {
		if existing.Summary != summary || existing.Evidence != evidence {
			return nil, ErrTaskConflict
		}
		return existing, tx.Commit()
	}
	completion := &TaskCompletion{ID: uuid.NewString(), TaskID: task.ID, RunID: runID, Summary: summary, Evidence: evidence, CreatedAt: now}
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_completions
		(id,task_id,run_id,summary,evidence,created_at) VALUES (?,?,?,?,?,?)`, completion.ID, completion.TaskID, completion.RunID,
		completion.Summary, completion.Evidence, completion.CreatedAt); err != nil {
		return nil, err
	}
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return nil, err
	}
	if _, err := writeTaskCheckpoint(ctx, tx, task, runID, TaskCheckpointInput{
		Step: "completion_declared", Summary: summary,
	}, now); err != nil {
		return nil, err
	}
	return completion, tx.Commit()
}

// 只结算明确指定且已有后续成功回执的失败操作。保留原始回执，随完成证据一起提交或回滚。
func supersedeFailedOperation(ctx context.Context, tx *sql.Tx, task *ConversationTask, id, evidence string, now time.Time) error {
	var fileWrite bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations
		WHERE id=? AND task_id=? AND tool_name='file_write' AND status='failed' AND not_started=1 AND target_path<>''
		AND accepted_failure=0 AND superseded=0
		AND EXISTS (SELECT 1 FROM conversation_task_operations later WHERE later.task_id=conversation_task_operations.task_id
			AND later.tool_name='file_write' AND later.status='succeeded' AND later.evidence_stale=0
			AND later.target_path=conversation_task_operations.target_path
			AND COALESCE(later.work_item_id,'')=COALESCE(conversation_task_operations.work_item_id,'')
			AND EXISTS (SELECT 1 FROM conversation_task_operation_resolutions later_result
				WHERE later_result.operation_id=later.id AND later_result.decision='succeeded'
				AND later_result.task_revision > (SELECT MAX(failed_result.task_revision) FROM conversation_task_operation_resolutions failed_result
					WHERE failed_result.operation_id=conversation_task_operations.id AND failed_result.decision='failed'))))`, id, task.ID).Scan(&fileWrite); err != nil {
		return err
	}
	if fileWrite {
		res, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations SET superseded=1,updated_at=?
			WHERE id=? AND task_id=? AND tool_name='file_write' AND status='failed' AND not_started=1`, now, id, task.ID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("检查文件拒绝替代结果: %w", err)
		}
		if n != 1 {
			return fmt.Errorf("%w。只能替代已有同工作项同路径后续成功回执的文件写前拒绝", ErrTaskConflict)
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
			(operation_id,task_revision,decision,evidence,created_at) VALUES (?,?,?,?,?)`,
			id, task.Revision+1, TaskOperationSuperseded, "TaskComplete: "+evidence, now)
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations AS failed
		SET superseded=1, updated_at=? WHERE id=? AND task_id=? AND tool_name='shell_exec'
		AND status='failed' AND accepted_failure=0 AND superseded=0
		AND EXISTS (SELECT 1 FROM conversation_task_operations later WHERE later.task_id=failed.task_id
			AND later.tool_name='shell_exec' AND later.status='succeeded' AND later.rowid>failed.rowid)`, now, id, task.ID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("检查命令替代结果: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("%w。只能替代当前任务中已有后续成功命令回执的失败命令", ErrTaskConflict)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_task_operation_resolutions
		(operation_id,task_revision,decision,evidence,created_at) VALUES (?,?,?,?,?)`,
		id, task.Revision+1, TaskOperationSuperseded, "TaskComplete: "+evidence, now)
	return err
}

// GetCompletion returns the explicit completion candidate for one task and Run.
func (r *ConversationTaskRepo) GetCompletion(ctx context.Context, conversationID, taskID, runID string) (*TaskCompletion, error) {
	if _, err := r.Get(ctx, conversationID, taskID); err != nil {
		return nil, err
	}
	return getTaskCompletion(ctx, r.db, taskID, runID)
}

func getTaskCompletion(ctx context.Context, q taskQueryer, taskID, runID string) (*TaskCompletion, error) {
	var completion TaskCompletion
	err := q.QueryRowContext(ctx, `SELECT id,task_id,run_id,summary,evidence,created_at
		FROM conversation_task_completions WHERE task_id = ? AND run_id = ?`, taskID, runID).
		Scan(&completion.ID, &completion.TaskID, &completion.RunID, &completion.Summary, &completion.Evidence, &completion.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &completion, err
}
