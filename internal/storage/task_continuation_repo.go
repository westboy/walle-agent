package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrTaskNeedsReview indicates that a task is preserved but no new Run may start.
var ErrTaskNeedsReview = errors.New("此任务有操作结果无法确认，请先确认后再继续")

func (input TaskContinuationInput) valid() bool {
	return (input.TaskID != "") != (input.LegacyRunID != "") && strings.TrimSpace(input.RequestID) != "" && len(input.RequestID) <= 128 &&
		(input.TaskID != "" && input.ExpectedRevision > 0 || input.LegacyRunID != "" && input.ExpectedRevision == 0) &&
		(input.Action == "" || input.Action == TaskContinuationActionContinue || input.Action == TaskContinuationActionSupplement)
}

func taskRequestDigest(input TaskContinuationInput, content string) string {
	parts := []string{input.TaskID, input.LegacyRunID}
	if input.Action != "" {
		parts = append(parts, input.Action)
	}
	parts = append(parts, content)
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// FindTaskContinuation replays the prepared identities without starting another attempt.
func (r *RunRepo) FindTaskContinuation(ctx context.Context, conversationID string, input TaskContinuationInput, content ...string) (*PreparedRunRecord, error) {
	return findTaskContinuation(ctx, r.db, conversationID, input, content)
}

func findTaskContinuation(ctx context.Context, q taskQueryer, conversationID string, input TaskContinuationInput, content []string) (*PreparedRunRecord, error) {
	if !input.valid() {
		return nil, ErrTaskConflict
	}
	var taskID, source, sourceID, runID, digest string
	err := q.QueryRowContext(ctx, `SELECT a.task_id, t.source, t.source_id, a.run_id, a.request_digest
		FROM conversation_task_resume_requests a JOIN conversation_tasks t ON t.id = a.task_id
		WHERE a.conversation_id = ? AND a.request_id = ?`, conversationID, input.RequestID).Scan(&taskID, &source, &sourceID, &runID, &digest)
	if errors.Is(err, sql.ErrNoRows) && input.LegacyRunID != "" {
		// A second explicit adoption of the same historical source reads the originally prepared attempt.
		err = q.QueryRowContext(ctx, `SELECT t.id, t.source, t.source_id, a.run_id, a.request_digest
		 FROM conversation_tasks t JOIN conversation_task_resume_requests a ON t.id = a.task_id
		 JOIN runs r ON r.id = a.run_id AND r.continuation_of_run_id = t.source_id
		 WHERE t.conversation_id = ? AND t.source = 'legacy' AND t.source_id = ? ORDER BY r.created_at, r.id LIMIT 1`,
			conversationID, input.LegacyRunID).Scan(&taskID, &source, &sourceID, &runID, &digest)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if input.TaskID != "" && input.TaskID != taskID || input.LegacyRunID != "" && (source != ConversationTaskSourceLegacy || sourceID != input.LegacyRunID) ||
		len(content) > 0 && digest != taskRequestDigest(input, content[0]) {
		return nil, ErrTaskConflict
	}
	run, err := getRunIn(ctx, q, conversationID, runID)
	if err != nil {
		return nil, err
	}
	user, err := taskRunMessage(ctx, q, conversationID, run.UserMessageID)
	if err != nil {
		return nil, err
	}
	assistant, err := taskRunMessage(ctx, q, conversationID, run.AssistantMessageID)
	if err != nil {
		return nil, err
	}
	return &PreparedRunRecord{Run: run, UserMessage: user, AssistantMessage: assistant, Replayed: true, ProgressVersion: run.ProgressVersion}, nil
}

func taskRunMessage(ctx context.Context, q taskQueryer, conversationID, messageID string) (*Message, error) {
	var message Message
	var parentID sql.NullString
	err := q.QueryRowContext(ctx, `SELECT id,conversation_id,role,status,parent_id,COALESCE(run_id,''),created_at FROM messages
		WHERE id = ? AND conversation_id = ?`, messageID, conversationID).Scan(&message.ID, &message.ConversationID,
		&message.Role, &message.Status, &parentID, &message.RunID, &message.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if parentID.Valid {
		message.ParentID = &parentID.String
	}
	return &message, err
}

func prepareTaskContinuation(ctx context.Context, tx *sql.Tx, run *Run, input *TaskContinuationInput, now time.Time, policy TaskPolicy) (*ConversationTask, error) {
	if input == nil || !input.valid() || run.Source != RunSourceChat || run.ParentRunID != "" || run.Status != RunRunning ||
		run.WorkspacePath != "" && run.WorkspaceIdentity == "" {
		return nil, ErrTaskConflict
	}
	var task *ConversationTask
	var err error
	if input.LegacyRunID != "" {
		task, err = queryTask(ctx, tx, `t.conversation_id = ? AND t.source = 'legacy' AND t.source_id = ?`, run.ConversationID, input.LegacyRunID)
		if errors.Is(err, ErrNotFound) {
			task, err = adoptLegacyTask(ctx, tx, run, input.LegacyRunID, now)
		} else if err == nil {
			if task.State == ConversationTaskNeedsReview {
				return task, ErrTaskNeedsReview
			}
			return nil, ErrTaskConflict
		}
	} else {
		task, err = queryTask(ctx, tx, `t.conversation_id = ? AND t.id = ?`, run.ConversationID, input.TaskID)
	}
	if err != nil {
		return nil, err
	}
	if task.Source == ConversationTaskSourceChat || task.Source == ConversationTaskSourceLegacy {
		if policy.Review != nil {
			facts, err := loadTaskSettlementFacts(ctx, tx, task, TaskSettlementRequest{})
			if err != nil {
				return nil, err
			}
			review := policy.Review(TaskOperationReviewFacts{
				TaskSource: task.Source, Operations: facts.Operations, Attempts: facts.Attempts, Resolutions: facts.Resolutions,
			})
			if review.CircuitBreaker != "" {
				if input.Action != TaskContinuationActionSupplement || !review.AllowSupplement {
					return task, ErrTaskNeedsReview
				}
			} else if review.DispatchBlocked {
				return task, ErrTaskNeedsReview
			}
		}
	}
	if task.State == ConversationTaskNeedsReview {
		blocked, err := taskReviewBlocksResume(ctx, tx, task)
		if err != nil {
			return nil, err
		}
		if blocked {
			return task, ErrTaskNeedsReview
		}
	} else if conflict, err := taskHasWriteConflict(ctx, tx, task.ID); err != nil {
		return nil, err
	} else if conflict {
		return task, ErrTaskNeedsReview
	}
	if task.Source != ConversationTaskSourceChat && task.Source != ConversationTaskSourceLegacy ||
		task.State != ConversationTaskReady && task.State != ConversationTaskNeedsReview ||
		input.TaskID != "" && task.Revision != input.ExpectedRevision {
		return nil, ErrTaskConflict
	}
	if err := claimConversationTask(ctx, tx, task, run, now); err != nil {
		return nil, err
	}
	run.ConversationTaskID = task.ID
	return task, nil
}

func recordTaskContinuation(ctx context.Context, tx *sql.Tx, run *Run, input TaskContinuationInput, content string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_resume_requests
		(conversation_id,request_id,request_digest,task_id,run_id) VALUES (?,?,?,?,?)`, run.ConversationID,
		input.RequestID, taskRequestDigest(input, content), run.ConversationTaskID, run.ID)
	return err
}

// CanAdoptLegacyRun checks an original request using durable source links. A title or adjacent timestamp is insufficient.
func (r *ConversationTaskRepo) CanAdoptLegacyRun(ctx context.Context, conversationID, runID string) (bool, error) {
	_, _, _, err := legacyTaskOrigin(ctx, r.db, conversationID, runID)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrTaskNotApplicable) {
		return false, nil
	}
	return err == nil, err
}

func legacyTaskOrigin(ctx context.Context, q taskQueryer, conversationID, runID string) (*Run, string, string, error) {
	old, err := getRunIn(ctx, q, conversationID, runID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, "", "", err
	}
	if old == nil {
		var hasDifferentOwner bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM runs WHERE id = ?)`, runID).Scan(&hasDifferentOwner); err != nil {
			return nil, "", "", err
		}
		if hasDifferentOwner {
			return nil, "", "", ErrNotFound
		}
	}
	if old != nil && (old.Source != RunSourceChat || old.ParentRunID != "" || old.ConversationTaskID != "" ||
		old.Status == RunPending || old.Status == RunRunning) {
		return nil, "", "", ErrTaskNotApplicable
	}
	var assistantID, userID string
	if err := q.QueryRowContext(ctx, `SELECT MIN(id), COALESCE(MIN(parent_id),'') FROM messages
		WHERE run_id = ? AND conversation_id = ? AND role = 'assistant' AND status <> 'streaming' HAVING COUNT(*) = 1`,
		runID, conversationID).Scan(&assistantID, &userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", "", ErrNotFound
		}
		return nil, "", "", err
	}
	if old != nil && old.AssistantMessageID != "" && old.AssistantMessageID != assistantID {
		return nil, "", "", ErrTaskNotApplicable
	}
	if old != nil && old.UserMessageID != "" {
		userID = old.UserMessageID
	} else if old != nil && userID == "" {
		// Previous Run.Prepare paired both initial messages at the Run's exact creation timestamp.
		// Require a unique match and the same durable Run creation timestamp, not nearest-message inference.
		err = q.QueryRowContext(ctx, `SELECT MIN(m.id) FROM messages m JOIN messages a ON a.id = ?
			JOIN runs r ON r.id = ? AND r.created_at = a.created_at WHERE m.conversation_id = a.conversation_id
			AND m.role = 'user' AND m.created_at = a.created_at HAVING COUNT(*) = 1`, assistantID, runID).Scan(&userID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, "", "", err
		}
	}
	if userID == "" {
		return nil, "", "", ErrTaskNotApplicable
	}
	request, err := readTaskMessageText(ctx, q, conversationID, userID)
	return old, userID, request, err
}

