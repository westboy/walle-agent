package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// UsageCurrencyTotal is an estimated subtotal in its original currency.
type UsageCurrencyTotal struct {
	Currency string
	Amount   float64
}

// UsageTotals counts only known values and describes the coverage of the totals.
type UsageTotals struct {
	InputTokens, OutputTokens, TotalTokens, CacheReadTokens, CacheWriteTokens, ReasoningTokens *int64
	CacheComparableInput, CacheComparableRead                                                  int64
	RecordedRequests, IncompleteRequests, LegacyRecords, UnpricedRequests                      int64
	SubscriptionRequests                                                                       int64
	Costs                                                                                      []UsageCurrencyTotal
	LegacyCostUnknownCurrency                                                                  float64
	LegacyCostUnknownCurrencyRecords                                                           int64
}

// ConversationObservability is one durable, consistently read snapshot.
type ConversationObservability struct {
	ConversationID          string
	Revision                int64
	Totals                  UsageTotals
	Run                     *RunUsageMetrics
	Context, LatestResponse *UsageAttempt
	Sources                 []UsageSourceTotal
}

// UsageSourceTotal explains the unique metering owner's request mix by actual model and purpose.
type UsageSourceTotal struct {
	Source, Purpose, ProviderID, Model string
	RecordedRequests                   int64
	InputTokens, OutputTokens          *int64
}

type usageSQLFilter struct {
	where string
	args  []any
}

const usageTotalColumns = `SUM(l.input_tokens),SUM(l.output_tokens),
	SUM(CASE WHEN l.input_tokens IS NOT NULL OR l.output_tokens IS NOT NULL THEN COALESCE(l.input_tokens,0)+COALESCE(l.output_tokens,0) END),
	SUM(l.cache_read_tokens),SUM(l.cache_write_tokens),SUM(l.reasoning_tokens),
	COALESCE(SUM(CASE WHEN l.input_tokens > 0 AND l.cache_read_tokens BETWEEN 0 AND l.input_tokens THEN l.input_tokens ELSE 0 END),0),
	COALESCE(SUM(CASE WHEN l.input_tokens > 0 AND l.cache_read_tokens BETWEEN 0 AND l.input_tokens THEN l.cache_read_tokens ELSE 0 END),0),
	COUNT(CASE WHEN l.legacy = 0 AND l.state NOT IN ('prepared','not_sent') THEN 1 END),
	COUNT(CASE WHEN l.legacy = 0 AND l.state NOT IN ('prepared','not_sent') AND (l.input_tokens IS NULL OR l.output_tokens IS NULL) THEN 1 END),
	COUNT(CASE WHEN l.legacy = 1 THEN 1 END),
	COUNT(CASE WHEN l.billing_kind = 'api' AND (l.input_tokens IS NOT NULL OR l.output_tokens IS NOT NULL) AND (l.cost_estimate IS NULL OR l.currency = '') THEN 1 END),
	COUNT(CASE WHEN l.billing_kind = 'subscription' AND l.state NOT IN ('prepared','not_sent') THEN 1 END),
	CASE WHEN COUNT(CASE WHEN l.legacy = 1 AND l.currency = '' AND l.cost_estimate IS NOT NULL THEN 1 END) = 1
		THEN COALESCE(MAX(CASE WHEN l.legacy = 1 AND l.currency = '' THEN l.cost_estimate END),0) ELSE 0 END,
	COUNT(CASE WHEN l.legacy = 1 AND l.currency = '' AND l.cost_estimate IS NOT NULL THEN 1 END)`

func scanUsageTotals(row interface{ Scan(...any) error }, keys ...any) (UsageTotals, error) {
	totals := UsageTotals{Costs: []UsageCurrencyTotal{}}
	err := row.Scan(append(keys, &totals.InputTokens, &totals.OutputTokens, &totals.TotalTokens, &totals.CacheReadTokens,
		&totals.CacheWriteTokens, &totals.ReasoningTokens, &totals.CacheComparableInput, &totals.CacheComparableRead, &totals.RecordedRequests,
		&totals.IncompleteRequests, &totals.LegacyRecords, &totals.UnpricedRequests, &totals.SubscriptionRequests,
		&totals.LegacyCostUnknownCurrency, &totals.LegacyCostUnknownCurrencyRecords)...)
	return totals, err
}

