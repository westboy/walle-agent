package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// UsageRecord 一次 Run 的 token 用量（Goal 预算与成本统计的数据源）。
type UsageRecord struct {
	ID           string
	RunID        string
	ProviderID   string
	Model        string
	InputTokens  int
	OutputTokens int
	CostEstimate float64 // Create 时按 model_prices 估算；未配置价格（含通配行）记 0
	CreatedAt    time.Time
	State        string
	Currency     string
	CostKnown    bool
	Legacy       bool
}

// ModelUsage 按模型聚合的用量行。
type ModelUsage struct {
	ProviderID   string
	Model        string
	InputTokens  int
	OutputTokens int
	Cost         float64
}

// DayUsage 按日聚合的用量行（UTC 日界：created_at 以 RFC3339 UTC 写入，取前 10 字符）。
type DayUsage struct {
	Day          string
	InputTokens  int
	OutputTokens int
	Cost         float64
}

// ConversationUsage 按会话聚合的用量行（经 messages.run_id 归属）。
type ConversationUsage struct {
	ConversationID string
	Title          string
	InputTokens    int
	OutputTokens   int
	Cost           float64
}

// UsageRepo 用量数据访问。
type UsageRepo struct{ db *sql.DB }

// NewUsageRepo 创建用量 repo。
func NewUsageRepo(db *DB) *UsageRepo { return &UsageRepo{db: db.SQL} }

// Create 写入一条用量记录，并按 model_prices 估算 cost_estimate
// （设计 D8：价格表为唯一事实来源；未命中记 0，报表标注"未配置价格"）。
// 调用方传入的 CostEstimate 被覆盖，历史记录不追溯重算。
func (r *UsageRepo) Create(ctx context.Context, u *UsageRecord) error {
	if u.ID == "" {
		u.ID = uuid.NewString()
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	u.CreatedAt = u.CreatedAt.UTC()
	price, err := (&PriceRepo{db: r.db}).Get(ctx, u.ProviderID, u.Model)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return fmt.Errorf("estimate usage cost: %w", err)
	}
	if price != nil {
		u.CostEstimate = float64(u.InputTokens)/1e6*price.InputPerMillion +
			float64(u.OutputTokens)/1e6*price.OutputPerMillion
		u.Currency, u.CostKnown = price.Currency, true
	} else {
		u.CostEstimate = 0
		u.Currency, u.CostKnown = "", false
	}
	_, err = r.db.ExecContext(ctx, `INSERT INTO usage_records
		(id, run_id, provider_id, model, input_tokens, output_tokens, cost_estimate, created_at, price_currency, owner_conversation_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, COALESCE((SELECT COALESCE(NULLIF(metering_conversation_id,''),conversation_id) FROM runs WHERE id = ?),
			(SELECT MIN(conversation_id) FROM messages WHERE run_id = ? AND role = 'assistant' HAVING COUNT(DISTINCT conversation_id) = 1)))`,
		u.ID, u.RunID, u.ProviderID, u.Model, u.InputTokens, u.OutputTokens, u.CostEstimate, u.CreatedAt, nullIfEmpty(u.Currency), u.RunID, u.RunID)
	if err != nil {
		return fmt.Errorf("insert usage: %w", err)
	}
	return nil
}

// SumByRunIDs 累计一组 Run 的 token 总量（Goal 预算检查用）。
func (r *UsageRepo) SumByRunIDs(ctx context.Context, runIDs []string) (input, output int, err error) {
	if len(runIDs) == 0 {
		return 0, 0, nil
	}
	query := `SELECT COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0) FROM metered_usage_ledger WHERE run_id IN (`
	args := make([]any, 0, len(runIDs))
	for i, id := range runIDs {
		if i > 0 {
			query += ","
		}
		query += "?"
		args = append(args, id)
	}
	query += ")"
	if err := r.db.QueryRowContext(ctx, query, args...).Scan(&input, &output); err != nil {
		return 0, 0, err
	}
	return input, output, nil
}

// SumCostByRunIDs 累计一组 Run 的成本估算（Goal 成本预算备用，M5 不接入预算控制）。
func (r *UsageRepo) SumCostByRunIDs(ctx context.Context, runIDs []string) (float64, error) {
	if len(runIDs) == 0 {
		return 0, nil
	}
	query := `SELECT ` + knownCurrencyUsageSum + `,` + knownUsageCurrencyCount + ` FROM metered_usage_ledger WHERE run_id IN (`
	args := make([]any, 0, len(runIDs))
	for i, id := range runIDs {
		if i > 0 {
			query += ","
		}
		query += "?"
		args = append(args, id)
	}
	query += ")"
	var cost float64
	var currencies int
	if err := r.db.QueryRowContext(ctx, query, args...).Scan(&cost, &currencies); err != nil {
		return 0, err
	}
	if currencies > 1 {
		return 0, errors.New("cannot aggregate costs across currencies")
	}
	return cost, nil
}

