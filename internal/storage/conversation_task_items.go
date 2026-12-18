package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

const taskItemColumns = `i.id, t.conversation_id, v.run_id, v.subject, v.description, v.active_form, v.status,
	i.created_at, v.updated_at, t.id, COALESCE(i.legacy_item_id,''), i.created_by_run_id, v.revision, v.needs_review`

const taskItemJoin = ` FROM conversation_task_items i JOIN conversation_tasks t ON t.id = i.task_id
	JOIN conversation_task_item_revisions v ON v.item_id = i.id AND v.revision = (SELECT MAX(v2.revision)
	 FROM conversation_task_item_revisions v2 WHERE v2.item_id = i.id AND v2.revision <= ?)
	WHERE t.conversation_id = ? AND t.id = ? AND v.deleted = 0`

// ListItems returns the current checklist for the owning conversation.
func (r *ConversationTaskRepo) ListItems(ctx context.Context, conversationID, taskID string) ([]WorkItem, error) {
	task, err := r.Get(ctx, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	return listTaskItems(ctx, r.db, conversationID, taskID, task.Revision)
}

func listTaskItems(ctx context.Context, q taskQueryer, conversationID, taskID string, revision int64) ([]WorkItem, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+taskItemColumns+taskItemJoin+` ORDER BY i.created_at ASC,
		(SELECT MIN(created.revision) FROM conversation_task_item_revisions created WHERE created.item_id = i.id),
		COALESCE(i.legacy_item_id, i.id), i.id`, revision, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []WorkItem
	for rows.Next() {
		item, err := scanTaskItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	return items, rows.Err()
}

func getTaskItem(ctx context.Context, q taskQueryer, task *ConversationTask, id string) (*WorkItem, error) {
	return scanTaskItem(q.QueryRowContext(ctx, `SELECT `+taskItemColumns+taskItemJoin+` AND i.id = ?`, task.Revision, task.ConversationID, task.ID, id))
}

func scanTaskItem(row interface{ Scan(...any) error }) (*WorkItem, error) {
	var item WorkItem
	err := row.Scan(&item.ID, &item.ConversationID, &item.RunID, &item.Subject, &item.Description, &item.ActiveForm, &item.Status,
		&item.CreatedAt, &item.UpdatedAt, &item.TaskID, &item.LegacyItemID, &item.CreatedByRunID, &item.Revision, &item.NeedsReview)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	item.UpdatedByRunID = item.RunID
	return &item, err
}

func insertTaskItem(ctx context.Context, tx *sql.Tx, item *WorkItem) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_items (id,task_id,legacy_item_id,created_by_run_id,created_at)
		VALUES (?,?,?,?,?)`, item.ID, item.TaskID, nullIfEmpty(item.LegacyItemID), item.CreatedByRunID, item.CreatedAt); err != nil {
		return err
	}
	return appendTaskItemRevision(ctx, tx, item, false)
}

func appendTaskItemRevision(ctx context.Context, tx *sql.Tx, item *WorkItem, deleted bool) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_item_revisions
		(item_id,revision,run_id,subject,description,active_form,status,deleted,needs_review,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`, item.ID, item.Revision, item.UpdatedByRunID, item.Subject, item.Description,
		item.ActiveForm, item.Status, deleted, item.NeedsReview, item.UpdatedAt)
	return err
}

func bumpTaskRevision(ctx context.Context, tx *sql.Tx, task *ConversationTask, now time.Time) error {
	result, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET revision = revision + 1, updated_at = ? WHERE id = ? AND revision = ?`, now, task.ID, task.Revision)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		var actual int64
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM conversation_tasks WHERE id = ?`, task.ID).Scan(&actual); err != nil {
			return errors.Join(ErrTaskConflict, err)
		}
		return &TaskConflictError{ExpectedRevision: task.Revision, ActualRevision: actual}
	}
	task.Revision++
	task.UpdatedAt = now
	return nil
}

// CreateForExecution atomically assigns a durable task on the first checklist entry of an admitted Run.
func (r *WorkItemRepo) CreateForExecution(ctx context.Context, item *WorkItem) error {
	if item.Status == "" {
		item.Status = WorkItemPending
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	run, err := getRunIn(ctx, tx, item.ConversationID, item.RunID)
	if errors.Is(err, ErrNotFound) {
		var found bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE id = ?)`, item.RunID).Scan(&found); err != nil {
			return err
		}
		if found {
			return ErrNotFound
		}
		if err := insertLegacyWorkItem(ctx, tx, item); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	if run.Source == RunSourcePlanGeneration {
		return ErrTaskNotApplicable
	}
	task, err := ensureActiveTask(ctx, tx, run)
	if errors.Is(err, ErrTaskNotApplicable) {
		if err := insertLegacyWorkItem(ctx, tx, item); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return err
	}
	item.ID, item.TaskID, item.CreatedByRunID, item.UpdatedByRunID = uuid.NewString(), task.ID, run.ID, run.ID
	item.CreatedAt, item.UpdatedAt, item.Revision = now, now, task.Revision
	if err := insertTaskItem(ctx, tx, item); err != nil {
		return err
	}
	return tx.Commit()
}

func activeTaskForRun(ctx context.Context, q taskQueryer, runID string) (*ConversationTask, error) {
	return queryTask(ctx, q, `t.active_run_id = ? AND EXISTS (
		SELECT 1 FROM runs r WHERE r.id = t.active_run_id AND r.conversation_id = t.conversation_id
		AND r.conversation_task_id = t.id AND r.status = 'running')`, runID)
}

// TaskForActiveExecution is a lightweight ownership read for post-commit refresh events.
func (r *WorkItemRepo) TaskForActiveExecution(ctx context.Context, conversationID, runID string) (*ConversationTask, error) {
	task, err := activeTaskForRun(ctx, r.db, runID)
	if err == nil && task.ConversationID != conversationID {
		return nil, ErrNotFound
	}
	return task, err
}

// SetApprovalWaiting records an already admitted task's approval wait without creating a new task.
func (r *WorkItemRepo) SetApprovalWaiting(ctx context.Context, conversationID, runID string, waiting bool) (*ConversationTask, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	task, err := activeTaskForRun(ctx, tx, runID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if task.ConversationID != conversationID {
		return nil, ErrNotFound
	}
	from, to := ConversationTaskWaitingApproval, ConversationTaskRunning
	if waiting {
		from, to = to, from
	}
	if task.State != from {
		return nil, nil
	}
	result, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state = ?, revision = revision + 1, updated_at = ?
		WHERE id = ? AND active_run_id = ? AND revision = ? AND state = ?`, to, time.Now().UTC(), task.ID, runID, task.Revision, from)
	if err != nil {
		return nil, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return nil, nil
	}
	return commitTask(ctx, tx, task.ID)
}