func adoptLegacyTask(ctx context.Context, tx *sql.Tx, next *Run, legacyID string, now time.Time) (*ConversationTask, error) {
	old, userID, request, err := legacyTaskOrigin(ctx, tx, next.ConversationID, legacyID)
	if err != nil {
		return nil, err
	}
	if old != nil && (old.ProjectID != next.ProjectID || old.WorkspacePath != next.WorkspacePath || old.WorkspaceMode != next.WorkspaceMode ||
		old.WorkspaceIdentity != "" && old.WorkspaceIdentity != next.WorkspaceIdentity) {
		return nil, ErrTaskConflict
	}
	legacyRun := *next
	legacyRun.ID = legacyID
	task, err := createConversationTask(ctx, tx, &legacyRun, ConversationTaskSourceLegacy, legacyID, userID, request, ConversationTaskReady, "", now)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+workItemColumns+` FROM work_items WHERE conversation_id = ? AND run_id = ? ORDER BY created_at, id`, next.ConversationID, legacyID)
	if err != nil {
		return nil, err
	}
	var items []WorkItem
	for rows.Next() {
		item, err := scanWorkItem(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		items = append(items, *item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range items {
		item := &items[i]
		item.LegacyItemID, item.ID, item.TaskID = item.ID, uuid.NewString(), task.ID
		item.CreatedByRunID, item.UpdatedByRunID, item.Revision = legacyID, legacyID, task.Revision
		item.NeedsReview = item.Status == WorkItemInProgress
		if err := insertTaskItem(ctx, tx, item); err != nil {
			return nil, err
		}
		if item.NeedsReview {
			if _, err := tx.ExecContext(ctx, `INSERT INTO conversation_task_operations
				(id,task_id,run_id,operation_key,tool_name,tool_identity,scope,work_item_id,status,review_required,created_at,updated_at)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, uuid.NewString(), task.ID, legacyID, "legacy:"+item.LegacyItemID,
				"旧执行", "legacy", "旧执行的已开始步骤缺少确定结果", item.ID, TaskOperationUnknown, true, now, now); err != nil {
				return nil, err
			}
			task.State = ConversationTaskNeedsReview
		}
	}
	if task.State == ConversationTaskNeedsReview {
		task.StopReason = RunStopUnknownEffect
		if _, err := tx.ExecContext(ctx, `UPDATE conversation_tasks SET state = ?, stop_reason = ? WHERE id = ?`, task.State, task.StopReason, task.ID); err != nil {
			return nil, err
		}
	}
	if task.WorkspacePath != "" && old != nil && old.WorkspaceIdentity != "" {
		// 只记录已经核实的来源，实际目录基线由本次续作在模型调用前采集。
		if _, err := writeTaskCheckpoint(ctx, tx, task, legacyID, TaskCheckpointInput{
			Step: "legacy_adopted", Summary: "已核对旧执行归属，等待建立当前工作区基线",
		}, now); err != nil {
			return nil, err
		}
	}
	return task, nil
}
