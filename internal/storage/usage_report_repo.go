package storage

import (
	"context"
	"database/sql"
	"time"
)

// UsageReportGroup identifies a model, UTC day or execution-owner group.
type UsageReportGroup struct {
	Key, Detail string
	Totals      UsageTotals
}

// UsageReport contains all aggregates from one SQLite read snapshot and date range.
type UsageReport struct {
	Totals                         UsageTotals
	ByModel, ByDay, ByConversation []UsageReportGroup
}

type usageGroupSpec struct {
	first, second, join, order string
}

const usageTokenOrder = `SUM(COALESCE(l.input_tokens,0)+COALESCE(l.output_tokens,0)) DESC,1,2`

var (
	modelUsageGroup = usageGroupSpec{first: `l.provider_id`, second: `l.model`, order: usageTokenOrder}
	dayUsageGroup   = usageGroupSpec{first: `substr(l.created_at,1,10)`, second: `''`, order: `1,2`}
	ownerUsageGroup = usageGroupSpec{first: `COALESCE(c.id,'')`, second: `COALESCE(c.title,'未关联会话')`,
		join: ` LEFT JOIN conversations c ON c.id = l.owner_conversation_id`, order: usageTokenOrder}
)

// GetUsageReport returns a UTC half-open report, including date-filtered execution owners.
func (r *UsageRepo) GetUsageReport(ctx context.Context, from, toExclusive time.Time, conversationLimit int) (*UsageReport, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	filter := buildUsageInterval(from, toExclusive)
	view := &UsageReport{}
	view.Totals, err = readUsageTotals(ctx, tx, filter)
	if err != nil {
		return nil, err
	}
	view.ByModel, err = readUsageGroups(ctx, tx, filter, modelUsageGroup, 0)
	if err != nil {
		return nil, err
	}
	view.ByDay, err = readUsageGroups(ctx, tx, filter, dayUsageGroup, 0)
	if err != nil {
		return nil, err
	}
	view.ByConversation, err = readUsageGroups(ctx, tx, filter, ownerUsageGroup, clampUsageConversationLimit(conversationLimit))
	if err != nil {
		return nil, err
	}
	return view, tx.Commit()
}

// ConversationUsageGroups supports the previously unfiltered TopN entry point as well as dated requests.
func (r *UsageRepo) ConversationUsageGroups(ctx context.Context, from, toExclusive time.Time, limit int) ([]UsageReportGroup, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	groups, err := readUsageGroups(ctx, tx, buildUsageInterval(from, toExclusive), ownerUsageGroup, clampUsageConversationLimit(limit))
	if err != nil {
		return nil, err
	}
	return groups, tx.Commit()
}

func clampUsageConversationLimit(limit int) int {
	if limit <= 0 {
		return 10
	}
	return min(limit, 100)
}

func readUsageGroups(ctx context.Context, q taskQueryer, filter usageSQLFilter, spec usageGroupSpec, limit int) ([]UsageReportGroup, error) {
	columns := spec.first + `,` + spec.second
	source := ` FROM metered_usage_ledger l` + spec.join + ` WHERE ` + filter.where
	query := `SELECT ` + columns + `,` + usageTotalColumns + source + ` GROUP BY 1,2 ORDER BY ` + spec.order
	args := filter.args
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(append([]any(nil), filter.args...), limit)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []UsageReportGroup{}
	positions := map[[2]string]int{}
	for rows.Next() {
		var group UsageReportGroup
		totals, err := scanUsageTotals(rows, &group.Key, &group.Detail)
		if err != nil {
			return nil, err
		}
		group.Totals = totals
		positions[[2]string{group.Key, group.Detail}] = len(groups)
		groups = append(groups, group)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(groups) == 0 {
		return groups, nil
	}
	costs, err := q.QueryContext(ctx, `SELECT `+columns+`,l.currency,SUM(l.cost_estimate)`+source+
		` AND l.currency <> '' AND l.cost_estimate IS NOT NULL GROUP BY 1,2,3 ORDER BY 1,2,3`, filter.args...)
	if err != nil {
		return nil, err
	}
	defer costs.Close()
	for costs.Next() {
		var key [2]string
		var cost UsageCurrencyTotal
		if err := costs.Scan(&key[0], &key[1], &cost.Currency, &cost.Amount); err != nil {
			return nil, err
		}
		if index, exists := positions[key]; exists {
			groups[index].Totals.Costs = append(groups[index].Totals.Costs, cost)
		}
	}
	return groups, costs.Err()
}
