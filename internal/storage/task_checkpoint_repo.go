package storage

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// TaskCheckpointInput advances recovery only with already durable operation receipts.
type TaskCheckpointInput struct {
	Step, Summary  string
	OperationIDs   []string
	BaselineDigest string
	BaselineJSON   string
}

// ErrTaskCheckpointValidation marks rejected checkpoint input while remaining compatible with ErrTaskConflict.
var ErrTaskCheckpointValidation = fmt.Errorf("%w: 检查点输入无效", ErrTaskConflict)

// ValidateTaskCheckpointInput checks checkpoint size and shape before a terminal transaction is started.
func ValidateTaskCheckpointInput(input TaskCheckpointInput) error {
	if input.BaselineDigest != "" {
		if digest, err := hex.DecodeString(input.BaselineDigest); err != nil || len(digest) != 32 {
			return fmt.Errorf("%w: baseline digest", ErrTaskCheckpointValidation)
		}
	}
	if input.BaselineJSON != "" && (!json.Valid([]byte(input.BaselineJSON)) || len(input.BaselineJSON) > 1<<20) {
		return fmt.Errorf("%w: baseline JSON", ErrTaskCheckpointValidation)
	}
	if strings.TrimSpace(input.Step) == "" || !validTaskEvidence(input.Step, 200) || !validTaskEvidence(input.Summary, 4000) {
		return fmt.Errorf("%w: step or summary", ErrTaskCheckpointValidation)
	}
	receipts := make([]string, 0, len(input.OperationIDs))
	seen := make(map[string]bool, len(input.OperationIDs))
	for _, operationID := range input.OperationIDs {
		if !seen[operationID] {
			seen[operationID] = true
			receipts = append(receipts, operationID)
		}
	}
	data, err := json.Marshal(receipts)
	if err != nil || len(data) > 1<<20 {
		return fmt.Errorf("%w: operation IDs", ErrTaskCheckpointValidation)
	}
	return nil
}

// TaskCheckpoint is a versioned read boundary for a future attempt.
type TaskCheckpoint struct {
	ID, TaskID, RunID, Step, Summary string
	BaselineDigest                   string
	BaselineJSON                     string
	OperationIDs                     []string
	Sequence, TaskRevision           int64
	CreatedAt                        time.Time
}

// ConversationTaskView is a consistent read of task ownership, checklist and operations.
type ConversationTaskView struct {
	Task        *ConversationTask
	Items       []WorkItem
	Operations  []TaskOperation
	Attempts    []TaskOperationAttemptFact
	Resolutions []TaskOperationResolutionFact
}

// TaskResumeFacts is the committed business context for an admitted continuation.
type TaskResumeFacts struct {
	Completion              *TaskCompletion
	Task                    *ConversationTask
	Checkpoint              *TaskCheckpoint
	Items                   []WorkItem
	Operations              []TaskOperation
	Attempts                []TaskOperationAttemptFact
	Resolutions             []TaskOperationResolutionFact
	WorkspaceReconciliation *TaskWorkspaceReconciliation
	ChecklistCreated        bool
}

