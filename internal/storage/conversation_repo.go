package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound 表示记录不存在。
var ErrNotFound = errors.New("record not found")

// ConversationRepo 会话数据访问。
type ConversationRepo struct{ db *sql.DB }

// NewConversationRepo 创建会话 repo。
func NewConversationRepo(db *DB) *ConversationRepo { return &ConversationRepo{db: db.SQL} }

// Create 插入会话；ID/时间自动填充，PresetID 缺省 standard。
func (r *ConversationRepo) Create(ctx context.Context, c *Conversation) error {
	return insertConversation(ctx, r.db, c)
}

func insertConversation(ctx context.Context, db statementExecutor, c *Conversation) error {
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	if c.PresetID == "" {
		c.PresetID = "standard"
	}
	if c.WorkspaceMode == "" {
		c.WorkspaceMode = WorkspaceUnbound
	}
	_, err := db.ExecContext(ctx, `INSERT INTO conversations
		(id, title, model_id, system_prompt, project_id, workspace_path, workspace_mode, preset_id, created_at, updated_at, pinned, archived, compare_group_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Title, c.ModelID, c.SystemPrompt, nullIfEmpty(c.ProjectID), c.WorkspacePath, c.WorkspaceMode, c.PresetID, c.CreatedAt, c.UpdatedAt, c.Pinned, c.Archived, c.CompareGroupID)
	if err != nil {
		return fmt.Errorf("insert conversation: %w", err)
	}
	return nil
}

func nullIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

// List 返回未归档会话：置顶优先，其余按更新时间倒序。
func (r *ConversationRepo) List(ctx context.Context) ([]Conversation, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, title, model_id, system_prompt, COALESCE(project_id, ''), workspace_path, workspace_mode, preset_id, created_at, updated_at, pinned, archived, compare_group_id
		FROM conversations WHERE archived = 0 ORDER BY pinned DESC, updated_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("query conversations: %w", err)
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		var c Conversation
		if err := rows.Scan(&c.ID, &c.Title, &c.ModelID, &c.SystemPrompt, &c.ProjectID, &c.WorkspacePath, &c.WorkspaceMode, &c.PresetID, &c.CreatedAt, &c.UpdatedAt, &c.Pinned, &c.Archived, &c.CompareGroupID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Get 按 ID 查会话；不存在返回 ErrNotFound。
func (r *ConversationRepo) Get(ctx context.Context, id string) (*Conversation, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, title, model_id, system_prompt, COALESCE(project_id, ''), workspace_path, workspace_mode, preset_id, created_at, updated_at, pinned, archived, compare_group_id
		FROM conversations WHERE id = ?`, id)
	var c Conversation
	if err := row.Scan(&c.ID, &c.Title, &c.ModelID, &c.SystemPrompt, &c.ProjectID, &c.WorkspacePath, &c.WorkspaceMode, &c.PresetID, &c.CreatedAt, &c.UpdatedAt, &c.Pinned, &c.Archived, &c.CompareGroupID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

// Rename 重命名会话并刷新 updated_at。
func (r *ConversationRepo) Rename(ctx context.Context, id, title string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations SET title = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, title, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPinned 设置或取消置顶。
func (r *ConversationRepo) SetPinned(ctx context.Context, id string, pinned bool) error {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations SET pinned = ? WHERE id = ?`, pinned, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetModel 更新会话绑定模型并刷新 updated_at（对比接力切换模型用，M5 T4）。
func (r *ConversationRepo) SetModel(ctx context.Context, id, modelRef string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations SET model_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, modelRef, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPreset 保存会话选择的执行预设；选择预设不改变会话的活动时间。
func (r *ConversationRepo) SetPreset(ctx context.Context, id, presetID string) error {
	result, err := r.db.ExecContext(ctx, `UPDATE conversations SET preset_id = ? WHERE id = ?`, presetID, id)
	if err != nil {
		return fmt.Errorf("update conversation preset: %w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count updated conversation presets: %w", err)
	}
	if changed == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete 级联删除消息与片段（foreign_keys=ON）。
// Delete 删除会话（级联删除消息与片段，依赖 foreign_keys=ON）。
func (r *ConversationRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM conversations WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Touch 刷新会话更新时间。
// Touch 刷新会话更新时间（一次生成结束时调用）。
func (r *ConversationRepo) Touch(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE conversations SET updated_at = CURRENT_TIMESTAMP WHERE id = ?`, id)
	return err
}
