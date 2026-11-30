package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// IM 渠道平台与方向常量（M6 T7）。
const (
	IMPlatformFeishu = "feishu" // 飞书：inbound 长连接 + outbound 群机器人
	IMPlatformWecom  = "wecom"  // 企业微信：仅 outbound 群机器人
	IMDirectionIn    = "inbound"
	IMDirectionOut   = "outbound"
)

// IMChannel IM 远程控制渠道。飞书 inbound 用 AppID + Keychain 内的 App Secret
// 建长连接；outbound 用群机器人 Webhook URL（内含 key，禁日志全串）。
type IMChannel struct {
	ID         string
	Platform   string // feishu / wecom
	Name       string
	Direction  string // inbound / outbound
	AppID      string // 飞书 inbound：App ID
	WebhookURL string // outbound：群机器人 Webhook（掩码显示）
	SecretRef  string // Keychain 引用（im/<channelID>）：inbound 为 App Secret
	BindCode   string // inbound 配对码（6 位）
	Enabled    bool
	CreatedAt  time.Time
}

// IMBinding 渠道与飞书 open_id 的配对绑定；未绑定 open_id 的指令一律忽略。
type IMBinding struct {
	ID        string
	ChannelID string
	OpenID    string
	BoundAt   time.Time
}

// IMChannelRepo 渠道数据访问。
type IMChannelRepo struct{ db *sql.DB }

// NewIMChannelRepo 创建渠道 repo。
func NewIMChannelRepo(db *DB) *IMChannelRepo { return &IMChannelRepo{db: db.SQL} }

// Create 插入渠道；ID/时间自动填充。
func (r *IMChannelRepo) Create(ctx context.Context, c *IMChannel) error {
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO im_channels
		(id, platform, name, direction, app_id, webhook_url, secret_ref, bind_code, enabled, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Platform, c.Name, c.Direction, c.AppID, c.WebhookURL, c.SecretRef, c.BindCode, c.Enabled, c.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert im channel: %w", err)
	}
	return nil
}