// ListForExecution reads a checklist only through its currently active Run or its legacy Run scope.
func (r *WorkItemRepo) ListForExecution(ctx context.Context, runID string) ([]WorkItem, error) {
	task, err := activeTaskForRun(ctx, r.db, runID)
	if errors.Is(err, ErrNotFound) {
		return r.ListByRun(ctx, runID)
	}
	if err != nil {
		return nil, err
	}
	return listTaskItems(ctx, r.db, task.ConversationID, task.ID, task.Revision)
}

// GetForExecution reads one checklist item through the same ownership boundary.
func (r *WorkItemRepo) GetForExecution(ctx context.Context, runID, itemID string) (*WorkItem, error) {
	task, err := activeTaskForRun(ctx, r.db, runID)
	if errors.Is(err, ErrNotFound) {
		return r.GetInRun(ctx, runID, itemID)
	}
	if err != nil {
		return nil, err
	}
	return getTaskItem(ctx, r.db, task, itemID)
}

// UpdateForExecution appends an immutable revision to the admitted task's checklist.
func (r *WorkItemRepo) UpdateForExecution(ctx context.Context, runID, itemID string, changes WorkItemChanges) (*WorkItem, error) {
	return r.changeForExecution(ctx, runID, itemID, changes, false)
}

// DeleteForExecution hides an item from the current checklist while preserving history.
func (r *WorkItemRepo) DeleteForExecution(ctx context.Context, runID, itemID string) (*WorkItem, error) {
	return r.changeForExecution(ctx, runID, itemID, WorkItemChanges{}, true)
}

func (r *WorkItemRepo) changeForExecution(ctx context.Context, runID, itemID string, changes WorkItemChanges, deleted bool) (*WorkItem, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	task, err := activeTaskForRun(ctx, tx, runID)
	if errors.Is(err, ErrNotFound) {
		var status, source string
		err := tx.QueryRowContext(ctx, `SELECT status,source FROM runs WHERE id = ?`, runID).Scan(&status, &source)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil && (status != RunRunning || source == RunSourcePlanGeneration) {
			return nil, ErrNotFound
		}
		if deleted {
			conversationID, err := deleteLegacyWorkItem(ctx, tx, runID, itemID)
			if err != nil {
				return nil, err
			}
			return &WorkItem{ID: itemID, ConversationID: conversationID, RunID: runID}, tx.Commit()
		}
		item, err := updateLegacyWorkItem(ctx, tx, runID, itemID, changes)
		if err != nil {
			return nil, err
		}
		return item, tx.Commit()
	}
	if err != nil {
		return nil, err
	}
	var source string
	if err := tx.QueryRowContext(ctx, `SELECT source FROM runs WHERE id = ?`, runID).Scan(&source); err != nil {
		return nil, err
	}
	if source == RunSourcePlanGeneration {
		return nil, ErrTaskNotApplicable
	}
	item, err := getTaskItem(ctx, tx, task, itemID)
	if err != nil {
		return nil, err
	}
	if item.NeedsReview && (deleted || changes.Status == WorkItemCompleted) {
		return nil, ErrTaskNeedsReview
	}
	unchanged := !deleted &&
		(changes.Subject == nil || *changes.Subject == item.Subject) &&
		(changes.Description == nil || *changes.Description == item.Description) &&
		(changes.ActiveForm == nil || *changes.ActiveForm == item.ActiveForm) &&
		(changes.Status == "" || changes.Status == item.Status)
	if unchanged {
		return item, nil
	}
	if changes.Subject != nil {
		item.Subject = *changes.Subject
	}
	if changes.Description != nil {
		item.Description = *changes.Description
	}
	if changes.ActiveForm != nil {
		item.ActiveForm = *changes.ActiveForm
	}
	if changes.Status != "" {
		item.Status = changes.Status
	}
	now := time.Now().UTC()
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return nil, err
	}
	item.RunID, item.UpdatedByRunID, item.Revision, item.UpdatedAt = runID, runID, task.Revision, now
	if err := appendTaskItemRevision(ctx, tx, item, deleted); err != nil {
		return nil, err
	}
	return item, tx.Commit()
}
