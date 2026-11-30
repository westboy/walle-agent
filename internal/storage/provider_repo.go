package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ProviderRepo Provider 配置数据访问（API Key 不入库，仅存引用）。
type ProviderRepo struct{ db *sql.DB }

// NewProviderRepo 创建 ProviderRepo。
func NewProviderRepo(db *DB) *ProviderRepo { return &ProviderRepo{db: db.SQL} }

// Create 插入 Provider；ID 为空时自动生成 UUID，Type 默认 openai-compatible。
func (r *ProviderRepo) Create(ctx context.Context, p *Provider) error {
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC()
	}
	if p.Type == "" {
		p.Type = "openai-compatible"
	}
	if p.ModelsJSON == "" {
		p.ModelsJSON = "[]"
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO providers (id, type, name, base_url, models_json, enabled, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, p.ID, p.Type, p.Name, p.BaseURL, p.ModelsJSON, p.Enabled, p.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert provider: %w", err)
	}
	return nil
}

func (r *ProviderRepo) List(ctx context.Context) ([]Provider, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, type, name, base_url, models_json, enabled, created_at FROM providers ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Provider
	for rows.Next() {
		var p Provider
		if err := rows.Scan(&p.ID, &p.Type, &p.Name, &p.BaseURL, &p.ModelsJSON, &p.Enabled, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *ProviderRepo) Get(ctx context.Context, id string) (*Provider, error) {
	row := r.db.QueryRowContext(ctx, `SELECT id, type, name, base_url, models_json, enabled, created_at FROM providers WHERE id = ?`, id)
	var p Provider
	if err := row.Scan(&p.ID, &p.Type, &p.Name, &p.BaseURL, &p.ModelsJSON, &p.Enabled, &p.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

// Update 更新 Provider 配置；不存在返回 ErrNotFound。
func (r *ProviderRepo) Update(ctx context.Context, p *Provider) error {
	res, err := r.db.ExecContext(ctx, `UPDATE providers SET type = ?, name = ?, base_url = ?, models_json = ?, enabled = ? WHERE id = ?`,
		p.Type, p.Name, p.BaseURL, p.ModelsJSON, p.Enabled, p.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete 删除 Provider；不存在返回 ErrNotFound（Keychain 条目由调用方清理）。
func (r *ProviderRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM providers WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
