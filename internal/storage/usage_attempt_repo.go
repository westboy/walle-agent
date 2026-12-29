package storage

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
)

const (
	UsageAttemptPrepared   = "prepared"
	UsageAttemptDispatched = "dispatched"
	UsageAttemptCompleted  = "completed"
	UsageAttemptFailed     = "failed"
	UsageAttemptCancelled  = "cancelled"
	UsageAttemptUnknown    = "unknown"
	UsageAttemptNotSent    = "not_sent"

	UsagePurposeWork           = "work"
	UsagePurposeHistorySummary = "history_summary"
	UsagePurposeGoalJudge      = "goal_judge"
	UsagePurposeEmbedding      = "embedding"

	UsageBillingAPI          = "api"
	UsageBillingSubscription = "subscription"
)

// ErrUsageAttemptConflict means an attempt does not accept the requested transition or facts.
var ErrUsageAttemptConflict = errors.New("模型请求的计量状态或回执不一致")

// UsageTokenCounts keeps unavailable provider fields distinct from reported zeros.
type UsageTokenCounts struct{ Input, Output, Total, CacheRead, CacheWrite, Reasoning *int64 }

// UsageContextSnapshot contains the counted request characteristics, without request content.
type UsageContextSnapshot struct {
	EstimatedInput, Window, InputLimit, ReservedOutput *int64
	EstimateSource, WindowSource, Compression          string
}

// UsageSpeedSample pairs one measured output scope with its own duration.
type UsageSpeedSample struct {
	OutputTokens, DurationMS int64
	Source, Scope            string
}

// UsagePriceSnapshot is the immutable price basis authorized for one attempt.
type UsagePriceSnapshot struct {
	ProviderID, Currency                      string
	InputPerMillion, OutputPerMillion         float64
	CacheReadPerMillion, CacheWritePerMillion *float64
	UpdatedAt                                 time.Time
}

// BeginUsageAttemptInput is assembled by the actual model-dispatch boundary.
type BeginUsageAttemptInput struct {
	ID, LogicalRequestID, RunID, ProviderID, Model, Purpose, EndpointID string
	StartedAt                                                           time.Time
	Context                                                             UsageContextSnapshot
	BillingKind                                                         string
}

// FinishUsageAttemptInput records verified facts for the same physical attempt.
type FinishUsageAttemptInput struct {
	ID, State                                string
	FinishedAt                               time.Time
	RespondedAt, FirstOutputAt, LastOutputAt *time.Time
	Tokens                                   UsageTokenCounts
	Speed                                    *UsageSpeedSample
}

// UsageAttempt owns one recorded model attempt. These facts never depend on a Run event.
type UsageAttempt struct {
	ID, LogicalRequestID, RunID, ConversationID, OwnerConversationID   string
	ProviderID, Model, EndpointID, Purpose, State, Currency, RunSource string
	BillingKind                                                        string
	Revision                                                           int64
	StartedAt                                                          time.Time
	DispatchedAt, RespondedAt, FinishedAt, FirstOutputAt, LastOutputAt *time.Time
	Context                                                            UsageContextSnapshot
	Tokens                                                             UsageTokenCounts
	Speed                                                              *UsageSpeedSample
	Price                                                              *UsagePriceSnapshot
	CostEstimate                                                       *float64
	Replayed                                                           bool
}

const usageAttemptColumns = `id,logical_request_id,run_id,conversation_id,owner_conversation_id,provider_id,model,endpoint_id,purpose,state,revision,run_source,
	started_at,dispatched_at,responded_at,finished_at,first_output_at,last_output_at,
	estimate_input,context_window,input_limit,reserved_output,estimate_source,window_source,compression,
	input_tokens,output_tokens,provider_total_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,
	speed_output_tokens,speed_duration_ms,speed_source,speed_scope,price_json,currency,cost_estimate,billing_kind`