// GetView reads the task, current checklist revision and operation receipts under one SQLite snapshot.
func (r *ConversationTaskRepo) GetView(ctx context.Context, conversationID, taskID string) (*ConversationTaskView, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.id = ?`, conversationID, taskID)
	if err != nil {
		return nil, err
	}
	view, err := loadTaskView(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	return view, tx.Commit()
}

func loadTaskView(ctx context.Context, q taskQueryer, task *ConversationTask) (*ConversationTaskView, error) {
	items, err := listTaskItems(ctx, q, task.ConversationID, task.ID, task.Revision)
	if err != nil {
		return nil, err
	}
	operations, err := listTaskOperations(ctx, q, task.ConversationID, task.ID)
	if err != nil {
		return nil, err
	}
	history, err := loadTaskSettlementFacts(ctx, q, task, TaskSettlementRequest{})
	if err != nil {
		return nil, err
	}
	return &ConversationTaskView{Task: task, Items: items, Operations: operations, Attempts: history.Attempts, Resolutions: history.Resolutions}, nil
}

// GetViewWithReview 在同一事务快照内返回任务视图与当前操作政策判定。
func (r *ConversationTaskRepo) GetViewWithReview(ctx context.Context, conversationID, taskID string) (*ConversationTaskView, *TaskOperationReviewDecision, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	task, err := queryTask(ctx, tx, `t.conversation_id = ? AND t.id = ?`, conversationID, taskID)
	if err != nil {
		return nil, nil, err
	}
	items, err := listTaskItems(ctx, tx, task.ConversationID, task.ID, task.Revision)
	if err != nil {
		return nil, nil, err
	}
	facts, err := loadTaskSettlementFacts(ctx, tx, task, TaskSettlementRequest{})
	if err != nil {
		return nil, nil, err
	}
	view := &ConversationTaskView{Task: task, Items: items, Operations: facts.Operations, Attempts: facts.Attempts, Resolutions: facts.Resolutions}
	var review *TaskOperationReviewDecision
	if (task.Source == ConversationTaskSourceChat || task.Source == ConversationTaskSourceLegacy) && r.taskPolicy.Review != nil {
		itemFacts, err := loadTaskItemProgressFacts(ctx, tx, task.ID)
		if err != nil {
			return nil, nil, err
		}
		decision, err := reviewTaskOperationsWithFacts(r.taskPolicy, task, facts, itemFacts)
		if err != nil {
			return nil, nil, err
		}
		review = &decision
	}
	return view, review, tx.Commit()
}

// GetCheckpoint requires single-task and conversation ownership for the referenced checkpoint.
func (r *ConversationTaskRepo) GetCheckpoint(ctx context.Context, conversationID, taskID, checkpointID string) (*TaskCheckpoint, error) {
	if _, err := r.Get(ctx, conversationID, taskID); err != nil {
		return nil, err
	}
	return getTaskCheckpoint(ctx, r.db, taskID, checkpointID)
}

// ResumeFacts reads facts for the exact admitted Run. A caller cannot choose another task.
func (r *WorkItemRepo) ResumeFacts(ctx context.Context, conversationID, runID string) (*TaskResumeFacts, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	run, err := getRunIn(ctx, tx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	if run.Status != RunRunning || run.ConversationTaskID == "" {
		return nil, ErrNotFound
	}
	task, err := activeTaskForRun(ctx, tx, runID)
	if err != nil {
		return nil, err
	}
	view, err := loadTaskView(ctx, tx, task)
	if err != nil {
		return nil, err
	}
	checkpoint, err := getTaskCheckpoint(ctx, tx, task.ID, run.CheckpointID)
	if err != nil {
		return nil, err
	}
	var reconciliation *TaskWorkspaceReconciliation
	if checkpoint != nil {
		reconciliation, err = getWorkspaceReconciliationIn(ctx, tx, task.ID, checkpoint.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if errors.Is(err, ErrNotFound) {
			reconciliation = nil
		}
	}
	completion, err := getTaskCompletion(ctx, tx, task.ID, runID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	var checklistCreated bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_task_items WHERE task_id = ?)`, task.ID).Scan(&checklistCreated); err != nil {
		return nil, err
	}
	return &TaskResumeFacts{Task: task, Checkpoint: checkpoint, Items: view.Items, Operations: view.Operations,
		Attempts: view.Attempts, Resolutions: view.Resolutions, WorkspaceReconciliation: reconciliation, Completion: completion, ChecklistCreated: checklistCreated}, tx.Commit()
}

