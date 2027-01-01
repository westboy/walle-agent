// Package storage 负责聊天附件副本、对象元数据及消息归属的持久化。
package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"

	"github.com/google/uuid"
)

// AttachmentInfo 是列表和草稿共享的轻量描述，不包含本机路径或文件内容。
type AttachmentInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int    `json:"size"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Delivery  string `json:"delivery"`
}

// 附件交付方式：内容直接内联进模型上下文，或原件交付到工作区由工具读取。
const (
	AttachmentDeliveryInline    = "inline"
	AttachmentDeliveryWorkspace = "workspace"
)

// Attachment 是按会话读取的单个文件，不能用作消息列表 DTO。
type Attachment struct {
	AttachmentInfo
	MessageID    string
	EndpointHash string
	Data         []byte
}

// Run 附件引用来源：新附件、用户显式引用历史附件、同端点自动继承。
const (
	AttachmentRefNew       = "new"
	AttachmentRefExplicit  = "explicit"
	AttachmentRefInherited = "inherited"
)

// RunAttachmentRefInput 是准备事务的附件引用输入，顺序即本轮发送顺序。
type RunAttachmentRefInput struct {
	AttachmentID string `json:"attachmentId"`
	Source       string `json:"source"`
	Ordinal      int    `json:"ordinal"`
	EndpointHash string `json:"endpointHash"`
}

// RunAttachmentRef 是每次 Run 实际发送附件的可审计记录。
type RunAttachmentRef struct {
	RunID          string
	ConversationID string
	AttachmentID   string
	Source         string
	Ordinal        int
	EndpointHash   string
}

// AttachmentCandidate 是最近用户回合的直接附件，供同端点自动继承规划。
type AttachmentCandidate struct {
	AttachmentInfo
	MessageID    string
	EndpointHash string
}

func defaultAttachmentRoot(dataDir string) string {
	return filepath.Join(dataDir, "attachments")
}

// StageAttachment 暂存不可变副本，发送前不创建消息。
func (r *MessageRepo) StageAttachment(ctx context.Context, conversationID string, info AttachmentInfo, data []byte) (AttachmentInfo, error) {
	r.attachmentWriteMu.Lock()
	defer r.attachmentWriteMu.Unlock()
	if len(data) == 0 {
		return info, errors.New("附件内容为空")
	}
	info.ID = uuid.NewString()
	info.Size = len(data)
	if info.Delivery == "" {
		info.Delivery = AttachmentDeliveryInline
	}
	if info.Delivery != AttachmentDeliveryInline && info.Delivery != AttachmentDeliveryWorkspace {
		return info, errors.New("附件交付方式无效")
	}
	store, root := r.attachmentStorage()
	if store == nil || root == "" {
		return info, errors.New("附件存储未初始化")
	}
	object, err := store.Put(ctx, AttachmentProviderLocal, root, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return info, fmt.Errorf("保存附件副本: %w", err)
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO chat_attachments(
		id,conversation_id,name,media_type,byte_size,width,height,data,
		storage_provider,storage_root,storage_key,sha256,delivery
	) VALUES(?,?,?,?,?,?,?,NULL,?,?,?,?,?)`, info.ID, conversationID, info.Name, info.MediaType, info.Size, info.Width, info.Height,
		AttachmentProviderLocal, root, object.Key, object.SHA256, info.Delivery)
	if err != nil {
		cleanupErr := r.deleteObjectIfUnreferenced(ctx, store, AttachmentProviderLocal, root, object.Key)
		return info, errors.Join(fmt.Errorf("登记附件元数据: %w", err), cleanupErr)
	}
	return info, nil
}

