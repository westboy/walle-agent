package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// 文档状态常量（RAG 知识库）：pending 嵌入中 / ready 可检索 / stale 嵌入模型过期 / error 导入失败。
const (
	DocumentStatusPending = "pending"
	DocumentStatusReady   = "ready"
	DocumentStatusStale   = "stale"
	DocumentStatusError   = "error"
)

// Document 知识库文档（分块内容在 chunks 表，向量以 BLOB 存储）。
type Document struct {
	ID             string    // 主键（UUID）
	Name           string    // 显示名（文件名）
	Path           string    // 原始文件绝对路径（重新嵌入用）
	Mime           string    // 文件类型（小写扩展名，如 .md/.pdf）
	Status         string    // pending / ready / stale / error
	ChunkCount     int       // 分块数
	EmbeddingModel string    // 嵌入模型引用 "providerID::modelID"；与当前设置不符即 stale
	Error          string    // 导入失败原因（status=error 时）
	CreatedAt      time.Time // 创建时间（UTC）
}

// DocumentRepo 文档数据访问。
type DocumentRepo struct{ db *sql.DB }

// NewDocumentRepo 创建文档 repo。
func NewDocumentRepo(db *DB) *DocumentRepo { return &DocumentRepo{db: db.SQL} }

// Create 插入文档；ID/时间自动填充，Status 缺省 pending。
func (r *DocumentRepo) Create(ctx context.Context, d *Document) error {
	if d.ID == "" {
		d.ID = uuid.NewString()
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}
	if d.Status == "" {
		d.Status = DocumentStatusPending
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO documents
		(id, name, path, mime, status, chunk_count, embedding_model, error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.Name, d.Path, d.Mime, d.Status, d.ChunkCount, d.EmbeddingModel, d.Error, d.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert document: %w", err)
	}
	return nil
}

// Get 按 ID 查文档；不存在返回 ErrNotFound。
func (r *DocumentRepo) Get(ctx context.Context, id string) (*Document, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, name, path, mime, status, chunk_count, embedding_model, error, created_at
		FROM documents WHERE id = ?`, id)
	var d Document
	if err := row.Scan(&d.ID, &d.Name, &d.Path, &d.Mime, &d.Status, &d.ChunkCount, &d.EmbeddingModel, &d.Error, &d.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &d, nil
}

// List 返回全部文档（管理页用），按创建时间倒序。
func (r *DocumentRepo) List(ctx context.Context) ([]Document, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, path, mime, status, chunk_count, embedding_model, error, created_at
		FROM documents ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("query documents: %w", err)
	}
	defer rows.Close()
	var out []Document
	for rows.Next() {
		var d Document
		if err := rows.Scan(&d.ID, &d.Name, &d.Path, &d.Mime, &d.Status, &d.ChunkCount, &d.EmbeddingModel, &d.Error, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// UpdateStatus 更新文档状态、分块数与错误原因（ready/error 落库；不存在返回 ErrNotFound）。
func (r *DocumentRepo) UpdateStatus(ctx context.Context, id, status string, chunkCount int, errorMsg string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE documents SET status = ?, chunk_count = ?, error = ? WHERE id = ?`,
		status, chunkCount, errorMsg, id)
	if err != nil {
		return fmt.Errorf("update document status: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetEmbeddingModel 记录文档的嵌入模型引用（stale 判定基准）。
func (r *DocumentRepo) SetEmbeddingModel(ctx context.Context, id, modelRef string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE documents SET embedding_model = ? WHERE id = ?`, modelRef, id)
	if err != nil {
		return fmt.Errorf("set embedding model: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkStaleExcept 把使用其他嵌入模型的 ready 文档标为 stale（切换嵌入模型时调用）。
// error/pending 状态的文档不动：失败文档应走重新导入而非伪装 stale。
func (r *DocumentRepo) MarkStaleExcept(ctx context.Context, modelRef string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE documents SET status = ? WHERE status = ? AND embedding_model <> ?`,
		DocumentStatusStale, DocumentStatusReady, modelRef)
	if err != nil {
		return fmt.Errorf("mark stale documents: %w", err)
	}
	return nil
}

// Delete 删除文档（级联删除分块，依赖 foreign_keys=ON）；不存在返回 ErrNotFound。
func (r *DocumentRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM documents WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
