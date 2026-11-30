package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrInvalidPrice 价格行缺少主键（provider/model）或单价为负。
var ErrInvalidPrice = errors.New("provider id, model and non-negative prices are required")

// PriceWildcardProvider 是价格行的通配 provider_id：内置参考价按模型维度种子，
// 任意 provider 的该模型在无精确价格时回退到此行。
const PriceWildcardProvider = "*"

// ModelPrice 模型计价（每百万 token 单价）；主键 (provider_id, model)。
type ModelPrice struct {
	ProviderID       string
	Model            string
	InputPerMillion  float64
	OutputPerMillion float64
	Currency         string
	Note             string
	UpdatedAt        time.Time
}

// PriceRepo 模型价格数据访问。
type PriceRepo struct{ db *sql.DB }

// NewPriceRepo 创建价格 repo。
func NewPriceRepo(db *DB) *PriceRepo { return &PriceRepo{db: db.SQL} }

// List 返回全部价格行（按 provider/model 排序，含通配行）。
func (r *PriceRepo) List(ctx context.Context) ([]ModelPrice, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT provider_id, model, input_per_million, output_per_million,
		currency, note, updated_at FROM model_prices ORDER BY provider_id, model`)
	if err != nil {
		return nil, fmt.Errorf("query model prices: %w", err)
	}
	defer rows.Close()
	var out []ModelPrice
	for rows.Next() {
		var p ModelPrice
		if err := rows.Scan(&p.ProviderID, &p.Model, &p.InputPerMillion, &p.OutputPerMillion,
			&p.Currency, &p.Note, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Get 按 (provider_id, model) 查价格；不存在返回 ErrNotFound。
// 精确行缺失时回退查询通配行（PriceWildcardProvider, model），供内置参考价生效。
func (r *PriceRepo) Get(ctx context.Context, providerID, model string) (*ModelPrice, error) {
	p, err := r.get(ctx, providerID, model)
	if err == nil {
		return p, nil
	}
	if !errors.Is(err, ErrNotFound) || providerID == PriceWildcardProvider {
		return nil, err
	}
	return r.get(ctx, PriceWildcardProvider, model)
}

func (r *PriceRepo) get(ctx context.Context, providerID, model string) (*ModelPrice, error) {
	row := r.db.QueryRowContext(ctx, `SELECT provider_id, model, input_per_million, output_per_million,
		currency, note, updated_at FROM model_prices WHERE provider_id = ? AND model = ?`, providerID, model)
	var p ModelPrice
	if err := row.Scan(&p.ProviderID, &p.Model, &p.InputPerMillion, &p.OutputPerMillion,
		&p.Currency, &p.Note, &p.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

// Set 写入或更新价格（upsert）；用户改价即时生效于后续 usage 写入。
// 校验：provider/model 非空、单价非负；currency 缺省 CNY。
func (r *PriceRepo) Set(ctx context.Context, p *ModelPrice) error {
	if err := validatePrice(p); err != nil {
		return err
	}
	if p.Currency == "" {
		p.Currency = "CNY"
	}
	p.UpdatedAt = time.Now().UTC()
	_, err := r.db.ExecContext(ctx, `INSERT INTO model_prices
		(provider_id, model, input_per_million, output_per_million, currency, note, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(provider_id, model) DO UPDATE SET
			input_per_million = excluded.input_per_million,
			output_per_million = excluded.output_per_million,
			currency = excluded.currency,
			note = excluded.note,
			updated_at = excluded.updated_at`,
		p.ProviderID, p.Model, p.InputPerMillion, p.OutputPerMillion, p.Currency, p.Note, p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("upsert model price: %w", err)
	}
	return nil
}

// SeedBuiltinPrices 写入内置参考价种子；已存在的行不覆盖（用户改价优先）。
func (r *PriceRepo) SeedBuiltinPrices(ctx context.Context, prices []ModelPrice) error {
	for i := range prices {
		p := prices[i]
		if err := validatePrice(&p); err != nil {
			return err
		}
		if p.Currency == "" {
			p.Currency = "CNY"
		}
		p.UpdatedAt = time.Now().UTC()
		if _, err := r.db.ExecContext(ctx, `INSERT INTO model_prices
			(provider_id, model, input_per_million, output_per_million, currency, note, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(provider_id, model) DO NOTHING`,
			p.ProviderID, p.Model, p.InputPerMillion, p.OutputPerMillion, p.Currency, p.Note, p.UpdatedAt); err != nil {
			return fmt.Errorf("seed model price %s/%s: %w", p.ProviderID, p.Model, err)
		}
	}
	return nil
}

func validatePrice(p *ModelPrice) error {
	if p.ProviderID == "" || p.Model == "" {
		return fmt.Errorf("%w: empty provider id or model", ErrInvalidPrice)
	}
	if p.InputPerMillion < 0 || p.OutputPerMillion < 0 {
		return fmt.Errorf("%w: negative price for %s/%s", ErrInvalidPrice, p.ProviderID, p.Model)
	}
	return nil
}

// BuiltinModelPrices 返回内置参考价种子（通配 provider，任意 provider 的同名模型回退生效）。
// 价格为撰写时参考值，note 已标注"以官网实时价为准"，用户可在价格管理中覆盖。
func BuiltinModelPrices() []ModelPrice {
	const note = "参考价，以官网实时价为准"
	return []ModelPrice{
		{ProviderID: PriceWildcardProvider, Model: "deepseek-chat", InputPerMillion: 2, OutputPerMillion: 8, Note: note},
		{ProviderID: PriceWildcardProvider, Model: "deepseek-reasoner", InputPerMillion: 2, OutputPerMillion: 8, Note: note},
		{ProviderID: PriceWildcardProvider, Model: "gpt-4o-mini", InputPerMillion: 1.1, OutputPerMillion: 4.4, Note: note},
		{ProviderID: PriceWildcardProvider, Model: "gpt-4o", InputPerMillion: 18, OutputPerMillion: 72, Note: note},
		{ProviderID: PriceWildcardProvider, Model: "qwen-plus", InputPerMillion: 0.8, OutputPerMillion: 2, Note: note},
		{ProviderID: PriceWildcardProvider, Model: "qwen-max", InputPerMillion: 2.4, OutputPerMillion: 9.6, Note: note},
		{ProviderID: PriceWildcardProvider, Model: "glm-4-plus", InputPerMillion: 5, OutputPerMillion: 5, Note: note},
		{ProviderID: PriceWildcardProvider, Model: "kimi-k2-0905-preview", InputPerMillion: 4, OutputPerMillion: 16, Note: note},
	}
}
