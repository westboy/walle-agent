package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Chunk 文档分块（前端展示用，不含向量）。
type Chunk struct {
	ID         string    // 主键（UUID）
	DocumentID string    // 所属文档（级联删除）
	Seq        int       // 文档内序号（从 1 起）
	Content    string    // 分块内容
	CreatedAt  time.Time // 创建时间（UTC）
}

// ChunkVector 检索加载行：分块向量（BLOB 原样透传，由 rag 层解码）+ 归属文档信息。
type ChunkVector struct {
	ChunkID      string
	DocumentID   string
	DocumentName string
	Seq          int
	Content      string
	Embedding    []byte // float32 小端 BLOB；NULL 时为 nil
}

// ChunkRepo 分块数据访问。
type ChunkRepo struct{ db *sql.DB }

// NewChunkRepo 创建分块 repo。
func NewChunkRepo(db *DB) *ChunkRepo { return &ChunkRepo{db: db.SQL} }

// InsertBatch 事务内批量写入分块；blobs 与 contents 等长（nil 元素表示该块无向量）。
func (r *ChunkRepo) InsertBatch(ctx context.Context, documentID string, contents []string, blobs [][]byte) error {
	if len(contents) == 0 {
		return errors.New("no chunks to insert")
	}
	if len(blobs) != len(contents) {
		return fmt.Errorf("blobs count %d does not match contents %d", len(blobs), len(contents))
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	for i, content := range contents {
		_, err := tx.ExecContext(ctx, `INSERT INTO chunks (id, document_id, seq, content, embedding, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`,
			uuid.NewString(), documentID, i+1, content, blobs[i], now)
		if err != nil {
			return fmt.Errorf("insert chunk %d: %w", i+1, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit chunks: %w", err)
	}
	return nil
}

// ListByDocument 返回文档的全部分块（按 seq 升序，不含向量——BLOB 不下前端）。
func (r *ChunkRepo) ListByDocument(ctx context.Context, documentID string) ([]Chunk, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, document_id, seq, content, created_at
		FROM chunks WHERE document_id = ? ORDER BY seq ASC`, documentID)
	if err != nil {
		return nil, fmt.Errorf("query chunks: %w", err)
	}
	defer rows.Close()
	var out []Chunk
	for rows.Next() {
		var c Chunk
		if err := rows.Scan(&c.ID, &c.DocumentID, &c.Seq, &c.Content, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListVectorsByModel 加载指定嵌入模型下全部 ready 文档的分块向量（内存余弦索引用）。
// JOIN 文档表同时过滤 stale：嵌入模型与当前设置不符的文档不参与检索。
func (r *ChunkRepo) ListVectorsByModel(ctx context.Context, modelRef string) ([]ChunkVector, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT c.id, c.document_id, d.name, c.seq, c.content, c.embedding
		FROM chunks c JOIN documents d ON d.id = c.document_id
		WHERE d.status = ? AND d.embedding_model = ?
		ORDER BY d.created_at ASC, c.seq ASC`, DocumentStatusReady, modelRef)
	if err != nil {
		return nil, fmt.Errorf("query chunk vectors: %w", err)
	}
	defer rows.Close()
	var out []ChunkVector
	for rows.Next() {
		var cv ChunkVector
		if err := rows.Scan(&cv.ChunkID, &cv.DocumentID, &cv.DocumentName, &cv.Seq, &cv.Content, &cv.Embedding); err != nil {
			return nil, err
		}
		out = append(out, cv)
	}
	return out, rows.Err()
}

// CountByDocument 返回文档的分块数。
func (r *ChunkRepo) CountByDocument(ctx context.Context, documentID string) (int, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM chunks WHERE document_id = ?`, documentID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count chunks: %w", err)
	}
	return n, nil
}

// DeleteByDocument 删除文档的全部分块（重新嵌入前清理）。
func (r *ChunkRepo) DeleteByDocument(ctx context.Context, documentID string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM chunks WHERE document_id = ?`, documentID)
	if err != nil {
		return fmt.Errorf("delete chunks: %w", err)
	}
	return nil
}
