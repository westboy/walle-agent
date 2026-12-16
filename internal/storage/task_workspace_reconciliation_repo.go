package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

// TaskWorkspaceChange 描述一次工作区恢复吸收的内容变化及其证据关联。
type TaskWorkspaceChange struct {
	Kind        string `json:"kind"`
	Path        string `json:"path,omitempty"`
	OperationID string `json:"operationId,omitempty"`
	BeforeHash  string `json:"beforeHash,omitempty"`
	AfterHash   string `json:"afterHash,omitempty"`
}

// TaskWorkspaceReconciliation 保存检查点推进与旧回执过期的原子恢复结果。
type TaskWorkspaceReconciliation struct {
	ID                   string
	TaskID               string
	SourceRunID          string
	PreviousCheckpointID string
	CheckpointID         string
	TaskRevision         int64
	Changes              []TaskWorkspaceChange
	CreatedAt            time.Time
}

// ReconcileTaskWorkspaceInput 描述经调用方核验的工作区变化和预期任务状态。
type ReconcileTaskWorkspaceInput struct {
	ConversationID      string
	TaskID              string
	SourceRunID         string
	ExpectedActiveRunID string
	ExpectedRevision    int64
	Changes             []TaskWorkspaceChange
	StaleOperationIDs   []string
	Checkpoint          TaskCheckpointInput
}