// Update 更新渠道配置（不含 bind_code，重置走 ResetBindCode）。
func (r *IMChannelRepo) Update(ctx context.Context, c *IMChannel) error {
	res, err := r.db.ExecContext(ctx, `UPDATE im_channels
		SET platform = ?, name = ?, direction = ?, app_id = ?, webhook_url = ?, secret_ref = ?, enabled = ?
		WHERE id = ?`,
		c.Platform, c.Name, c.Direction, c.AppID, c.WebhookURL, c.SecretRef, c.Enabled, c.ID)
	if err != nil {
		return fmt.Errorf("update im channel: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Get 按 ID 查渠道；不存在返回 ErrNotFound。
func (r *IMChannelRepo) Get(ctx context.Context, id string) (*IMChannel, error) {
	row := r.db.QueryRowContext(ctx, imChannelColumns+` FROM im_channels WHERE id = ?`, id)
	c, err := scanIMChannel(row)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrNotFound
	}
	return c, err
}

// List 返回全部渠道（按创建时间）。
func (r *IMChannelRepo) List(ctx context.Context) ([]IMChannel, error) {
	rows, err := r.db.QueryContext(ctx, imChannelColumns+` FROM im_channels ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("query im channels: %w", err)
	}
	defer rows.Close()
	var out []IMChannel
	for rows.Next() {
		c, err := scanIMChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// ListEnabledInbound 返回启用的 inbound 渠道（监听器启动用）。
func (r *IMChannelRepo) ListEnabledInbound(ctx context.Context) ([]IMChannel, error) {
	rows, err := r.db.QueryContext(ctx, imChannelColumns+` FROM im_channels WHERE direction = ? AND enabled = 1 ORDER BY created_at ASC`, IMDirectionIn)
	if err != nil {
		return nil, fmt.Errorf("query inbound im channels: %w", err)
	}
	defer rows.Close()
	var out []IMChannel
	for rows.Next() {
		c, err := scanIMChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// ListEnabledOutbound 返回启用的 outbound 渠道（结果回推用）。
func (r *IMChannelRepo) ListEnabledOutbound(ctx context.Context) ([]IMChannel, error) {
	rows, err := r.db.QueryContext(ctx, imChannelColumns+` FROM im_channels WHERE direction = ? AND enabled = 1 ORDER BY created_at ASC`, IMDirectionOut)
	if err != nil {
		return nil, fmt.Errorf("query outbound im channels: %w", err)
	}
	defer rows.Close()
	var out []IMChannel
	for rows.Next() {
		c, err := scanIMChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// SetEnabled 启用/停用渠道。
func (r *IMChannelRepo) SetEnabled(ctx context.Context, id string, enabled bool) error {
	res, err := r.db.ExecContext(ctx, `UPDATE im_channels SET enabled = ? WHERE id = ?`, enabled, id)
	if err != nil {
		return fmt.Errorf("set im channel enabled: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ResetBindCode 重置配对码（6 位，由调用方生成）。
func (r *IMChannelRepo) ResetBindCode(ctx context.Context, id, code string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE im_channels SET bind_code = ? WHERE id = ?`, code, id)
	if err != nil {
		return fmt.Errorf("reset bind code: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete 删除渠道（im_bindings 级联清空，依赖 foreign_keys=ON）。
func (r *IMChannelRepo) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM im_channels WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete im channel: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const imChannelColumns = `SELECT id, platform, name, direction, app_id, webhook_url, secret_ref, bind_code, enabled, created_at`

func scanIMChannel(row interface{ Scan(...any) error }) (*IMChannel, error) {
	var c IMChannel
	if err := row.Scan(&c.ID, &c.Platform, &c.Name, &c.Direction, &c.AppID, &c.WebhookURL, &c.SecretRef,
		&c.BindCode, &c.Enabled, &c.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

// IMBindingRepo 配对绑定数据访问。
type IMBindingRepo struct{ db *sql.DB }

// NewIMBindingRepo 创建绑定 repo。
func NewIMBindingRepo(db *DB) *IMBindingRepo { return &IMBindingRepo{db: db.SQL} }

// Bind 建立绑定；重复绑定同一 open_id 幂等（INSERT OR IGNORE）。
func (r *IMBindingRepo) Bind(ctx context.Context, channelID, openID string) error {
	_, err := r.db.ExecContext(ctx, `INSERT OR IGNORE INTO im_bindings (id, channel_id, open_id, bound_at)
		VALUES (?, ?, ?, ?)`, uuid.NewString(), channelID, openID, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("bind im open_id: %w", err)
	}
	return nil
}

// Unbind 解除绑定。
func (r *IMBindingRepo) Unbind(ctx context.Context, channelID, openID string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM im_bindings WHERE channel_id = ? AND open_id = ?`, channelID, openID)
	if err != nil {
		return fmt.Errorf("unbind im open_id: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// IsBound 判断 open_id 是否已绑定到渠道。
func (r *IMBindingRepo) IsBound(ctx context.Context, channelID, openID string) (bool, error) {
	var n int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM im_bindings WHERE channel_id = ? AND open_id = ?`,
		channelID, openID).Scan(&n); err != nil {
		return false, fmt.Errorf("query im binding: %w", err)
	}
	return n > 0, nil
}

// ListByChannel 返回渠道的全部绑定（按绑定时间）。
func (r *IMBindingRepo) ListByChannel(ctx context.Context, channelID string) ([]IMBinding, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, channel_id, open_id, bound_at FROM im_bindings
		WHERE channel_id = ? ORDER BY bound_at ASC`, channelID)
	if err != nil {
		return nil, fmt.Errorf("query im bindings: %w", err)
	}
	defer rows.Close()
	var out []IMBinding
	for rows.Next() {
		var b IMBinding
		if err := rows.Scan(&b.ID, &b.ChannelID, &b.OpenID, &b.BoundAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
