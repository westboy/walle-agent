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
	DocumentID       string
	ModelRef         string
	Status           string
	Contents         []string
	Blobs            [][]byte
	Name             string
	Path             string
	Mime             string
	ContentHash      string
	SizeBytes        int64
	SourceModifiedAt time.Time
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
	_, err := r.SwitchEmbeddingModelWithImpact(ctx, modelRef)
	return err
}

// SwitchEmbeddingModelWithImpact 返回因切换而退出检索的文档数量，供界面提前确认。
func (r *RAGRepo) SwitchEmbeddingModelWithImpact(ctx context.Context, modelRef string) (int, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, SettingKeyEmbeddingModel, modelRef); err != nil {
		return 0, fmt.Errorf("set setting: %w", err)
	}
	result, err := tx.ExecContext(ctx, `UPDATE documents SET status = ?, updated_at = ? WHERE status = ? AND embedding_model <> ?`,
		DocumentStatusStale, formatDocumentTime(time.Now().UTC()), DocumentStatusReady, modelRef)
	if err != nil {
		return 0, fmt.Errorf("mark stale documents: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(affected), nil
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
	status := input.Status
	if status == "" {
		status = DocumentStatusReady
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
	result, err := tx.ExecContext(ctx, `UPDATE documents SET
		embedding_model = ?, status = ?, chunk_count = ?, error = '', error_code = '', error_action = '',
		name = CASE WHEN ? = '' THEN name ELSE ? END,
		path = CASE WHEN ? = '' THEN path ELSE ? END,
		mime = CASE WHEN ? = '' THEN mime ELSE ? END,
		content_hash = CASE WHEN ? = '' THEN content_hash ELSE ? END,
		size_bytes = CASE WHEN ? > 0 THEN ? ELSE size_bytes END,
		source_modified_at = CASE WHEN ? = '' THEN source_modified_at ELSE ? END,
		updated_at = ? WHERE id = ?`,
		input.ModelRef, status, len(input.Contents),
		input.Name, input.Name, input.Path, input.Path, input.Mime, input.Mime,
		input.ContentHash, input.ContentHash, input.SizeBytes, input.SizeBytes,
		formatDocumentTime(input.SourceModifiedAt), formatDocumentTime(input.SourceModifiedAt),
		formatDocumentTime(now), input.DocumentID)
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
