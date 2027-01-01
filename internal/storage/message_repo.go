package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
)

// MessageRepo 消息与片段数据访问。
type MessageRepo struct {
	db                *sql.DB
	attachmentMu      sync.RWMutex
	attachmentWriteMu sync.Mutex
	attachmentStore   AttachmentStore
	attachmentRoot    string
}

func NewMessageRepo(db *DB) *MessageRepo {
	root := ""
	if dataDir := db.DataDir(); dataDir != "" {
		root = defaultAttachmentRoot(dataDir)
	}
	return NewMessageRepoWithAttachmentStorage(db, NewLocalAttachmentStore(), root)
}

// NewMessageRepoWithAttachmentStorage 注入附件字节存储；旧附件仍按自身记录定位。
func NewMessageRepoWithAttachmentStorage(db *DB, store AttachmentStore, root string) *MessageRepo {
	if store == nil {
		store = NewLocalAttachmentStore()
	}
	return &MessageRepo{db: db.SQL, attachmentStore: store, attachmentRoot: root}
}

// SetAttachmentStorage 切换新附件的默认存储，不移动或失效历史附件。
func (r *MessageRepo) SetAttachmentStorage(store AttachmentStore, root string) error {
	if store == nil {
		store = NewLocalAttachmentStore()
	}
	if err := store.Check(context.Background(), AttachmentProviderLocal, root); err != nil {
		return err
	}
	r.attachmentMu.Lock()
	r.attachmentStore = store
	r.attachmentRoot = root
	r.attachmentMu.Unlock()
	return nil
}

func (r *MessageRepo) attachmentStorage() (AttachmentStore, string) {
	r.attachmentMu.RLock()
	defer r.attachmentMu.RUnlock()
	return r.attachmentStore, r.attachmentRoot
}

// internalGoalCriteriaRunSQL 识别目标完成标准推导 Run；旧版本复用计划生成来源和专用预设。
const internalGoalCriteriaRunSQL = `(r.source = 'goal_criteria' OR
	(r.source = 'plan_generation' AND r.preset_id = 'goal-criteria' AND COALESCE(r.plan_id, '') = ''))`

// visibleConversationMessageSQL 让内部推导协议退出对话展示、搜索、上下文与模型历史。
const visibleConversationMessageSQL = `NOT EXISTS (
	SELECT 1 FROM runs r
	WHERE r.conversation_id = m.conversation_id
	AND ((m.role = 'assistant' AND r.id = m.run_id) OR (m.role = 'user' AND r.user_message_id = m.id))
	AND ` + internalGoalCriteriaRunSQL + `
)`

// Create 插入消息；ID/时间自动填充。
func (r *MessageRepo) Create(ctx context.Context, m *Message) error {
	return insertMessage(ctx, r.db, m)
}

