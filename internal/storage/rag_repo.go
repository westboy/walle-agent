package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// SettingKeyEmbeddingModel 保存知识库当前嵌入模型引用的设置键。
const SettingKeyEmbeddingModel = "rag.embeddingModelRef"

// ReplaceEmbeddingInput 是一次重嵌入替换所需的全部持久数据，避免跨事务删除旧证据。
type ReplaceEmbeddingInput struct {
	DocumentID string
	ModelRef   string
	Contents   []string
	Blobs      [][]byte
}

// RAGRepo 把知识库设置、文档和分块的跨表写入收敛到同一事务。
type RAGRepo struct{ db *sql.DB }

// NewRAGRepo 创建知识库事务仓储。
func NewRAGRepo(db *DB) *RAGRepo { return &RAGRepo{db: db.SQL} }

// CurrentEmbeddingModel 返回当前设置；未配置时返回空串以保持既有调用语义。
func (r *RAGRepo) CurrentEmbeddingModel(ctx context.Context) (string, error) {
	var ref string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, SettingKeyEmbeddingModel).Scan(&ref)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get setting: %w", err)
	}
	return ref, nil
}

// SwitchEmbeddingModel 原子更新当前模型引用并标记不再可比的旧文档。
func (r *RAGRepo) SwitchEmbeddingModel(ctx context.Context, modelRef string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, SettingKeyEmbeddingModel, modelRef); err != nil {
		return fmt.Errorf("set setting: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE documents SET status = ? WHERE status = ? AND embedding_model <> ?`,
		DocumentStatusStale, DocumentStatusReady, modelRef); err != nil {
		return fmt.Errorf("mark stale documents: %w", err)
	}
	return tx.Commit()
}

// ReplaceEmbedding 在同一事务中替换文档分块并提交可检索状态，失败时保留旧分块。
func (r *RAGRepo) ReplaceEmbedding(ctx context.Context, input ReplaceEmbeddingInput) error {
	if input.DocumentID == "" {
		return fmt.Errorf("document ID is required")
	}
	if len(input.Contents) == 0 {
		return fmt.Errorf("no chunks to insert")
	}
	if len(input.Blobs) != len(input.Contents) {
		return fmt.Errorf("blobs count %d does not match contents %d", len(input.Blobs), len(input.Contents))
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM documents WHERE id = ?)`, input.DocumentID).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chunks WHERE document_id = ?`, input.DocumentID); err != nil {
		return fmt.Errorf("delete chunks: %w", err)
	}
	now := time.Now().UTC()
	for i, content := range input.Contents {
		if _, err := tx.ExecContext(ctx, `INSERT INTO chunks (id, document_id, seq, content, embedding, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, uuid.NewString(), input.DocumentID, i+1, content, input.Blobs[i], now); err != nil {
			return fmt.Errorf("insert chunk %d: %w", i+1, err)
		}
	}
	result, err := tx.ExecContext(ctx, `UPDATE documents SET embedding_model = ?, status = ?, chunk_count = ?, error = '' WHERE id = ?`,
		input.ModelRef, DocumentStatusReady, len(input.Contents), input.DocumentID)
	if err != nil {
		return fmt.Errorf("update document status: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return ErrNotFound
	}
	return tx.Commit()
}
