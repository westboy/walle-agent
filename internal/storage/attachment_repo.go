// Package storage 负责聊天附件副本及消息归属的持久化。
package storage

import (
	"context"
	"database/sql"
	"errors"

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
}

// Attachment 是按会话读取的单个文件，不能用作消息列表 DTO。
type Attachment struct {
	AttachmentInfo
	Data []byte
}

// StageAttachment 暂存不可变副本，发送前不创建消息。
func (r *MessageRepo) StageAttachment(ctx context.Context, conversationID string, info AttachmentInfo, data []byte) (AttachmentInfo, error) {
	info.ID = uuid.NewString()
	info.Size = len(data)
	_, err := r.db.ExecContext(ctx, `INSERT INTO chat_attachments(id,conversation_id,name,media_type,byte_size,width,height,data) VALUES(?,?,?,?,?,?,?,?)`, info.ID, conversationID, info.Name, info.MediaType, info.Size, info.Width, info.Height, data)
	return info, err
}

// DiscardAttachment 只能移除当前会话的未发送附件，迟到的移除不会破坏历史。
func (r *MessageRepo) DiscardAttachment(ctx context.Context, conversationID, id string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM chat_attachments WHERE id=? AND conversation_id=? AND message_id IS NULL`, id, conversationID)
	return err
}

// Attachment 按实际会话和附件 ID 读取副本，供本地预览或本轮发送。
func (r *MessageRepo) Attachment(ctx context.Context, conversationID, id string) (*Attachment, error) {
	var a Attachment
	err := r.db.QueryRowContext(ctx, `SELECT id,name,media_type,byte_size,width,height,data FROM chat_attachments WHERE conversation_id=? AND id=?`, conversationID, id).Scan(&a.ID, &a.Name, &a.MediaType, &a.Size, &a.Width, &a.Height, &a.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func claimAttachments(ctx context.Context, tx *sql.Tx, msg *Message, ids []string) error {
	for pos, id := range ids {
		result, err := tx.ExecContext(ctx, `UPDATE chat_attachments SET message_id=?,ordinal=? WHERE id=? AND conversation_id=? AND message_id IS NULL`, msg.ID, pos, id, msg.ConversationID)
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
	}
	return nil
}

func loadAttachmentInfo(ctx context.Context, tx *sql.Tx, id string, items []MessageWithParts, positions map[string]int) error {
	rows, err := tx.QueryContext(ctx, `SELECT message_id,id,name,media_type,byte_size,width,height FROM chat_attachments
 WHERE conversation_id=? AND message_id IS NOT NULL ORDER BY message_id,ordinal`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var msg string
		var a AttachmentInfo
		if err := rows.Scan(&msg, &a.ID, &a.Name, &a.MediaType, &a.Size, &a.Width, &a.Height); err != nil {
			return err
		}
		if index, ok := positions[msg]; ok {
			items[index].HasAttachments = true
			items[index].Attachments = append(items[index].Attachments, a)
		}
	}
	return rows.Err()
}