// DiscardAttachment 只能移除当前会话未发送且未被队列持有的草稿附件（§5.12）。
func (r *MessageRepo) DiscardAttachment(ctx context.Context, conversationID, id string) error {
	r.attachmentWriteMu.Lock()
	defer r.attachmentWriteMu.Unlock()
	var provider, root, key string
	err := r.db.QueryRowContext(ctx, `SELECT storage_provider,storage_root,storage_key FROM chat_attachments
		WHERE id=? AND conversation_id=? AND message_id IS NULL AND queue_item_id IS NULL`, id, conversationID).Scan(&provider, &root, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	result, err := r.db.ExecContext(ctx, `DELETE FROM chat_attachments WHERE id=? AND conversation_id=? AND message_id IS NULL AND queue_item_id IS NULL`, id, conversationID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return nil
	}
	if provider != AttachmentProviderLocal || key == "" {
		return nil
	}
	store, _ := r.attachmentStorage()
	if store == nil {
		store = NewLocalAttachmentStore()
	}
	return r.deleteObjectIfUnreferenced(ctx, store, provider, root, key)
}

// Attachment 按实际会话和附件 ID 读取副本，供本地预览或本轮发送。
func (r *MessageRepo) Attachment(ctx context.Context, conversationID, id string) (*Attachment, error) {
	var a Attachment
	var data []byte
	var provider, root, key, expectedHash string
	err := r.db.QueryRowContext(ctx, `SELECT id,name,media_type,byte_size,width,height,data,
		storage_provider,storage_root,storage_key,sha256,COALESCE(message_id,''),COALESCE(endpoint_hash,''),delivery
		FROM chat_attachments WHERE conversation_id=? AND id=?`, conversationID, id).
		Scan(&a.ID, &a.Name, &a.MediaType, &a.Size, &a.Width, &a.Height, &data, &provider, &root, &key, &expectedHash, &a.MessageID, &a.EndpointHash, &a.Delivery)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if provider == AttachmentProviderSQLite || key == "" {
		if data == nil {
			return nil, fmt.Errorf("%w: 旧附件缺少内容", ErrAttachmentObjectCorrupt)
		}
		if len(data) != a.Size {
			return nil, fmt.Errorf("%w: 旧附件大小不一致", ErrAttachmentObjectCorrupt)
		}
		a.Data = data
		return &a, nil
	}
	if provider != AttachmentProviderLocal {
		return nil, fmt.Errorf("%w: %s", ErrAttachmentStorageProvider, provider)
	}
	store, _ := r.attachmentStorage()
	if store == nil {
		store = NewLocalAttachmentStore()
	}
	reader, err := store.Open(ctx, provider, root, key)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	content, err := io.ReadAll(io.LimitReader(reader, int64(a.Size)+1))
	if err != nil {
		return nil, fmt.Errorf("读取附件对象: %w", err)
	}
	if len(content) != a.Size {
		return nil, fmt.Errorf("%w: 附件大小不一致", ErrAttachmentObjectCorrupt)
	}
	hash := sha256.Sum256(content)
	actualHash := hex.EncodeToString(hash[:])
	if expectedHash != "" && actualHash != expectedHash {
		return nil, fmt.Errorf("%w: 附件哈希不一致", ErrAttachmentObjectCorrupt)
	}
	a.Data = content
	return &a, nil
}

// RecentAttachmentCandidates 返回最近若干个用户回合的直接附件，最新回合在前。
// 端点哈希为空的历史附件仍可显式引用，但不会进入自动继承候选。
func (r *MessageRepo) RecentAttachmentCandidates(ctx context.Context, conversationID string, userTurns int) ([]AttachmentCandidate, error) {
	if userTurns <= 0 {
		return nil, nil
	}
	query := `WITH recent AS (
		SELECT m.id,m.created_at,m.rowid AS message_rowid
		FROM messages m
		WHERE m.conversation_id=? AND m.role='user' AND m.status<>'error'
		AND ` + visibleConversationMessageSQL + `
		ORDER BY m.created_at DESC,m.rowid DESC
		LIMIT ?
	)
	SELECT a.id,a.name,a.media_type,a.byte_size,a.width,a.height,a.message_id,COALESCE(a.endpoint_hash,''),a.delivery
	FROM recent r JOIN chat_attachments a ON a.message_id=r.id
	ORDER BY r.created_at DESC,r.message_rowid DESC,a.ordinal ASC`
	rows, err := r.db.QueryContext(ctx, query, conversationID, userTurns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AttachmentCandidate
	for rows.Next() {
		var item AttachmentCandidate
		if err := rows.Scan(&item.ID, &item.Name, &item.MediaType, &item.Size, &item.Width, &item.Height, &item.MessageID, &item.EndpointHash, &item.Delivery); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListByConversationWithAttachments 返回可见消息、片段及直接附件，供模型历史重建使用。
func (r *MessageRepo) ListByConversationWithAttachments(ctx context.Context, conversationID string) ([]MessageWithParts, error) {
	items, err := r.ListByConversation(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	positions := make(map[string]int, len(items))
	for index := range items {
		positions[items[index].Message.ID] = index
	}
	rows, err := r.db.QueryContext(ctx, `SELECT message_id,id,name,media_type,byte_size,width,height,delivery FROM chat_attachments
		WHERE conversation_id=? AND message_id IS NOT NULL ORDER BY message_id,ordinal`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var messageID string
		var item AttachmentInfo
		if err := rows.Scan(&messageID, &item.ID, &item.Name, &item.MediaType, &item.Size, &item.Width, &item.Height, &item.Delivery); err != nil {
			return nil, err
		}
		if index, ok := positions[messageID]; ok {
			items[index].HasAttachments = true
			items[index].Attachments = append(items[index].Attachments, item)
		}
	}
	return items, rows.Err()
}

// MigrateAttachmentBlobs 将旧 BLOB 逐行迁移到本地对象存储。
// 文件先提交、元数据后更新；中断后可按同一内容哈希重试。
func (r *MessageRepo) MigrateAttachmentBlobs(ctx context.Context, root string) (int, error) {
	store, _ := r.attachmentStorage()
	if store == nil || root == "" {
		return 0, errors.New("附件存储未初始化")
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM chat_attachments
		WHERE storage_provider=? AND data IS NOT NULL ORDER BY id`, AttachmentProviderSQLite)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	migrated := 0
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return migrated, err
		}
		var data []byte
		if err := r.db.QueryRowContext(ctx, `SELECT data FROM chat_attachments WHERE id=? AND storage_provider=?`, id, AttachmentProviderSQLite).Scan(&data); err != nil {
			return migrated, fmt.Errorf("读取旧附件 %s: %w", id, err)
		}
		object, err := store.Put(ctx, AttachmentProviderLocal, root, bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return migrated, fmt.Errorf("迁移旧附件 %s: %w", id, err)
		}
		tx, err := r.db.BeginTx(ctx, nil)
		if err != nil {
			return migrated, err
		}
		result, err := tx.ExecContext(ctx, `UPDATE chat_attachments
			SET data=NULL,storage_provider=?,storage_root=?,storage_key=?,sha256=?
			WHERE id=? AND storage_provider=? AND data IS NOT NULL`,
			AttachmentProviderLocal, root, object.Key, object.SHA256, id, AttachmentProviderSQLite)
		if err != nil {
			_ = tx.Rollback()
			return migrated, fmt.Errorf("登记旧附件迁移 %s: %w", id, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			_ = tx.Rollback()
			return migrated, err
		}
		if err := tx.Commit(); err != nil {
			return migrated, err
		}
		if affected > 0 {
			migrated++
		}
	}
	return migrated, nil
}

// PruneOrphanAttachmentObjects 清理临时文件和无引用对象，不按时间删除历史附件。
func (r *MessageRepo) PruneOrphanAttachmentObjects(ctx context.Context, currentRoot string) (int, error) {
	store, _ := r.attachmentStorage()
	pruner, ok := store.(interface {
		Prune(context.Context, string, func(string) (bool, error)) (int, error)
	})
	if !ok {
		return 0, nil
	}
	roots := map[string]struct{}{}
	if currentRoot != "" {
		roots[currentRoot] = struct{}{}
	}
	rows, err := r.db.QueryContext(ctx, `SELECT DISTINCT storage_root FROM chat_attachments
		WHERE storage_provider=? AND storage_key<>''`, AttachmentProviderLocal)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var root string
		if err := rows.Scan(&root); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if root != "" {
			roots[root] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	ordered := make([]string, 0, len(roots))
	for root := range roots {
		ordered = append(ordered, root)
	}
	sort.Strings(ordered)
	removed := 0
	for _, root := range ordered {
		count, err := pruner.Prune(ctx, root, func(key string) (bool, error) {
			return r.attachmentObjectReferenced(ctx, AttachmentProviderLocal, root, key)
		})
		removed += count
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

func (r *MessageRepo) attachmentObjectReferenced(ctx context.Context, provider, root, key string) (bool, error) {
	var referenced bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM chat_attachments WHERE storage_provider=? AND storage_root=? AND storage_key=?
	)`, provider, root, key).Scan(&referenced)
	return referenced, err
}

func (r *MessageRepo) deleteObjectIfUnreferenced(ctx context.Context, store AttachmentStore, provider, root, key string) error {
	referenced, err := r.attachmentObjectReferenced(ctx, provider, root, key)
	if err != nil {
		return fmt.Errorf("检查附件引用: %w", err)
	}
	if referenced {
		return nil
	}
	return store.Delete(ctx, provider, root, key)
}

func claimAttachments(ctx context.Context, tx *sql.Tx, msg *Message, runID string, ids []string, refs []RunAttachmentRefInput, endpointHash string, queueItemIDs ...string) error {
	queueItemID := ""
	if len(queueItemIDs) > 0 {
		queueItemID = queueItemIDs[0]
	}
	if len(ids) == 0 && len(refs) == 0 {
		return nil
	}
	if len(ids) == 0 || len(refs) > 0 && len(ids) != len(refs) {
		return errors.New("附件 ID 与引用清单不一致")
	}
	if endpointHash == "" {
		return errors.New("附件发送端点缺失")
	}
	refByID := make(map[string]RunAttachmentRefInput, len(refs))
	for _, ref := range refs {
		if ref.AttachmentID == "" || ref.Source == "" {
			return errors.New("附件引用无效")
		}
		if _, exists := refByID[ref.AttachmentID]; exists {
			return errors.New("附件引用重复")
		}
		refByID[ref.AttachmentID] = ref
	}
	seen := make(map[string]bool, len(ids))
	for pos, id := range ids {
		if id == "" || seen[id] {
			return errors.New("附件 ID 为空或重复")
		}
		seen[id] = true
		ref, hasRef := refByID[id]
		if len(refs) > 0 && !hasRef {
			return errors.New("附件 ID 与引用清单不一致")
		}
		var messageID, originalEndpoint string
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(message_id,''),COALESCE(endpoint_hash,'')
			FROM chat_attachments WHERE id=? AND conversation_id=?`, id, msg.ConversationID).Scan(&messageID, &originalEndpoint); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		source := ref.Source
		if source == "" {
			if messageID == "" {
				source = AttachmentRefNew
			} else {
				source = AttachmentRefExplicit
			}
		}
		switch source {
		case AttachmentRefNew:
			if messageID != "" {
				return ErrNotFound
			}
			ownership := `message_id IS NULL AND (queue_item_id IS NULL OR queue_item_id='')`
			args := []any{msg.ID, pos, endpointHash, id, msg.ConversationID}
			if queueItemID != "" {
				ownership = `message_id IS NULL AND queue_item_id=?`
				args = append(args, queueItemID)
			}
			result, err := tx.ExecContext(ctx, `UPDATE chat_attachments
				SET message_id=?,ordinal=?,endpoint_hash=?,queue_item_id=NULL WHERE id=? AND conversation_id=? AND `+ownership,
				args...)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrNotFound
			}
		case AttachmentRefExplicit:
			if messageID == "" {
				return ErrNotFound
			}
		case AttachmentRefInherited:
			if messageID == "" || originalEndpoint == "" || originalEndpoint != endpointHash {
				return ErrNotFound
			}
			var newerUserTurns int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages source JOIN messages m
				ON m.conversation_id=source.conversation_id
				WHERE source.id=? AND m.id<>? AND m.role='user' AND m.status<>'error'
				AND `+visibleConversationMessageSQL+`
				AND (m.created_at > source.created_at OR (m.created_at = source.created_at AND m.rowid > source.rowid))`,
				messageID, msg.ID).Scan(&newerUserTurns); err != nil {
				return err
			}
			if newerUserTurns >= 2 {
				return ErrNotFound
			}
		default:
			return errors.New("附件引用来源无效")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_attachment_refs
			(run_id,attachment_id,source,ordinal,endpoint_hash) VALUES(?,?,?,?,?)`,
			runID, id, source, pos, endpointHash); err != nil {
			return err
		}
	}
	return nil
}

func loadAttachmentInfo(ctx context.Context, tx *sql.Tx, id string, items []MessageWithParts, positions map[string]int) error {
	rows, err := tx.QueryContext(ctx, `SELECT message_id,id,name,media_type,byte_size,width,height,delivery FROM chat_attachments
	 WHERE conversation_id=? AND message_id IS NOT NULL ORDER BY message_id,ordinal`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var msg string
		var a AttachmentInfo
		if err := rows.Scan(&msg, &a.ID, &a.Name, &a.MediaType, &a.Size, &a.Width, &a.Height, &a.Delivery); err != nil {
			return err
		}
		if index, ok := positions[msg]; ok {
			items[index].HasAttachments = true
			items[index].Attachments = append(items[index].Attachments, a)
		}
	}
	return rows.Err()
}
