package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Memory 跨会话记忆条目。
type Memory struct {
	ID        string
	Category  string // profile / preference / project / fact
	Content   string
	Summary   string
	Source    string
	Enabled   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// MemoryRepo 记忆数据访问。
type MemoryRepo struct{ db *sql.DB }

func NewMemoryRepo(db *DB) *MemoryRepo { return &MemoryRepo{db: db.SQL} }

// Create 插入记忆；Summary 缺省取内容前 60 字，Enabled 强制置 true（停用走 SetEnabled）。
func (r *MemoryRepo) Create(ctx context.Context, m *Memory) error {
	if m.ID == "" {
		m.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if m.CreatedAt.IsZero() {
		m.CreatedAt = now
	}
	m.UpdatedAt = now
	if m.Category == "" {
		m.Category = "fact"
	}
	if m.Summary == "" {
		m.Summary = truncateRunes(m.Content, 60)
	}
	m.Enabled = true // 新建记忆默认启用；停用走 SetEnabled
	_, err := r.db.ExecContext(ctx, `INSERT INTO memories (id, category, content, summary, source, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.Category, m.Content, m.Summary, m.Source, m.Enabled, m.CreatedAt, m.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert memory: %w", err)
	}
	return nil
}

// ListEnabled 返回启用的记忆（索引注入用）。
// ListEnabled 返回启用的记忆（索引注入用），按创建时间倒序。
func (r *MemoryRepo) ListEnabled(ctx context.Context) ([]Memory, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, category, content, summary, source, enabled, created_at, updated_at
		FROM memories WHERE enabled = 1 ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMemories(rows)
}

// List 返回全部记忆（管理页用）。
// List 返回全部记忆（含停用，管理页用）。
func (r *MemoryRepo) List(ctx context.Context) ([]Memory, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, category, content, summary, source, enabled, created_at, updated_at
		FROM memories ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMemories(rows)
}

// Search 按关键词模糊搜索记忆正文（recall_memory 用）。
// Search 按关键词模糊匹配 content/summary/category，最多 10 条。
func (r *MemoryRepo) Search(ctx context.Context, query string) ([]Memory, error) {
	like := "%" + query + "%"
	rows, err := r.db.QueryContext(ctx, `SELECT id, category, content, summary, source, enabled, created_at, updated_at
		FROM memories WHERE enabled = 1 AND (content LIKE ? OR summary LIKE ? OR category LIKE ?)
		ORDER BY created_at DESC LIMIT 10`, like, like, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMemories(rows)
}

// Get 按 ID 查记忆；不存在返回 ErrNotFound。
func (r *MemoryRepo) Get(ctx context.Context, id string) (*Memory, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, category, content, summary, source, enabled, created_at, updated_at FROM memories WHERE id = ?`, id)
	var m Memory
	if err := row.Scan(&m.ID, &m.Category, &m.Content, &m.Summary, &m.Source, &m.Enabled, &m.CreatedAt, &m.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &m, nil
}

// Delete 删除记忆；不存在返回 ErrNotFound。
func (r *MemoryRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM memories WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetEnabled 启用或停用记忆并刷新 updated_at。
func (r *MemoryRepo) SetEnabled(ctx context.Context, id string, enabled bool) error {
	res, err := r.db.ExecContext(ctx, `UPDATE memories SET enabled = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, enabled, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanMemories(rows *sql.Rows) ([]Memory, error) {
	var out []Memory
	for rows.Next() {
		var m Memory
		if err := rows.Scan(&m.ID, &m.Category, &m.Content, &m.Summary, &m.Source, &m.Enabled, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}
