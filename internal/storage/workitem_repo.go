package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// WorkItem 是 Run 内的持久化工作项，供 Agent 跟踪本轮多步骤工作。
type WorkItem struct {
	ID             string
	ConversationID string
	RunID          string
	Subject        string
	Description    string
	ActiveForm     string
	Status         string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	TaskID         string
	LegacyItemID   string
	CreatedByRunID string
	UpdatedByRunID string
	Revision       int64
	NeedsReview    bool
}

// 工作项状态。deleted 是 TaskUpdate 的删除动作，不落库为持久状态。
const (
	WorkItemPending    = "pending"
	WorkItemInProgress = "in_progress"
	WorkItemCompleted  = "completed"
)

// WorkItemRepo 工作项数据访问。
type WorkItemRepo struct {
	db         *sql.DB
	taskPolicy TaskPolicy
}

// ConversationTasks 返回与当前工作项仓储共享连接和领域政策的会话任务仓储。
func (r *WorkItemRepo) ConversationTasks() *ConversationTaskRepo {
	return NewConversationTaskRepo(&DB{SQL: r.db}, r.taskPolicy)
}

// WorkItemChanges 中的 nil 字段保留数据库中的当前值。
type WorkItemChanges struct {
	Subject     *string
	Description *string
	ActiveForm  *string
	Status      string
}

// NewWorkItemRepo 创建工作项 repo。
func NewWorkItemRepo(db *DB, policies ...TaskPolicy) *WorkItemRepo {
	return &WorkItemRepo{db: db.SQL, taskPolicy: selectTaskPolicy(policies)}
}

// Create 插入工作项；ID 与时间自动填充。
func (r *WorkItemRepo) Create(ctx context.Context, item *WorkItem) error {
	return insertLegacyWorkItem(ctx, r.db, item)
}

func insertLegacyWorkItem(ctx context.Context, executor statementExecutor, item *WorkItem) error {
	if item.ID == "" {
		item.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	if item.UpdatedAt.IsZero() {
		item.UpdatedAt = now
	}
	if item.Status == "" {
		item.Status = WorkItemPending
	}
	_, err := executor.ExecContext(ctx, `INSERT INTO work_items
		(id, conversation_id, run_id, subject, description, active_form, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.ID, item.ConversationID, item.RunID, item.Subject, item.Description, item.ActiveForm, item.Status, item.CreatedAt, item.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert work item: %w", err)
	}
	return nil
}

// GetInRun 按 Run 与 ID 查工作项，防止跨 Run 访问。
func (r *WorkItemRepo) GetInRun(ctx context.Context, runID, id string) (*WorkItem, error) {
	row := r.db.QueryRowContext(ctx, `SELECT `+workItemColumns+` FROM work_items WHERE run_id = ? AND id = ?`, runID, id)
	return scanWorkItem(row)
}

// ListByRun 返回 Run 的全部工作项，按创建顺序升序。
func (r *WorkItemRepo) ListByRun(ctx context.Context, runID string) ([]WorkItem, error) {
	return r.list(ctx, `SELECT `+workItemColumns+` FROM work_items WHERE run_id = ? ORDER BY created_at ASC, id ASC`, runID)
}

// ListByConversationRun 只返回来源会话中属于指定 Run 的工作项，避免旧数据的 Run 引用串用。
func (r *WorkItemRepo) ListByConversationRun(ctx context.Context, conversationID, runID string) ([]WorkItem, error) {
	run, err := getRunIn(ctx, r.db, conversationID, runID)
	if err == nil && run.ConversationTaskID != "" {
		revision := run.TaskRevision
		if revision == 0 {
			task, err := queryTask(ctx, r.db, `t.id = ? AND t.conversation_id = ?`, run.ConversationTaskID, conversationID)
			if err != nil {
				return nil, err
			}
			revision = task.Revision
		}
		return listTaskItems(ctx, r.db, conversationID, run.ConversationTaskID, revision)
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	return r.list(ctx, `SELECT `+workItemColumns+` FROM work_items
		WHERE run_id = ? AND conversation_id = ? ORDER BY created_at ASC, id ASC`, runID, conversationID)
}

func (r *WorkItemRepo) list(ctx context.Context, query string, args ...any) ([]WorkItem, error) {
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query work items: %w", err)
	}
	defer rows.Close()
	var out []WorkItem
	for rows.Next() {
		item, err := scanWorkItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *item)
	}
	return out, rows.Err()
}

// Update 原子地更新调用方提供的字段，避免并行更新覆盖其他字段。
func (r *WorkItemRepo) Update(ctx context.Context, runID, id string, changes WorkItemChanges) (*WorkItem, error) {
	return updateLegacyWorkItem(ctx, r.db, runID, id, changes)
}

func updateLegacyWorkItem(ctx context.Context, q taskQueryer, runID, id string, changes WorkItemChanges) (*WorkItem, error) {
	row := q.QueryRowContext(ctx, `UPDATE work_items SET
		subject = COALESCE(?, subject), description = COALESCE(?, description),
		active_form = COALESCE(?, active_form), status = COALESCE(NULLIF(?, ''), status), updated_at = ?
		WHERE id = ? AND run_id = ?
		RETURNING `+workItemColumns, changes.Subject, changes.Description, changes.ActiveForm, changes.Status, time.Now().UTC(), id, runID)
	item, err := scanWorkItem(row)
	if err != nil {
		return nil, fmt.Errorf("update work item: %w", err)
	}
	return item, nil
}

// Delete 删除工作项；不存在返回 ErrNotFound。
func (r *WorkItemRepo) Delete(ctx context.Context, runID, id string) error {
	_, err := r.DeleteReturningConversation(ctx, runID, id)
	return err
}

// DeleteReturningConversation 删除 Run 内工作项并返回被删除记录的实际会话归属。
func (r *WorkItemRepo) DeleteReturningConversation(ctx context.Context, runID, id string) (string, error) {
	return deleteLegacyWorkItem(ctx, r.db, runID, id)
}

func deleteLegacyWorkItem(ctx context.Context, q taskQueryer, runID, id string) (string, error) {
	var conversationID string
	err := q.QueryRowContext(ctx, `DELETE FROM work_items WHERE id = ? AND run_id = ? RETURNING conversation_id`, id, runID).Scan(&conversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("delete work item: %w", err)
	}
	return conversationID, nil
}

const workItemColumns = `id, conversation_id, run_id, subject, description, active_form, status, created_at, updated_at`

func scanWorkItem(row interface{ Scan(...any) error }) (*WorkItem, error) {
	var item WorkItem
	if err := row.Scan(&item.ID, &item.ConversationID, &item.RunID, &item.Subject, &item.Description, &item.ActiveForm,
		&item.Status, &item.CreatedAt, &item.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &item, nil
}