func readUsageTotals(ctx context.Context, q taskQueryer, filter usageSQLFilter) (UsageTotals, error) {
	totals, err := scanUsageTotals(q.QueryRowContext(ctx, `SELECT `+usageTotalColumns+` FROM metered_usage_ledger l WHERE `+filter.where, filter.args...))
	if err != nil {
		return totals, err
	}
	rows, err := q.QueryContext(ctx, `SELECT l.currency,SUM(l.cost_estimate) FROM metered_usage_ledger l WHERE `+filter.where+
		` AND l.currency <> '' AND l.cost_estimate IS NOT NULL GROUP BY l.currency ORDER BY l.currency`, filter.args...)
	if err != nil {
		return totals, err
	}
	defer rows.Close()
	for rows.Next() {
		var cost UsageCurrencyTotal
		if err := rows.Scan(&cost.Currency, &cost.Amount); err != nil {
			return totals, err
		}
		totals.Costs = append(totals.Costs, cost)
	}
	return totals, rows.Err()
}

const userVisibleUsageRun = `r.source NOT IN ('compare','subagent','task','goal_criteria') AND COALESCE(r.parent_run_id,'') = ''
	AND NOT ` + internalGoalCriteriaRunSQL

func readUsageRevision(ctx context.Context, q taskQueryer) (int64, error) {
	var revision int64
	err := q.QueryRowContext(ctx, `SELECT revision FROM usage_observability_revision WHERE singleton = 1`).Scan(&revision)
	return revision, err
}