func getTaskCheckpoint(ctx context.Context, q taskQueryer, taskID, checkpointID string) (*TaskCheckpoint, error) {
	if checkpointID == "" {
		return nil, nil
	}
	var checkpoint TaskCheckpoint
	var operationIDs string
	err := q.QueryRowContext(ctx, `SELECT id,task_id,run_id,sequence,task_revision,step,summary,operation_ids_json,baseline_digest,baseline_json,created_at
		FROM conversation_task_checkpoints WHERE task_id = ? AND id = ?`, taskID, checkpointID).
		Scan(&checkpoint.ID, &checkpoint.TaskID, &checkpoint.RunID, &checkpoint.Sequence, &checkpoint.TaskRevision,
			&checkpoint.Step, &checkpoint.Summary, &operationIDs, &checkpoint.BaselineDigest, &checkpoint.BaselineJSON, &checkpoint.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(operationIDs), &checkpoint.OperationIDs); err != nil {
		return nil, err
	}
	return &checkpoint, nil
}

func writeTaskCheckpoint(ctx context.Context, tx *sql.Tx, task *ConversationTask, runID string, input TaskCheckpointInput, now time.Time) (*TaskCheckpoint, error) {
	inheritedBaseline := false
	if input.BaselineDigest == "" && task.CheckpointID != "" {
		previous, err := getTaskCheckpoint(ctx, tx, task.ID, task.CheckpointID)
		if err != nil {
			return nil, err
		}
		if previous.BaselineDigest != "" {
			input.BaselineDigest, input.BaselineJSON = previous.BaselineDigest, previous.BaselineJSON
			input.OperationIDs = previous.OperationIDs
			inheritedBaseline = true
		}
	}
	if err := ValidateTaskCheckpointInput(input); err != nil {
		return nil, err
	}
	receipts := make([]string, 0, len(input.OperationIDs))
	seen := make(map[string]bool, len(input.OperationIDs))
	for _, operationID := range input.OperationIDs {
		if seen[operationID] {
			continue
		}
		seen[operationID] = true
		var status TaskOperationStatus
		if err := tx.QueryRowContext(ctx, `SELECT status FROM conversation_task_operations WHERE id = ? AND task_id = ?`, operationID, task.ID).Scan(&status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, err
		}
		if !inheritedBaseline && (status == TaskOperationPending || status == TaskOperationUnknown || status == TaskOperationRetryAuthorized) {
			return nil, ErrTaskNeedsReview
		}
		receipts = append(receipts, operationID)
	}
	data, err := json.Marshal(receipts)
	if err != nil {
		return nil, fmt.Errorf("%w: operation IDs", ErrTaskCheckpointValidation)
	}
	checkpoint := &TaskCheckpoint{ID: uuid.NewString(), TaskID: task.ID, RunID: runID, Step: input.Step, Summary: input.Summary,
		OperationIDs: receipts, BaselineDigest: input.BaselineDigest, BaselineJSON: input.BaselineJSON, TaskRevision: task.Revision, CreatedAt: now}
	if err := tx.QueryRowContext(ctx, `INSERT INTO conversation_task_checkpoints
		(id,task_id,run_id,sequence,task_revision,step,summary,operation_ids_json,baseline_digest,baseline_json,created_at)
		VALUES (?,?,?,(SELECT COALESCE(MAX(sequence),0)+1 FROM conversation_task_checkpoints WHERE task_id = ?),?,?,?,?,?,?,?)
		RETURNING sequence`, checkpoint.ID, task.ID, runID, task.ID, checkpoint.TaskRevision,
		checkpoint.Step, checkpoint.Summary, string(data), checkpoint.BaselineDigest, checkpoint.BaselineJSON, now).Scan(&checkpoint.Sequence); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET checkpoint_id = ? WHERE id = ?`, checkpoint.ID, task.ID); err != nil {
		return nil, err
	}
	task.CheckpointID = checkpoint.ID
	return checkpoint, nil
}

func validTaskEvidence(value string, limit int) bool {
	return utf8.ValidString(value) && utf8.RuneCountInString(value) <= limit
}
