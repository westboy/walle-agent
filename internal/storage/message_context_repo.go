package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ConversationContextEntry 是会话可见历史中的消息预览或工具名称。
type ConversationContextEntry struct {
	ID, Role, Text, MessageID, RunID string
	CreatedAt                        time.Time
}

// ConversationContextPage 包含同一个读快照里的列表与计数。
type ConversationContextPage struct {
	Items                           []ConversationContextEntry
	Total, Users, Assistants, Tools int64
}

// ListConversationContextEntries 分页读取会话消息和已保存的安全工具摘要。
func (r *MessageRepo) ListConversationContextEntries(ctx context.Context, conversationID, role string, offset, limit int) (*ConversationContextPage, error) {
	switch role {
	case "", RoleUser, RoleAssistant, "tool":
	default:
		return nil, errors.New("无效的上下文消息类型")
	}
	if offset < 0 {
		return nil, errors.New("无效的上下文消息偏移量")
	}
	if limit <= 0 {
		limit = 30
	}
	limit = min(limit, 100)

	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversations WHERE id=? AND archived=0)`, conversationID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	page := &ConversationContextPage{Items: make([]ConversationContextEntry, 0, limit)}
	if err := tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM messages m WHERE m.conversation_id=? AND m.role='user' AND `+visibleConversationMessageSQL+`),
		(SELECT COUNT(*) FROM messages m WHERE m.conversation_id=? AND m.role='assistant' AND `+visibleConversationMessageSQL+`),
		(SELECT COUNT(*) FROM message_progress_calls c JOIN message_progress_parts p ON p.id=c.batch_id
		  JOIN message_progress x ON x.message_id=p.message_id JOIN messages m ON m.id=x.message_id
		  WHERE x.conversation_id=? AND `+visibleConversationMessageSQL+`)`,
		conversationID, conversationID, conversationID).Scan(&page.Users, &page.Assistants, &page.Tools); err != nil {
		return nil, err
	}
	switch role {
	case RoleUser:
		page.Total = page.Users
	case RoleAssistant:
		page.Total = page.Assistants
	case "tool":
		page.Total = page.Tools
	default:
		page.Total = page.Users + page.Assistants + page.Tools
	}

	rows, err := tx.QueryContext(ctx, `WITH items AS (
		SELECT m.id, m.role, m.id AS message_id, COALESCE(m.run_id,'') AS run_id,
			m.created_at, m.rowid AS message_order, 0 AS part_order, 0 AS call_order, '' AS tool
		FROM messages m WHERE m.conversation_id=? AND m.role IN ('user','assistant') AND (?='' OR m.role=?)
		AND `+visibleConversationMessageSQL+`
		UNION ALL
		SELECT c.id, 'tool', p.message_id, x.run_id, m.created_at, m.rowid, p.ordinal, c.ordinal, c.tool_name
		FROM message_progress_calls c JOIN message_progress_parts p ON p.id=c.batch_id
		JOIN message_progress x ON x.message_id=p.message_id JOIN messages m ON m.id=x.message_id
		WHERE x.conversation_id=? AND (?='' OR ?='tool') AND `+visibleConversationMessageSQL+`
	), page AS (
		SELECT * FROM items ORDER BY created_at DESC, message_order DESC, part_order DESC, call_order DESC, id
		LIMIT ? OFFSET ?
	)
	SELECT id, role, message_id, run_id, created_at,
		CASE WHEN role='tool' THEN tool ELSE COALESCE((
			SELECT SUBSTR(GROUP_CONCAT(part.content,''),1,300) FROM (
				SELECT SUBSTR(content,1,300) AS content FROM message_parts
				WHERE message_id=page.message_id AND type='text' ORDER BY seq, id LIMIT 8
			) part
		),'') END
	FROM page ORDER BY created_at DESC, message_order DESC, part_order DESC, call_order DESC, id`,
		conversationID, role, role, conversationID, role, role, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var entry ConversationContextEntry
		if err := rows.Scan(&entry.ID, &entry.Role, &entry.MessageID, &entry.RunID, &entry.CreatedAt, &entry.Text); err != nil {
			return nil, err
		}
		page.Items = append(page.Items, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return page, tx.Commit()
}
