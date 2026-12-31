package storage

import (
	"context"
	"database/sql"
)

// HasStartedBatchRun 判断 runID 是否为本插话批次中已经成功物化的 Run；用于连续插话避免误取消前序 Run。
func (r *ChatInputQueueRepo) HasStartedBatchRun(ctx context.Context, conversationID, batchID, runID string) (bool, error) {
	if conversationID == "" || batchID == "" || runID == "" {
		return false, nil
	}
	var exists bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM chat_input_queue_items
		WHERE conversation_id=? AND steer_batch_id=? AND run_id=? AND state='started')`, conversationID, batchID, runID).Scan(&exists)
	return exists, err
}

// LastBatchRunID 返回该插话批次最近物化的 Run ID，供连续插话定位同一持续任务。
func (r *ChatInputQueueRepo) LastBatchRunID(ctx context.Context, conversationID, batchID string) (string, error) {
	if batchID == "" {
		return "", nil
	}
	var runID string
	err := r.db.QueryRowContext(ctx, `SELECT COALESCE(run_id,'') FROM chat_input_queue_items
		WHERE conversation_id=? AND steer_batch_id=? AND state='started' AND run_id IS NOT NULL
		ORDER BY COALESCE(started_at, created_at) DESC, created_at DESC LIMIT 1`, conversationID, batchID).Scan(&runID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return runID, err
}
