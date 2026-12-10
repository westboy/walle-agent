package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// TaskCompletionInput is the explicit completion candidate produced inside an admitted Run.
type TaskCompletionInput struct {
	Summary  string
	Evidence string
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
	ready, err := taskHasCompletionEvidence(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	if !ready {
		return nil, ErrTaskConflict
	}
	existing, err := getTaskCompletion(ctx, tx, task.ID, runID)
	if err == nil {
		if existing.Summary != summary || existing.Evidence != evidence {
			return nil, ErrTaskConflict
		}
		return existing, tx.Commit()
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	now := time.Now().UTC()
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