// ReconcileWorkspace 原子提交旧证据过期、检查点推进、任务修订和恢复记录。
func (r *ConversationTaskRepo) ReconcileWorkspace(ctx context.Context, input ReconcileTaskWorkspaceInput) (*ConversationTask, error) {
	if r.taskPolicy.Reconciliation == nil {
		return nil, ErrTaskPolicyRequired
	}
	if input.ConversationID == "" || input.TaskID == "" || input.SourceRunID == "" {
		return nil, ErrTaskConflict
	}
	for _, change := range input.Changes {
		if !validTaskEvidence(change.Kind, 64) || change.Kind == "" || !validTaskEvidence(change.Path, 600) ||
			!validTaskEvidence(change.OperationID, 128) || !validTaskEvidence(change.BeforeHash, 64) || !validTaskEvidence(change.AfterHash, 64) {
			return nil, ErrTaskConflict
		}
		if change.Path != "" && !filepath.IsLocal(filepath.FromSlash(change.Path)) {
			return nil, ErrTaskConflict
		}
	}
	changes, err := json.Marshal(input.Changes)
	if err != nil || len(changes) > 1<<20 {
		return nil, ErrTaskConflict
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.id = ?`, input.ConversationID, input.TaskID)
	if err != nil {
		return nil, err
	}
	sourceRun, err := getRunIn(ctx, tx, input.ConversationID, input.SourceRunID)
	if err != nil {
		return nil, err
	}
	if sourceRun.ConversationTaskID != task.ID || sourceRun.ID != task.LatestRunID {
		return nil, ErrTaskConflict
	}
	if input.ExpectedActiveRunID != "" && input.SourceRunID != input.ExpectedActiveRunID {
		return nil, ErrTaskConflict
	}
	unknown, err := taskHasReviewRequiredEffects(ctx, tx, task.ID)
	if err != nil {
		return nil, err
	}
	decision := r.taskPolicy.Reconciliation(TaskWorkspaceReconciliationFacts{
		State: task.State, StopReason: task.StopReason, ActiveRunID: task.ActiveRunID,
		ExpectedActiveRunID: input.ExpectedActiveRunID, Revision: task.Revision,
		ExpectedRevision: input.ExpectedRevision, UnknownEffect: unknown,
	})
	if !decision.Allowed {
		return nil, ErrTaskConflict
	}
	now := time.Now().UTC()
	for _, operationID := range input.StaleOperationIDs {
		result, err := tx.ExecContext(ctx, `UPDATE conversation_task_operations
			SET evidence_stale=1,updated_at=? WHERE id=? AND task_id=? AND status='succeeded'`, now, operationID, task.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := result.RowsAffected(); n != 1 {
			return nil, ErrTaskConflict
		}
	}
	if err := bumpTaskRevision(ctx, tx, task, now); err != nil {
		return nil, err
	}
	previousCheckpointID := task.CheckpointID
	checkpoint, err := writeTaskCheckpoint(ctx, tx, task, input.SourceRunID, input.Checkpoint, now)
	if err != nil {
		return nil, err
	}
	reconciliationID := uuid.NewString()
	if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_workspace_reconciliations
		(id,task_id,source_run_id,previous_checkpoint_id,checkpoint_id,task_revision,changes_json,created_at)
		VALUES (?,?,?,?,?,?,?,?)`, reconciliationID, task.ID, input.SourceRunID, previousCheckpointID,
		checkpoint.ID, task.Revision, string(changes), now); err != nil {
		return nil, err
	}
	if input.ExpectedActiveRunID == "" {
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state=?,stop_reason=?,active_run_id=NULL WHERE id=?`, decision.State, decision.StopReason, task.ID); err != nil {
			return nil, err
		}
	} else if _, err := tx.ExecContext(ctx, `UPDATE runs SET checkpoint_id=?,task_revision=? WHERE id=? AND conversation_task_id=?`, checkpoint.ID, task.Revision, input.SourceRunID, task.ID); err != nil {
		return nil, err
	}
	return commitTask(ctx, tx, task.ID)
}

func getWorkspaceReconciliationIn(ctx context.Context, q taskQueryer, taskID, checkpointID string) (*TaskWorkspaceReconciliation, error) {
	return scanTaskWorkspaceReconciliation(q.QueryRowContext(ctx, `SELECT id,task_id,source_run_id,previous_checkpoint_id,checkpoint_id,task_revision,changes_json,created_at
		FROM conversation_task_workspace_reconciliations WHERE task_id=? AND checkpoint_id=?`, taskID, checkpointID))
}

func getLatestWorkspaceReconciliationIn(ctx context.Context, q taskQueryer, taskID, runID string) (*TaskWorkspaceReconciliation, error) {
	return scanTaskWorkspaceReconciliation(q.QueryRowContext(ctx, `SELECT id,task_id,source_run_id,previous_checkpoint_id,checkpoint_id,task_revision,changes_json,created_at
		FROM conversation_task_workspace_reconciliations WHERE task_id=? AND source_run_id=?
		ORDER BY task_revision DESC,rowid DESC LIMIT 1`, taskID, runID))
}

func scanTaskWorkspaceReconciliation(row interface{ Scan(...any) error }) (*TaskWorkspaceReconciliation, error) {
	var item TaskWorkspaceReconciliation
	var changesJSON string
	err := row.Scan(&item.ID, &item.TaskID, &item.SourceRunID, &item.PreviousCheckpointID, &item.CheckpointID, &item.TaskRevision, &changesJSON, &item.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(changesJSON), &item.Changes); err != nil {
		return nil, err
	}
	return &item, nil
}

// GetWorkspaceReconciliation 按会话、任务和检查点归属读取一次恢复记录。
func (r *ConversationTaskRepo) GetWorkspaceReconciliation(ctx context.Context, conversationID, taskID, checkpointID string) (*TaskWorkspaceReconciliation, error) {
	if _, err := r.Get(ctx, conversationID, taskID); err != nil {
		return nil, err
	}
	return getWorkspaceReconciliationIn(ctx, r.db, taskID, checkpointID)
}

// GetLatestWorkspaceReconciliationForRun 读取会话任务最新执行对应的最近一次工作区恢复记录。
func (r *ConversationTaskRepo) GetLatestWorkspaceReconciliationForRun(ctx context.Context, conversationID, taskID, runID string) (*TaskWorkspaceReconciliation, error) {
	task, err := r.Get(ctx, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	if runID == "" || task.LatestRunID != runID {
		return nil, ErrNotFound
	}
	return getLatestWorkspaceReconciliationIn(ctx, r.db, taskID, runID)
}
