package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ErrProviderAuthRevision 表示账号登录代次已变化，拒绝覆盖新账号状态。
var ErrProviderAuthRevision = errors.New("provider auth revision changed")

// ProviderRepo Provider 配置数据访问（密钥与 OAuth token 不入库，仅存引用）。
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
	if p.AuthKind == "" {
		p.AuthKind = "api_key"
	}
	if p.AuthStatus == "" {
		p.AuthStatus = "ready"
	}
	if p.AuthMetadataJSON == "" {
		p.AuthMetadataJSON = "{}"
	}
	if p.ModelsJSON == "" {
		p.ModelsJSON = "[]"
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO providers
		(id,type,name,base_url,models_json,enabled,created_at,auth_kind,account_id,account_label,auth_status,auth_revision,credential_expires_at,auth_metadata_json)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.ID, p.Type, p.Name, p.BaseURL, p.ModelsJSON, p.Enabled, p.CreatedAt,
		p.AuthKind, p.AccountID, p.AccountLabel, p.AuthStatus, p.AuthRevision, p.CredentialExpiresAt, p.AuthMetadataJSON)
	if err != nil {
		return fmt.Errorf("insert provider: %w", err)
	}
	return nil
}

const providerColumns = `id,type,name,base_url,models_json,enabled,created_at,auth_kind,account_id,account_label,auth_status,auth_revision,credential_expires_at,auth_metadata_json`

func scanProvider(row interface{ Scan(...any) error }) (*Provider, error) {
	var p Provider
	var expires sql.NullTime
	if err := row.Scan(&p.ID, &p.Type, &p.Name, &p.BaseURL, &p.ModelsJSON, &p.Enabled, &p.CreatedAt,
		&p.AuthKind, &p.AccountID, &p.AccountLabel, &p.AuthStatus, &p.AuthRevision, &expires, &p.AuthMetadataJSON); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if expires.Valid {
		value := expires.Time.UTC()
		p.CredentialExpiresAt = &value
	}
	return &p, nil
}

func (r *ProviderRepo) List(ctx context.Context) ([]Provider, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+providerColumns+` FROM providers ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Provider
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func (r *ProviderRepo) Get(ctx context.Context, id string) (*Provider, error) {
	return scanProvider(r.db.QueryRowContext(ctx, `SELECT `+providerColumns+` FROM providers WHERE id = ?`, id))
}

// Update 更新 Provider 的可编辑配置；认证字段由账户生命周期单独维护。
func (r *ProviderRepo) Update(ctx context.Context, p *Provider) error {
	res, err := r.db.ExecContext(ctx, `UPDATE providers SET type = ?,name = ?,base_url = ?,models_json = ?,enabled = ? WHERE id = ?`,
		p.Type, p.Name, p.BaseURL, p.ModelsJSON, p.Enabled, p.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ProviderAuthUpdate 是一次完整账号状态切换的非秘密输入。
type ProviderAuthUpdate struct {
	ExpectedAuthRevision string
	AuthStatus           string
	AccountID            string
	AccountLabel         string
	AuthRevision         string
	CredentialExpiresAt  *time.Time
	AuthMetadataJSON     string
	ModelsJSON           string
	Enabled              bool
}

// UpdateAuth 以 auth_revision 做乐观并发，避免旧登录覆盖新账号。
func (r *ProviderRepo) UpdateAuth(ctx context.Context, providerID string, input ProviderAuthUpdate) error {
	res, err := r.db.ExecContext(ctx, `UPDATE providers SET auth_status = ?,account_id = ?,account_label = ?,auth_revision = ?,
		credential_expires_at = ?,auth_metadata_json = ?,models_json = ?,enabled = ? WHERE id = ? AND auth_revision = ?`,
		input.AuthStatus, input.AccountID, input.AccountLabel, input.AuthRevision, input.CredentialExpiresAt,
		input.AuthMetadataJSON, input.ModelsJSON, input.Enabled, providerID, input.ExpectedAuthRevision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, getErr := r.Get(ctx, providerID); errors.Is(getErr, ErrNotFound) {
			return ErrNotFound
		}
		return ErrProviderAuthRevision
	}
	return nil
}

// UpdateCredentialMetadata 只更新 token 刷新产生的非秘密元数据，不改变账号代次。
func (r *ProviderRepo) UpdateCredentialMetadata(ctx context.Context, providerID, expectedAuthRevision, authStatus string, expiresAt *time.Time, metadataJSON string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE providers SET auth_status = ?,credential_expires_at = ?,auth_metadata_json = ? WHERE id = ? AND auth_revision = ?`,
		authStatus, expiresAt, metadataJSON, providerID, expectedAuthRevision)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, getErr := r.Get(ctx, providerID); errors.Is(getErr, ErrNotFound) {
			return ErrNotFound
		}
		return ErrProviderAuthRevision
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