// GetConversationObservability reads totals, eligible Run and recent requests under the same snapshot.
func (r *UsageRepo) GetConversationObservability(ctx context.Context, conversationID, runID string) (*ConversationObservability, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE id = ? AND archived = 0)`, conversationID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	view := &ConversationObservability{ConversationID: conversationID}
	view.Revision, err = readUsageRevision(ctx, tx)
	if err != nil {
		return nil, err
	}
	view.Totals, err = readUsageTotals(ctx, tx, usageSQLFilter{where: `l.owner_conversation_id = ?`, args: []any{conversationID}})
	if err != nil {
		return nil, err
	}
	view.Sources, err = readUsageSources(ctx, tx, conversationID)
	if err != nil {
		return nil, err
	}
	view.Run, err = readVisibleUsageRun(ctx, tx, conversationID, runID)
	if err != nil {
		return nil, err
	}
	if view.Run != nil {
		view.Context, err = optionalUsageAttempt(tx.QueryRowContext(ctx, `SELECT `+usageAttemptColumns+` FROM model_usage_attempts
			WHERE run_id = ? AND purpose = 'work' AND conversation_id = ? ORDER BY started_at DESC,rowid DESC LIMIT 1`, view.Run.RunID, conversationID))
		if err != nil {
			return nil, err
		}
	}
	if view.Context == nil && runID == "" {
		view.Context, err = optionalUsageAttempt(tx.QueryRowContext(ctx, `SELECT `+usageAttemptColumns+` FROM model_usage_attempts a
			WHERE a.owner_conversation_id = ? AND a.conversation_id = ? AND a.purpose = 'work'
			AND EXISTS (SELECT 1 FROM runs r WHERE r.id = a.run_id AND r.conversation_id = a.conversation_id AND `+userVisibleUsageRun+`)
			ORDER BY a.started_at DESC,a.rowid DESC LIMIT 1`, conversationID, conversationID))
		if err != nil {
			return nil, err
		}
	}
	view.LatestResponse, err = optionalUsageAttempt(tx.QueryRowContext(ctx, `SELECT `+usageAttemptColumns+` FROM model_usage_attempts a
		WHERE a.owner_conversation_id = ? AND a.conversation_id = ? AND a.purpose = 'work' AND a.responded_at IS NOT NULL
		AND EXISTS (SELECT 1 FROM runs r WHERE r.id = a.run_id AND r.conversation_id = a.conversation_id AND `+userVisibleUsageRun+`)
		ORDER BY a.responded_at DESC,a.rowid DESC LIMIT 1`, conversationID, conversationID))
	if err != nil {
		return nil, err
	}
	return view, tx.Commit()
}

func readUsageSources(ctx context.Context, tx *sql.Tx, conversationID string) ([]UsageSourceTotal, error) {
	rows, err := tx.QueryContext(ctx, `SELECT l.run_source,l.purpose,l.provider_id,l.model,
		COUNT(CASE WHEN l.legacy = 0 AND l.state NOT IN ('prepared','not_sent') THEN 1 END),SUM(l.input_tokens),SUM(l.output_tokens)
		FROM metered_usage_ledger l WHERE l.owner_conversation_id = ? GROUP BY 1,2,3,4 ORDER BY 1,2,3,4`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []UsageSourceTotal{}
	for rows.Next() {
		var source UsageSourceTotal
		if err := rows.Scan(&source.Source, &source.Purpose, &source.ProviderID, &source.Model, &source.RecordedRequests,
			&source.InputTokens, &source.OutputTokens); err != nil {
			return nil, err
		}
		result = append(result, source)
	}
	return result, rows.Err()
}

func optionalUsageAttempt(row *sql.Row) (*UsageAttempt, error) {
	attempt, err := scanUsageAttempt(row)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return attempt, err
}

func readVisibleUsageRun(ctx context.Context, q taskQueryer, conversationID, selectedRunID string) (*RunUsageMetrics, error) {
	metrics := &RunUsageMetrics{}
	var measuredStart, claimedAt sql.NullTime
	var createdAt time.Time
	err := q.QueryRowContext(ctx, `SELECT r.id,r.conversation_id,r.source,r.status,m.started_at,r.claimed_at,r.created_at,m.ttft_ms,m.elapsed_ms
		FROM runs r LEFT JOIN run_usage_metrics m ON m.run_id = r.id
		WHERE r.conversation_id = ? AND COALESCE(NULLIF(r.metering_conversation_id,''),r.conversation_id) = ?
		AND (? = '' OR r.id = ?) AND `+userVisibleUsageRun+` ORDER BY r.created_at DESC,r.rowid DESC LIMIT 1`,
		conversationID, conversationID, selectedRunID, selectedRunID).Scan(&metrics.RunID, &metrics.ConversationID, &metrics.Source, &metrics.Status,
		&measuredStart, &claimedAt, &createdAt, &metrics.TTFTMS, &metrics.ElapsedMS)
	if errors.Is(err, sql.ErrNoRows) {
		if selectedRunID != "" {
			return nil, ErrNotFound
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	metrics.StartedAt = createdAt
	if claimedAt.Valid {
		metrics.StartedAt = claimedAt.Time
	}
	if measuredStart.Valid {
		metrics.StartedAt = measuredStart.Time
	}
	metrics.Totals, err = readUsageTotals(ctx, q, usageSQLFilter{where: `l.run_id = ? AND l.purpose IN ('work','legacy')`, args: []any{metrics.RunID}})
	if err != nil {
		return nil, err
	}
	metrics.WorkRequests = metrics.Totals.RecordedRequests
	err = q.QueryRowContext(ctx, `SELECT speed_source,speed_scope,COUNT(*),SUM(speed_output_tokens),SUM(speed_duration_ms)
		FROM model_usage_attempts WHERE run_id = ? AND purpose = 'work' AND speed_output_tokens > 0 AND speed_duration_ms > 0
		GROUP BY speed_source,speed_scope ORDER BY CASE WHEN speed_source LIKE 'provider%' THEN 0 ELSE 1 END,
		COUNT(*) DESC,speed_source,speed_scope LIMIT 1`, metrics.RunID).Scan(&metrics.SpeedSource, &metrics.SpeedScope, &metrics.SpeedSamples,
		&metrics.SampledOutputTokens, &metrics.SampledDurationMS)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return metrics, nil
}

// ListConversationRequests returns recent actual attempts for their one metering owner.
func (r *UsageRepo) ListConversationRequests(ctx context.Context, conversationID string, limit, offset int) ([]UsageAttempt, error) {
	if limit <= 0 || limit > 200 || offset < 0 {
		return nil, ErrUsageAttemptConflict
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+usageAttemptColumns+` FROM model_usage_attempts a WHERE owner_conversation_id = ?
		AND EXISTS (SELECT 1 FROM conversations c WHERE c.id = a.owner_conversation_id AND c.archived = 0)
		ORDER BY started_at DESC,rowid DESC LIMIT ? OFFSET ?`, conversationID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UsageAttempt{}
	for rows.Next() {
		a, err := scanUsageAttempt(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func buildUsageInterval(from, toExclusive time.Time) usageSQLFilter {
	filter := usageSQLFilter{where: `1 = 1`}
	if !from.IsZero() {
		filter.where += ` AND l.created_at >= ?`
		filter.args = append(filter.args, from.UTC())
	}
	if !toExclusive.IsZero() {
		filter.where += ` AND l.created_at < ?`
		filter.args = append(filter.args, toExclusive.UTC())
	}
	return filter
}
