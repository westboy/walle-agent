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

const conversationTitleLimit = 30

// ConversationTitle 取首个非空行，按 Unicode 字符截断，与命令行入口共用。
func ConversationTitle(prompt string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(prompt), "\n")
	first = strings.TrimSpace(first)
	n := 0
	for i := range first {
		if n == conversationTitleLimit {
			return first[:i] + "…"
		}
		n++
	}
	return first
}

const placeholderTitle = `c.title IN ('', '新会话', '新对话')`

// 只为占位标题读取首条请求。目标先于自动生成的轮次指令入库，直接使用其原始目标。
// 不回写历史，避免改变会话排序或与用户重命名竞争。
const conversationSelect = `SELECT id, title, model_id, system_prompt, COALESCE(project_id, ''), workspace_path, workspace_mode,
	preset_id, created_at, updated_at, pinned, archived, compare_group_id,
	CASE WHEN ` + placeholderTitle + ` THEN (
		SELECT substr(ltrim(prompt, char(9,10,13,32,12288)), 1, ?) FROM (
			SELECT * FROM (
				SELECT objective AS prompt, created_at FROM goals WHERE conversation_id = c.id
				ORDER BY created_at, rowid LIMIT 1
			)
			UNION ALL
			SELECT * FROM (
				SELECT COALESCE(NULLIF(p.content,''), (
					SELECT CASE WHEN COUNT(*) = 0 THEN NULL
						WHEN MIN(width) > 0 THEN '图片 · ' || COUNT(*) || ' 张'
						WHEN COUNT(*) = 1 THEN MIN(name) ELSE '附件 · ' || COUNT(*) || ' 个' END
					FROM chat_attachments WHERE message_id=m.id
				)), m.created_at FROM messages m
				JOIN message_parts p ON p.message_id = m.id
				WHERE m.conversation_id = c.id AND m.role = 'user' AND p.type = 'text'
				ORDER BY m.created_at, m.rowid, p.seq LIMIT 1
			)
		) ORDER BY created_at LIMIT 1
	) END
	FROM conversations c`

func scanConversation(row interface{ Scan(...any) error }) (*Conversation, error) {
	var c Conversation
	var prompt sql.NullString
	if err := row.Scan(&c.ID, &c.Title, &c.ModelID, &c.SystemPrompt, &c.ProjectID, &c.WorkspacePath,
		&c.WorkspaceMode, &c.PresetID, &c.CreatedAt, &c.UpdatedAt, &c.Pinned, &c.Archived, &c.CompareGroupID, &prompt); err != nil {
		return nil, err
	}
	if title := ConversationTitle(prompt.String); title != "" {
		c.Title = title
	}
	return &c, nil
}

// List 返回未归档会话：置顶优先，其余按更新时间倒序。
func (r *ConversationRepo) List(ctx context.Context) ([]Conversation, error) {
	rows, err := r.db.QueryContext(ctx, conversationSelect+` WHERE archived = 0 ORDER BY pinned DESC, updated_at DESC`, conversationTitleLimit+1)
	if err != nil {
		return nil, fmt.Errorf("query conversations: %w", err)
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		c, err := scanConversation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// Get 按 ID 查会话；不存在返回 ErrNotFound。
func (r *ConversationRepo) Get(ctx context.Context, id string) (*Conversation, error) {
	c, err := scanConversation(r.db.QueryRowContext(ctx, conversationSelect+` WHERE id = ?`, conversationTitleLimit+1, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// SettingAITitle 控制新对话是否允许额外的首轮标题摘要请求。
const SettingAITitle = "chat.aiTitle"

const titleSummaryEnabled = placeholderTitle + ` AND c.archived = 0 AND EXISTS (
	SELECT 1 FROM settings WHERE key = ? AND value = 'true')`

// TitleSummaryInput 只为首个普通对话请求读取少量用户文字。没有文字时仍可概括公开回复。
func (r *ConversationRepo) TitleSummaryInput(ctx context.Context, id, runID string) (string, bool, error) {
	var text string
	err := r.db.QueryRowContext(ctx, `SELECT COALESCE((
		SELECT substr(content, 1, 512) FROM message_parts
		WHERE message_id = r.user_message_id AND type = 'text' ORDER BY seq LIMIT 1
	), '') FROM conversations c JOIN runs r ON r.conversation_id = c.id
	WHERE c.id = ? AND r.id = ? AND r.source = ? AND r.status = ?
	AND `+titleSummaryEnabled+` AND r.user_message_id = (
		SELECT id FROM messages WHERE conversation_id = c.id AND role = 'user'
		ORDER BY created_at, rowid LIMIT 1
	)`, id, runID, RunSourceChat, RunDone, SettingAITitle).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return text, err == nil, err
}

// SaveSummaryTitle 写入前再次核对用户选择和占位标题，不把后台摘要算作对话活动。
func (r *ConversationRepo) SaveSummaryTitle(ctx context.Context, id, title string) (bool, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE conversations AS c SET title = ? WHERE c.id = ? AND `+titleSummaryEnabled, title, id, SettingAITitle)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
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