func insertMessage(ctx context.Context, db statementExecutor, m *Message) error {
	if m.ID == "" {
		m.ID = uuid.NewString()
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	_, err := db.ExecContext(ctx, `INSERT INTO messages
		(id, conversation_id, role, status, parent_id, run_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.ConversationID, m.Role, m.Status, m.ParentID, m.RunID, m.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert message: %w", err)
	}
	return nil
}

// Get 按 ID 查消息；不存在返回 ErrNotFound。
func (r *MessageRepo) Get(ctx context.Context, id string) (*Message, error) {
	return scanMessage(r.db.QueryRowContext(ctx, `SELECT id, conversation_id, role, status, parent_id, run_id, created_at FROM messages WHERE id = ?`, id))
}

// GetAssistantByRun 只在指定会话查找带 Run ID 的助手消息，供旧版历史读取。
func (r *MessageRepo) GetAssistantByRun(ctx context.Context, conversationID, runID string) (*Message, error) {
	return scanMessage(r.db.QueryRowContext(ctx, `SELECT id, conversation_id, role, status, parent_id, run_id, created_at
		FROM messages WHERE conversation_id = ? AND run_id = ? AND role = ? ORDER BY created_at DESC, id DESC LIMIT 1`, conversationID, runID, RoleAssistant))
}

func scanMessage(row *sql.Row) (*Message, error) {
	var m Message
	if err := row.Scan(&m.ID, &m.ConversationID, &m.Role, &m.Status, &m.ParentID, &m.RunID, &m.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &m, nil
}

// UpdateStatus 更新消息状态（streaming → done/error/cancelled）。
func (r *MessageRepo) UpdateStatus(ctx context.Context, id, status string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE messages SET status = ? WHERE id = ?`, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AppendPart 追加消息片段：Seq 取当前最大值 + 1，与读取在同一事务。
func (r *MessageRepo) AppendPart(ctx context.Context, p *MessagePart) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if p.Seq == 0 {
		var maxSeq sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(seq) FROM message_parts WHERE message_id = ?`, p.MessageID).Scan(&maxSeq); err != nil {
			return err
		}
		p.Seq = int(maxSeq.Int64) + 1
	}
	if err := insertMessagePart(ctx, tx, p); err != nil {
		return err
	}
	return tx.Commit()
}

func insertMessagePart(ctx context.Context, db statementExecutor, p *MessagePart) error {
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	_, err := db.ExecContext(ctx, `INSERT INTO message_parts (id, message_id, seq, type, content, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		p.ID, p.MessageID, p.Seq, p.Type, p.Content, p.CreatedAt)
	return err
}

// ListByConversation 返回会话可见消息（按创建时间）及各自有序片段。
func (r *MessageRepo) ListByConversation(ctx context.Context, conversationID string) ([]MessageWithParts, error) {
	return r.listByConversation(ctx, conversationID, false)
}

// ListByConversationWithInternal 返回包含内部目标推导协议的原始消息，仅供该 Run 自身构造输入。
func (r *MessageRepo) ListByConversationWithInternal(ctx context.Context, conversationID string) ([]MessageWithParts, error) {
	return r.listByConversation(ctx, conversationID, true)
}

func (r *MessageRepo) listByConversation(ctx context.Context, conversationID string, includeInternal bool) ([]MessageWithParts, error) {
	query := `SELECT id, conversation_id, role, status, parent_id, run_id, created_at,
		EXISTS (SELECT 1 FROM chat_attachments a WHERE a.message_id = m.id)
		FROM messages m WHERE conversation_id = ?`
	if !includeInternal {
		query += ` AND ` + visibleConversationMessageSQL
	}
	query += ` ORDER BY created_at, rowid`
	rows, err := r.db.QueryContext(ctx, query, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []MessageWithParts
	for rows.Next() {
		var m Message
		var hasAttachments bool
		if err := rows.Scan(&m.ID, &m.ConversationID, &m.Role, &m.Status, &m.ParentID, &m.RunID, &m.CreatedAt, &hasAttachments); err != nil {
			return nil, err
		}
		out = append(out, MessageWithParts{Message: m, HasAttachments: hasAttachments})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 先释放消息查询占用的连接，再取片段，避免并行 Run 耗尽连接池。
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		parts, err := r.ListParts(ctx, out[i].Message.ID)
		if err != nil {
			return nil, err
		}
		out[i].Parts = parts
	}
	return out, nil
}

// ListParts 查询单条消息的有序片段，避免从会话最新消息误取其他 Run 的输出。
func (r *MessageRepo) ListParts(ctx context.Context, messageID string) ([]MessagePart, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, message_id, seq, type, content, created_at
		FROM message_parts WHERE message_id = ? AND type <> ? ORDER BY seq ASC`, messageID, PartThinkingFallback)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var parts []MessagePart
	for rows.Next() {
		var p MessagePart
		if err := rows.Scan(&p.ID, &p.MessageID, &p.Seq, &p.Type, &p.Content, &p.CreatedAt); err != nil {
			return nil, err
		}
		parts = append(parts, p)
	}
	return parts, rows.Err()
}

// MessageWithParts 是消息 + 片段的聚合视图。
type MessageWithParts struct {
	AutoContinuation          bool
	HasAttachments            bool
	Attachments               []AttachmentInfo
	PlanGenerationID          string
	PlanImplementationVersion int
	GoalID                    string
	GoalTurn                  int
	GoalSystemTurn            bool
	GoalObjective             string
	FailureCode               string
	Message                   Message
	Parts                     []MessagePart
	Progress                  *MessageProgress
}

// HasRunReference 判断会话是否保存了某个 Run 的明确消息来源关联。
func (r *MessageRepo) HasRunReference(ctx context.Context, conversationID, runID string) (bool, error) {
	if conversationID == "" || runID == "" {
		return false, nil
	}
	var exists bool
	if err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE conversation_id = ? AND run_id = ?)`, conversationID, runID).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

// RunReferences 批量返回会话明确引用的旧 Run，兼容没有 runs 行的历史消息。
func (r *MessageRepo) RunReferences(ctx context.Context, conversationID string, runIDs []string) ([]string, error) {
	if conversationID == "" || len(runIDs) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(runIDs)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT run_id FROM messages
		WHERE conversation_id = ? AND run_id IN (SELECT value FROM json_each(?)) ORDER BY run_id ASC`, conversationID, string(encoded))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// MarkStreamingInterrupted 把遗留的 streaming 消息标记为 error（启动崩溃恢复），返回影响行数。
func (r *MessageRepo) MarkStreamingInterrupted(ctx context.Context) (int64, error) {
	// Ordered messages are finalized with their owning Run so readers cannot observe a half-closed view.
	res, err := r.db.ExecContext(ctx, `UPDATE messages SET status = ? WHERE status = ?
		AND NOT EXISTS (SELECT 1 FROM message_progress p WHERE p.message_id = messages.id)`, StatusError, StatusStreaming)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
