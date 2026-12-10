package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

func eligibleForTaskAtStop(reason RunStopReason) bool {
	switch reason {
	case RunStopIterationLimit, RunStopTemporaryFailure, RunStopUserCancelled, RunStopInterrupted, RunStopScopeChanged,
		RunStopUnknownEffect, RunStopAuthorizationExpired, RunStopAuthorizationRevoked:
		return true
	default:
		return false
	}
}

func finishTaskAttempt(ctx context.Context, tx *sql.Tx, run *Run, status string, stop RunStopReason,
	checkpointInput *TaskCheckpointInput, now time.Time, checkpointUnavailable bool,
) error {
	if run.ConversationTaskID == "" {
		if !eligibleForTaskAtStop(stop) || run.Status != RunRunning || run.UserMessageID == "" {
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
	state := ConversationTaskReady
	if checkpointUnavailable && !unknown {
		stop = RunStopScopeChanged
	}
	if unknown || stop == RunStopScopeChanged {
		state = ConversationTaskNeedsReview
		if unknown && stop != RunStopScopeChanged {
			stop = RunStopUnknownEffect
		}
	} else if run.Source == RunSourcePlanGeneration && status == RunDone {
		state = ConversationTaskAwaitingPlan
	} else if status == RunDone && (task.Source == ConversationTaskSourceChat || task.Source == ConversationTaskSourceLegacy) {
		completion, err := getTaskCompletion(ctx, tx, task.ID, run.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if err == nil && strings.TrimSpace(completion.Summary) != "" {
			ready, err := taskHasCompletionEvidence(ctx, tx, task)
			if err != nil {
				return err
			}
			if ready {
				state = ConversationTaskCompleted
			}
		}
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
	if unknown || stop == RunStopScopeChanged {
		previous := *checkpointInput
		previous.BaselineDigest = ""
		checkpointInput = &previous
	}
	if _, err := writeTaskCheckpoint(ctx, tx, task, run.ID, *checkpointInput, now); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state = ?, stop_reason = ?, active_run_id = NULL
		WHERE id = ? AND active_run_id = ? AND revision = ?`, state, stop, task.ID, run.ID, task.Revision)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrTaskConflict
	}
	_, err = tx.ExecContext(ctx, `UPDATE runs SET task_revision = ? WHERE id = ? AND conversation_task_id = ?`, task.Revision, run.ID, task.ID)
	return err
}

func taskHasCompletionEvidence(ctx context.Context, q taskQueryer, task *ConversationTask) (bool, error) {
	items, err := listTaskItems(ctx, q, task.ConversationID, task.ID, task.Revision)
	if err != nil {
		return false, err
	}
	for _, item := range items {
		if item.Status != WorkItemCompleted || item.NeedsReview {
			return false, nil
		}
	}
	var unresolved bool
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_operations o
		WHERE o.task_id = ? AND (
			o.status IN ('retry_authorized','verified_not_applied') OR
			(o.status = 'failed' AND o.accepted_failure = 0 AND o.superseded = 0)
		) AND NOT EXISTS (SELECT 1 FROM conversation_task_operations next WHERE next.retry_of = o.id))`, task.ID).Scan(&unresolved)
	return err == nil && !unresolved, err
}

func committedOperationIDs(ctx context.Context, q taskQueryer, taskID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM conversation_task_operations WHERE task_id = ?
		AND status IN ('succeeded','failed','verified_applied','verified_not_applied') ORDER BY updated_at DESC,id ASC LIMIT 128`, taskID)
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
		if err := finishTaskAttempt(ctx, tx, run, run.Status, stop, nil, now, false); err != nil {
			return 0, err
		}
	}
	return int64(len(pending)), tx.Commit()
}