func scanUsageAttempt(row interface{ Scan(...any) error }) (*UsageAttempt, error) {
	var a UsageAttempt
	var dispatch, response, finished, first, last sql.NullTime
	var sampleTokens, sampleDuration sql.NullInt64
	var sampleSource, sampleScope sql.NullString
	var priceJSON string
	err := row.Scan(&a.ID, &a.LogicalRequestID, &a.RunID, &a.ConversationID, &a.OwnerConversationID, &a.ProviderID, &a.Model, &a.EndpointID,
		&a.Purpose, &a.State, &a.Revision, &a.RunSource, &a.StartedAt, &dispatch, &response, &finished, &first, &last,
		&a.Context.EstimatedInput, &a.Context.Window, &a.Context.InputLimit, &a.Context.ReservedOutput, &a.Context.EstimateSource, &a.Context.WindowSource, &a.Context.Compression,
		&a.Tokens.Input, &a.Tokens.Output, &a.Tokens.Total, &a.Tokens.CacheRead, &a.Tokens.CacheWrite, &a.Tokens.Reasoning,
		&sampleTokens, &sampleDuration, &sampleSource, &sampleScope, &priceJSON, &a.Currency, &a.CostEstimate, &a.BillingKind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.DispatchedAt, a.RespondedAt, a.FinishedAt = usageNullableTime(dispatch), usageNullableTime(response), usageNullableTime(finished)
	a.FirstOutputAt, a.LastOutputAt = usageNullableTime(first), usageNullableTime(last)
	if sampleTokens.Valid && sampleDuration.Valid && sampleSource.Valid && sampleScope.Valid {
		a.Speed = &UsageSpeedSample{OutputTokens: sampleTokens.Int64, DurationMS: sampleDuration.Int64, Source: sampleSource.String, Scope: sampleScope.String}
	}
	if priceJSON != "" {
		var price UsagePriceSnapshot
		if err := json.Unmarshal([]byte(priceJSON), &price); err != nil {
			return nil, err
		}
		a.Price = &price
	}
	return &a, nil
}

func getUsageAttempt(ctx context.Context, q taskQueryer, id string) (*UsageAttempt, error) {
	return scanUsageAttempt(q.QueryRowContext(ctx, `SELECT `+usageAttemptColumns+` FROM model_usage_attempts WHERE id = ?`, id))
}

func usageNullableTime(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	t := value.Time.UTC()
	return &t
}

func usageTime(value time.Time) time.Time {
	if value.IsZero() {
		return time.Now().UTC()
	}
	return value.UTC()
}

func normalizeUsageTime(value *time.Time) *time.Time {
	if value == nil || value.IsZero() {
		return nil
	}
	t := value.UTC()
	return &t
}

func nextUsageRevision(ctx context.Context, tx *sql.Tx) (int64, error) {
	var revision int64
	err := tx.QueryRowContext(ctx, `UPDATE usage_observability_revision SET revision = revision + 1 WHERE singleton = 1 RETURNING revision`).Scan(&revision)
	return revision, err
}

// BeginAttempt commits the real provider/model identity, context and immutable price basis before dispatch.
func (r *UsageRepo) BeginAttempt(ctx context.Context, input BeginUsageAttemptInput) (*UsageAttempt, error) {
	if !validUsageBegin(input) {
		return nil, ErrUsageAttemptConflict
	}
	if input.BillingKind == "" {
		input.BillingKind = UsageBillingAPI
	}
	startedAt := usageTime(input.StartedAt)
	var attempt *UsageAttempt
	err := retryTransientSQLiteWrite(ctx, func() error {
		var err error
		attempt, err = r.beginAttemptOnce(ctx, input, startedAt)
		return err
	})
	if err != nil {
		return nil, err
	}
	return attempt, nil
}

func (r *UsageRepo) beginAttemptOnce(ctx context.Context, input BeginUsageAttemptInput, startedAt time.Time) (*UsageAttempt, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	existing, err := getUsageAttempt(ctx, tx, input.ID)
	if err == nil {
		if existing.LogicalRequestID != input.LogicalRequestID || existing.RunID != input.RunID || existing.ProviderID != input.ProviderID ||
			existing.Model != input.Model || existing.Purpose != input.Purpose || existing.EndpointID != input.EndpointID || existing.BillingKind != input.BillingKind ||
			!reflect.DeepEqual(existing.Context, input.Context) || !input.StartedAt.IsZero() && !existing.StartedAt.Equal(input.StartedAt) {
			return nil, ErrUsageAttemptConflict
		}
		existing.Replayed = true
		return existing, tx.Commit()
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	var conversationID, ownerID, status, source, goalID string
	if err := tx.QueryRowContext(ctx, `SELECT conversation_id,COALESCE(NULLIF(metering_conversation_id,''),conversation_id),status,source,COALESCE(goal_id,'')
		FROM runs WHERE id = ?`, input.RunID).Scan(&conversationID, &ownerID, &status, &source, &goalID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !acceptsUsagePurpose(input.Purpose, status, source, goalID) {
		return nil, ErrUsageAttemptConflict
	}
	var snapshot *UsagePriceSnapshot
	var priceJSON string
	if input.BillingKind == UsageBillingAPI {
		snapshot, priceJSON, err = makeUsagePriceSnapshot(ctx, tx, input.ProviderID, input.Model)
		if err != nil {
			return nil, err
		}
	}
	revision, err := nextUsageRevision(ctx, tx)
	if err != nil {
		return nil, err
	}
	attempt := &UsageAttempt{ID: input.ID, LogicalRequestID: input.LogicalRequestID, RunID: input.RunID, ConversationID: conversationID,
		OwnerConversationID: ownerID, ProviderID: input.ProviderID, Model: input.Model, EndpointID: input.EndpointID, Purpose: input.Purpose,
		State: UsageAttemptPrepared, Revision: revision, RunSource: source, StartedAt: startedAt, Context: input.Context, Price: snapshot, BillingKind: input.BillingKind}
	if snapshot != nil {
		attempt.Currency = snapshot.Currency
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO model_usage_attempts
		(id,logical_request_id,run_id,conversation_id,owner_conversation_id,provider_id,model,endpoint_id,purpose,state,revision,run_source,started_at,
		 estimate_input,context_window,input_limit,reserved_output,estimate_source,window_source,compression,price_json,currency,billing_kind)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, attempt.ID, attempt.LogicalRequestID, attempt.RunID, attempt.ConversationID,
		attempt.OwnerConversationID, attempt.ProviderID, attempt.Model, attempt.EndpointID, attempt.Purpose, attempt.State, attempt.Revision,
		attempt.RunSource, attempt.StartedAt, attempt.Context.EstimatedInput, attempt.Context.Window, attempt.Context.InputLimit, attempt.Context.ReservedOutput,
		attempt.Context.EstimateSource, attempt.Context.WindowSource, attempt.Context.Compression, priceJSON, attempt.Currency, attempt.BillingKind); err != nil {
		return nil, err
	}
	return attempt, tx.Commit()
}

func acceptsUsagePurpose(purpose, status, source, goalID string) bool {
	// 首轮标题是普通对话完成后的会话摘要，不占用主回复的上下文与测速样本。
	if purpose == UsagePurposeHistorySummary && source == RunSourceChat && status == RunDone {
		return true
	}
	if purpose == UsagePurposeGoalJudge {
		return source == RunSourceGoal && goalID != "" && (status == RunRunning || status == RunDone)
	}
	return status == RunRunning
}

func validUsageBegin(input BeginUsageAttemptInput) bool {
	if !isProgressToken(input.ID, 160) || !isProgressToken(input.LogicalRequestID, 160) || strings.TrimSpace(input.RunID) == "" ||
		!safeUsageLabel(input.ProviderID, 160) || !safeUsageLabel(input.Model, 300) {
		return false
	}
	switch input.Purpose {
	case UsagePurposeWork, UsagePurposeHistorySummary, UsagePurposeGoalJudge, UsagePurposeEmbedding:
	default:
		return false
	}
	if input.BillingKind != "" && input.BillingKind != UsageBillingAPI && input.BillingKind != UsageBillingSubscription {
		return false
	}
	if input.EndpointID != "" {
		if decoded, err := hex.DecodeString(input.EndpointID); err != nil || len(decoded) != 32 {
			return false
		}
	}
	context := input.Context
	if !nonnegativeUsage(context.EstimatedInput, context.Window, context.InputLimit, context.ReservedOutput) ||
		context.Window != nil && *context.Window == 0 || context.InputLimit != nil && *context.InputLimit == 0 {
		return false
	}
	return optionalUsageToken(context.EstimateSource) && optionalUsageToken(context.WindowSource) && optionalUsageToken(context.Compression)
}

func safeUsageLabel(value string, limit int) bool {
	return strings.TrimSpace(value) != "" && len(value) <= limit && !strings.ContainsAny(value, "\x00\r\n\t")
}

func optionalUsageToken(value string) bool { return value == "" || isProgressToken(value, 80) }

func nonnegativeUsage(values ...*int64) bool {
	for _, value := range values {
		if value != nil && *value < 0 {
			return false
		}
	}
	return true
}

func makeUsagePriceSnapshot(ctx context.Context, tx *sql.Tx, provider, model string) (*UsagePriceSnapshot, string, error) {
	price, err := findModelPrice(ctx, tx, provider, model)
	if errors.Is(err, ErrNotFound) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	snapshot := &UsagePriceSnapshot{ProviderID: price.ProviderID, Currency: price.Currency, InputPerMillion: price.InputPerMillion,
		OutputPerMillion: price.OutputPerMillion, CacheReadPerMillion: price.CacheReadPerMillion, CacheWritePerMillion: price.CacheWritePerMillion,
		UpdatedAt: price.UpdatedAt}
	data, err := json.Marshal(snapshot)
	return snapshot, string(data), err
}

// MarkAttemptDispatched commits the transition before a network operation may be attempted.
func (r *UsageRepo) MarkAttemptDispatched(ctx context.Context, attemptID string, at time.Time) (*UsageAttempt, error) {
	at = usageTime(at)
	var attempt *UsageAttempt
	err := retryTransientSQLiteWrite(ctx, func() error {
		var err error
		attempt, err = r.markAttemptDispatchedOnce(ctx, attemptID, at)
		return err
	})
	if err != nil {
		return nil, err
	}
	return attempt, nil
}

func (r *UsageRepo) markAttemptDispatchedOnce(ctx context.Context, attemptID string, at time.Time) (*UsageAttempt, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	a, err := getUsageAttempt(ctx, tx, attemptID)
	if err != nil {
		return nil, err
	}
	if a.State == UsageAttemptDispatched {
		a.Replayed = true
		return a, tx.Commit()
	}
	if a.State != UsageAttemptPrepared || at.Before(a.StartedAt) {
		return nil, ErrUsageAttemptConflict
	}
	var status, source, goalID string
	if err := tx.QueryRowContext(ctx, `SELECT status,source,COALESCE(goal_id,'') FROM runs WHERE id = ?`, a.RunID).Scan(&status, &source, &goalID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !acceptsUsagePurpose(a.Purpose, status, source, goalID) {
		return nil, ErrUsageAttemptConflict
	}
	revision, err := nextUsageRevision(ctx, tx)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE model_usage_attempts SET state = ?,dispatched_at = ?,revision = ? WHERE id = ? AND state = ?`,
		UsageAttemptDispatched, at, revision, a.ID, UsageAttemptPrepared); err != nil {
		return nil, err
	}
	a.State, a.DispatchedAt, a.Revision = UsageAttemptDispatched, &at, revision
	return a, tx.Commit()
}

// FinishAttempt commits only the immutable receipt for this attempt; repeat writes do not count twice.
func (r *UsageRepo) FinishAttempt(ctx context.Context, input FinishUsageAttemptInput) (*UsageAttempt, error) {
	if !validUsageFinish(input) {
		return nil, ErrUsageAttemptConflict
	}
	input.FirstOutputAt, input.LastOutputAt = normalizeUsageTime(input.FirstOutputAt), normalizeUsageTime(input.LastOutputAt)
	input.RespondedAt = normalizeUsageTime(input.RespondedAt)
	if input.RespondedAt == nil {
		input.RespondedAt = input.FirstOutputAt
	}
	finishedAt := usageTime(input.FinishedAt)
	var attempt *UsageAttempt
	err := retryTransientSQLiteWrite(ctx, func() error {
		var err error
		attempt, err = r.finishAttemptOnce(ctx, input, finishedAt)
		return err
	})
	if err != nil {
		return nil, err
	}
	return attempt, nil
}

func (r *UsageRepo) finishAttemptOnce(ctx context.Context, input FinishUsageAttemptInput, finishedAt time.Time) (*UsageAttempt, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	a, err := getUsageAttempt(ctx, tx, input.ID)
	if err != nil {
		return nil, err
	}
	if input.RespondedAt == nil && hasUsageTokens(input.Tokens) {
		input.RespondedAt = &finishedAt
		if input.FinishedAt.IsZero() && a.FinishedAt != nil {
			input.RespondedAt = a.FinishedAt
		}
	}
	if a.FinishedAt != nil {
		if !sameFinishedAttempt(a, input) {
			return nil, ErrUsageAttemptConflict
		}
		a.Replayed = true
		return a, tx.Commit()
	}
	if !canFinishUsageAttempt(a, input, finishedAt) {
		return nil, ErrUsageAttemptConflict
	}
	revision, err := nextUsageRevision(ctx, tx)
	if err != nil {
		return nil, err
	}
	var speedTokens, speedDuration, speedSource, speedScope any
	if input.Speed != nil {
		speedTokens, speedDuration, speedSource, speedScope = input.Speed.OutputTokens, input.Speed.DurationMS, input.Speed.Source, input.Speed.Scope
	}
	a.CostEstimate = estimateAttemptCost(a.Price, input.Tokens)
	if _, err := tx.ExecContext(ctx, `UPDATE model_usage_attempts SET state = ?,revision = ?,responded_at = ?,finished_at = ?,
		first_output_at = ?,last_output_at = ?,input_tokens = ?,output_tokens = ?,provider_total_tokens = ?,cache_read_tokens = ?,cache_write_tokens = ?,
		reasoning_tokens = ?,speed_output_tokens = ?,speed_duration_ms = ?,speed_source = ?,speed_scope = ?,cost_estimate = ? WHERE id = ?`,
		input.State, revision, input.RespondedAt, finishedAt, input.FirstOutputAt, input.LastOutputAt, input.Tokens.Input, input.Tokens.Output,
		input.Tokens.Total, input.Tokens.CacheRead, input.Tokens.CacheWrite, input.Tokens.Reasoning, speedTokens, speedDuration, speedSource, speedScope,
		a.CostEstimate, a.ID); err != nil {
		return nil, err
	}
	a.State, a.Revision, a.RespondedAt, a.FinishedAt = input.State, revision, input.RespondedAt, &finishedAt
	a.FirstOutputAt, a.LastOutputAt, a.Tokens, a.Speed = input.FirstOutputAt, input.LastOutputAt, input.Tokens, input.Speed
	return a, tx.Commit()
}

func validUsageFinish(input FinishUsageAttemptInput) bool {
	switch input.State {
	case UsageAttemptCompleted, UsageAttemptFailed, UsageAttemptCancelled, UsageAttemptUnknown, UsageAttemptNotSent:
	default:
		return false
	}
	t := input.Tokens
	if !nonnegativeUsage(t.Input, t.Output, t.Total, t.CacheRead, t.CacheWrite, t.Reasoning) ||
		usageSubsetExceeds(t.CacheRead, t.Input) || usageSubsetExceeds(t.CacheWrite, t.Input) || usageSubsetExceeds(t.Reasoning, t.Output) {
		return false
	}
	if input.Speed != nil && (input.Speed.OutputTokens <= 0 || input.Speed.DurationMS <= 0 || !optionalUsageToken(input.Speed.Source) ||
		input.Speed.Source == "" || !optionalUsageToken(input.Speed.Scope) || input.Speed.Scope == "") {
		return false
	}
	return true
}

func usageSubsetExceeds(subset, total *int64) bool {
	return subset != nil && total != nil && *subset > *total
}

func hasUsageTokens(tokens UsageTokenCounts) bool {
	return tokens.Input != nil || tokens.Output != nil || tokens.Total != nil || tokens.CacheRead != nil || tokens.CacheWrite != nil || tokens.Reasoning != nil
}

func sameFinishedAttempt(a *UsageAttempt, input FinishUsageAttemptInput) bool {
	return a.State == input.State && (input.FinishedAt.IsZero() || a.FinishedAt.Equal(input.FinishedAt)) &&
		reflect.DeepEqual(a.RespondedAt, input.RespondedAt) && reflect.DeepEqual(a.FirstOutputAt, input.FirstOutputAt) &&
		reflect.DeepEqual(a.LastOutputAt, input.LastOutputAt) && reflect.DeepEqual(a.Tokens, input.Tokens) && reflect.DeepEqual(a.Speed, input.Speed)
}

func canFinishUsageAttempt(a *UsageAttempt, input FinishUsageAttemptInput, finishedAt time.Time) bool {
	if a.State != UsageAttemptDispatched && (a.State != UsageAttemptPrepared || input.State != UsageAttemptNotSent) {
		return false
	}
	if input.State == UsageAttemptNotSent && (input.RespondedAt != nil || input.FirstOutputAt != nil || input.LastOutputAt != nil || hasUsageTokens(input.Tokens) || input.Speed != nil) {
		return false
	}
	started := a.StartedAt
	if a.DispatchedAt != nil {
		started = *a.DispatchedAt
	}
	if finishedAt.Before(started) || input.FirstOutputAt != nil && input.LastOutputAt != nil && input.LastOutputAt.Before(*input.FirstOutputAt) {
		return false
	}
	for _, timestamp := range []*time.Time{input.RespondedAt, input.FirstOutputAt, input.LastOutputAt} {
		if timestamp != nil && (timestamp.Before(started) || timestamp.After(finishedAt)) {
			return false
		}
	}
	return true
}

func estimateAttemptCost(price *UsagePriceSnapshot, usage UsageTokenCounts) *float64 {
	if price == nil || price.Currency == "" || usage.Input == nil || usage.Output == nil {
		return nil
	}
	uncached := *usage.Input
	cost := float64(*usage.Output) * price.OutputPerMillion
	for _, cache := range []struct {
		tokens *int64
		rate   *float64
	}{{usage.CacheRead, price.CacheReadPerMillion}, {usage.CacheWrite, price.CacheWritePerMillion}} {
		if cache.rate == nil {
			if cache.tokens != nil && *cache.tokens > 0 {
				return nil
			}
			continue
		}
		if cache.tokens == nil || *cache.tokens > uncached {
			return nil
		}
		uncached -= *cache.tokens
		cost += float64(*cache.tokens) * *cache.rate
	}
	cost = (cost + float64(uncached)*price.InputPerMillion) / 1e6
	if !validRate(cost) {
		return nil
	}
	return &cost
}

func recoverUsageAttempts(ctx context.Context, tx *sql.Tx) (int64, error) {
	var count int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM model_usage_attempts WHERE state IN ('prepared','dispatched')`).Scan(&count); err != nil || count == 0 {
		return 0, err
	}
	revision, err := nextUsageRevision(ctx, tx)
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `UPDATE model_usage_attempts SET state = CASE WHEN state = 'prepared' THEN 'not_sent' ELSE 'unknown' END,
		finished_at = ?,revision = ? WHERE state IN ('prepared','dispatched')`, time.Now().UTC(), revision)
	if err != nil {
		return 0, fmt.Errorf("recover usage attempts: %w", err)
	}
	return result.RowsAffected()
}

// RecoverInterrupted may be repeated by the database owner after recovering Runs.
func (r *UsageRepo) RecoverInterrupted(ctx context.Context) (int64, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n, err := recoverUsageAttempts(ctx, tx)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}
