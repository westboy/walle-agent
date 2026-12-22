package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SettingsRepo 键值设置存储。
type SettingsRepo struct {
	db      *sql.DB
	dataDir string
}

// NewSettingsRepo 创建 SettingsRepo。
func NewSettingsRepo(db *DB) *SettingsRepo {
	return &SettingsRepo{db: db.SQL, dataDir: db.DataDir()}
}

// DataDir 返回设置所属的数据目录，用于解析相对附件目录。
func (r *SettingsRepo) DataDir() string { return r.dataDir }

// Get 读取设置；键不存在时返回空串而非错误。
func (r *SettingsRepo) Get(ctx context.Context, key string) (string, error) {
	var value string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get setting: %w", err)
	}
	return value, nil
}

func (r *SettingsRepo) Set(ctx context.Context, key, value string) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	if err != nil {
		return fmt.Errorf("set setting: %w", err)
	}
	return nil
}
