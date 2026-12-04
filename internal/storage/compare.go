package storage

import (
	"context"
	"database/sql"
	"errors"
)

type statementExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// ErrComparisonAlreadyAdopted 表示同组已有另一个影子答案接力完成。
var ErrComparisonAlreadyAdopted = errors.New("comparison already adopted")

// CreateComparison 将主会话提示词和所有影子会话一起提交，避免出现缺少槽位的对比。
func (r *ConversationRepo) CreateComparison(ctx context.Context, user *Message, prompt string, shadows []Conversation) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := insertMessage(ctx, tx, user); err != nil {
		return err
	}
	if err := insertMessagePart(ctx, tx, &MessagePart{MessageID: user.ID, Seq: 1, Type: PartText, Content: prompt}); err != nil {
		return err
	}
	for i := range shadows {
		shadows[i].CompareGroupID = user.ID
		if err := insertConversation(ctx, tx, &shadows[i]); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversations SET updated_at = CURRENT_TIMESTAMP WHERE id = ?`, user.ConversationID); err != nil {
		return err
	}
	return tx.Commit()
}

// AdoptComparisonAnswer 原子接力答案并切换主模型；重复提交同一影子 Run 返回已存在的消息。
func (r *ConversationRepo) AdoptComparisonAnswer(ctx context.Context, assistant *Message, answer, modelRef string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var existingRunID string
	err = tx.QueryRowContext(ctx, `SELECT id, run_id FROM messages WHERE conversation_id = ? AND parent_id = ? AND role = ?`,
		assistant.ConversationID, assistant.ParentID, RoleAssistant).Scan(&assistant.ID, &existingRunID)
	if err == nil {
		if existingRunID != assistant.RunID {
			return ErrComparisonAlreadyAdopted
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := insertMessage(ctx, tx, assistant); err != nil {
		return err
	}
	if err := insertMessagePart(ctx, tx, &MessagePart{MessageID: assistant.ID, Seq: 1, Type: PartText, Content: answer}); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE conversations SET model_id = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		modelRef, assistant.ConversationID); err != nil {
		return err
	}
	return tx.Commit()
}
