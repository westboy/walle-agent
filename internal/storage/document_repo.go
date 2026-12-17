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
	ID               string    // 主键（UUID）
	Name             string    // 显示名（文件名）
	Path             string    // 原始文件绝对路径（重新嵌入用）
	Mime             string    // 文件类型（小写扩展名，如 .md/.pdf）
	Status           string    // pending / ready / stale / error
	ChunkCount       int       // 分块数
	EmbeddingModel   string    // 嵌入模型引用 "providerID::modelID"；与当前设置不符即 stale
	Error            string    // 导入失败原因（status=error 时）
	ErrorCode        string    // 机器可读失败分类，前端不解析英文错误
	ErrorAction      string    // 建议恢复动作：retry / select_model / replace_source / none
	ContentHash      string    // 源文件 SHA-256，用于重复导入识别
	SizeBytes        int64     // 源文件大小
	SourceModifiedAt time.Time // 导入时记录的源文件修改时间
	UpdatedAt        time.Time // 最近一次导入或重嵌入时间
	CreatedAt        time.Time // 创建时间（UTC）
	SourceState      string    // 非持久字段：available / modified / missing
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
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = d.CreatedAt
	}
	if d.Status == "" {
		d.Status = DocumentStatusPending
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO documents
		(id, name, path, mime, status, chunk_count, embedding_model, error, created_at,
		 content_hash, size_bytes, source_modified_at, updated_at, error_code, error_action)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.Name, d.Path, d.Mime, d.Status, d.ChunkCount, d.EmbeddingModel, d.Error, d.CreatedAt,
		d.ContentHash, d.SizeBytes, formatDocumentTime(d.SourceModifiedAt), formatDocumentTime(d.UpdatedAt), d.ErrorCode, d.ErrorAction)
	if err != nil {
		return fmt.Errorf("insert document: %w", err)
	}
	return nil
}

// Get 按 ID 查文档；不存在返回 ErrNotFound。
func (r *DocumentRepo) Get(ctx context.Context, id string) (*Document, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, name, path, mime, status, chunk_count, embedding_model, error, created_at,
		content_hash, size_bytes, source_modified_at, updated_at, error_code, error_action
		FROM documents WHERE id = ?`, id)
	var d Document
	if err := scanDocument(row, &d); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &d, nil
}

// List 返回全部文档（管理页用），按创建时间倒序。
func (r *DocumentRepo) List(ctx context.Context) ([]Document, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, path, mime, status, chunk_count, embedding_model, error, created_at,
		content_hash, size_bytes, source_modified_at, updated_at, error_code, error_action
		FROM documents ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("query documents: %w", err)
	}
	defer rows.Close()
	out := make([]Document, 0)
	for rows.Next() {
		var d Document
		if err := scanDocument(rows, &d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// FindByHash 返回具有相同内容指纹的文档；用于避免重复索引。
func (r *DocumentRepo) FindByHash(ctx context.Context, hash string) (*Document, error) {
	if hash == "" {
		return nil, nil
	}
	row := r.db.QueryRowContext(ctx, `SELECT id, name, path, mime, status, chunk_count, embedding_model, error, created_at,
		content_hash, size_bytes, source_modified_at, updated_at, error_code, error_action
		FROM documents WHERE content_hash = ? ORDER BY created_at DESC LIMIT 1`, hash)
	var d Document
	if err := scanDocument(row, &d); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &d, nil
}

// UpdateStatus 更新文档状态、分块数与错误原因（ready/error 落库；不存在返回 ErrNotFound）。
func (r *DocumentRepo) UpdateStatus(ctx context.Context, id, status string, chunkCount int, errorMsg string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE documents SET status = ?, chunk_count = ?, error = ?, error_code = '', error_action = '', updated_at = ? WHERE id = ?`,
		status, chunkCount, errorMsg, formatDocumentTime(time.Now().UTC()), id)
	if err != nil {
		return fmt.Errorf("update document status: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateFailure 记录可恢复错误，同时保留已有分块数，避免重嵌入失败后元信息失真。
func (r *DocumentRepo) UpdateFailure(ctx context.Context, id, message, code, action string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE documents SET status = ?, error = ?, error_code = ?, error_action = ?, updated_at = ? WHERE id = ?`,
		DocumentStatusError, message, code, action, formatDocumentTime(time.Now().UTC()), id)
	if err != nil {
		return fmt.Errorf("update document failure: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkPendingInterrupted 把进程退出后遗留的处理中文档转为可重试错误。
func (r *DocumentRepo) MarkPendingInterrupted(ctx context.Context) (int64, error) {
	res, err := r.db.ExecContext(ctx, `UPDATE documents
		SET status = ?, error = ?, error_code = ?, error_action = ?, updated_at = ?
		WHERE status = ?`, DocumentStatusError, "上次导入被中断，可以重新嵌入", "interrupted", "retry",
		formatDocumentTime(time.Now().UTC()), DocumentStatusPending)
	if err != nil {
		return 0, fmt.Errorf("mark interrupted documents: %w", err)
	}
	return res.RowsAffected()
}

// CountForModelSwitch 统计切换模型后会退出检索的文档数，用于切换前确认。
func (r *DocumentRepo) CountForModelSwitch(ctx context.Context, modelRef string) (int, error) {
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM documents
		WHERE status IN (?, ?) AND embedding_model <> ?`, DocumentStatusReady, DocumentStatusStale, modelRef).Scan(&count); err != nil {
		return 0, fmt.Errorf("count documents for model switch: %w", err)
	}
	return count, nil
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

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDocument(row rowScanner, d *Document) error {
	var sourceModifiedAt, updatedAt string
	if err := row.Scan(&d.ID, &d.Name, &d.Path, &d.Mime, &d.Status, &d.ChunkCount, &d.EmbeddingModel, &d.Error, &d.CreatedAt,
		&d.ContentHash, &d.SizeBytes, &sourceModifiedAt, &updatedAt, &d.ErrorCode, &d.ErrorAction); err != nil {
		return err
	}
	d.SourceModifiedAt = parseDocumentTime(sourceModifiedAt)
	d.UpdatedAt = parseDocumentTime(updatedAt)
	return nil
}

func formatDocumentTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func parseDocumentTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return parsed
}