// SumRange 汇总 [from, to]（零值端表示不设界）内的 token 与成本总量。
func (r *UsageRepo) SumRange(ctx context.Context, from, to time.Time) (input, output int, cost float64, err error) {
	cond, args := usageRangeCond(from, to)
	row := r.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
		`+comparableUsageCostSQL+` FROM metered_usage_ledger WHERE 1=1`+cond, args...)
	if err := row.Scan(&input, &output, &cost); err != nil {
		return 0, 0, 0, fmt.Errorf("sum usage range: %w", err)
	}
	return input, output, cost, nil
}

// AggregateByModel 按模型聚合区间用量，按 token 总量降序（条形图排序用）。
func (r *UsageRepo) AggregateByModel(ctx context.Context, from, to time.Time) ([]ModelUsage, error) {
	cond, args := usageRangeCond(from, to)
	rows, err := r.db.QueryContext(ctx, `SELECT provider_id, model, COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
		`+comparableUsageCostSQL+` FROM metered_usage_ledger WHERE 1=1`+cond+`
		GROUP BY provider_id, model
		ORDER BY SUM(input_tokens) + SUM(output_tokens) DESC, provider_id, model`, args...)
	if err != nil {
		return nil, fmt.Errorf("aggregate usage by model: %w", err)
	}
	defer rows.Close()
	var out []ModelUsage
	for rows.Next() {
		var m ModelUsage
		if err := rows.Scan(&m.ProviderID, &m.Model, &m.InputTokens, &m.OutputTokens, &m.Cost); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// AggregateByDay 按日聚合区间用量（UTC 日界），按日期升序。
func (r *UsageRepo) AggregateByDay(ctx context.Context, from, to time.Time) ([]DayUsage, error) {
	cond, args := usageRangeCond(from, to)
	rows, err := r.db.QueryContext(ctx, `SELECT substr(created_at,1,10), COALESCE(SUM(input_tokens),0), COALESCE(SUM(output_tokens),0),
		`+comparableUsageCostSQL+` FROM metered_usage_ledger WHERE 1=1`+cond+`
		GROUP BY substr(created_at,1,10) ORDER BY substr(created_at,1,10) ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("aggregate usage by day: %w", err)
	}
	defer rows.Close()
	var out []DayUsage
	for rows.Next() {
		var d DayUsage
		if err := rows.Scan(&d.Day, &d.InputTokens, &d.OutputTokens, &d.Cost); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

const (
	knownCurrencyUsageSum   = `COALESCE(SUM(CASE WHEN currency <> '' THEN cost_estimate END),0)`
	knownUsageCurrencyCount = `COUNT(DISTINCT CASE WHEN cost_estimate IS NOT NULL THEN NULLIF(currency,'') END)`
	comparableUsageCostSQL  = `CASE WHEN ` + knownUsageCurrencyCount + ` > 1 THEN 0 ELSE ` + knownCurrencyUsageSum + ` END`
)

// AggregateByConversation 按唯一执行归属聚合全部历史用量，
// 返回用量最高的 limit 个会话（limit<=0 取 10，上限 100）。
// 无法归属（Run 无对应消息）的记录归入空 ConversationID 桶，由上层标注"未关联会话"。
func (r *UsageRepo) AggregateByConversation(ctx context.Context, limit int) ([]ConversationUsage, error) {
	groups, err := r.ConversationUsageGroups(ctx, time.Time{}, time.Time{}, limit)
	if err != nil {
		return nil, fmt.Errorf("aggregate usage by conversation: %w", err)
	}
	out := make([]ConversationUsage, 0, len(groups))
	for _, group := range groups {
		c := ConversationUsage{ConversationID: group.Key, Title: group.Detail}
		if group.Totals.InputTokens != nil {
			c.InputTokens = int(*group.Totals.InputTokens)
		}
		if group.Totals.OutputTokens != nil {
			c.OutputTokens = int(*group.Totals.OutputTokens)
		}
		if len(group.Totals.Costs) == 1 {
			c.Cost = group.Totals.Costs[0].Amount
		}
		out = append(out, c)
	}
	return out, nil
}

// Recent 返回最近 limit 条用量记录（新到旧；limit<=0 取 50，上限 500）。
func (r *UsageRepo) Recent(ctx context.Context, limit int) ([]UsageRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id,run_id,provider_id,model,COALESCE(input_tokens,0),COALESCE(output_tokens,0),
		COALESCE(cost_estimate,0),created_at,state,currency,cost_estimate IS NOT NULL,legacy
		FROM metered_usage_ledger ORDER BY created_at DESC,id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query recent usage: %w", err)
	}
	defer rows.Close()
	var out []UsageRecord
	for rows.Next() {
		var u UsageRecord
		if err := rows.Scan(&u.ID, &u.RunID, &u.ProviderID, &u.Model, &u.InputTokens, &u.OutputTokens,
			&u.CostEstimate, &u.CreatedAt, &u.State, &u.Currency, &u.CostKnown, &u.Legacy); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// usageRangeCond 构造 created_at 区间条件与参数（零值端不设界）；
// created_at 由 Create 统一以 RFC3339 UTC 写入，字典序即时间序。
func usageRangeCond(from, to time.Time) (string, []any) {
	var (
		cond strings.Builder
		args []any
	)
	if !from.IsZero() {
		cond.WriteString(" AND created_at >= ?")
		args = append(args, from)
	}
	if !to.IsZero() {
		cond.WriteString(" AND created_at <= ?")
		args = append(args, to)
	}
	return cond.String(), args
}
