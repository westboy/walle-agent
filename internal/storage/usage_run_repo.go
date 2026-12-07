package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// RunUsageMetricsInput carries Run-level boundary timings into the terminal transaction.
type RunUsageMetricsInput struct {
	StartedAt         time.Time
	TTFTMS, ElapsedMS *int64
}

// RunUsageMetrics combines persisted Run timing and a comparable request sample group.
type RunUsageMetrics struct {
	RunID, ConversationID, Source, Status  string
	StartedAt                              time.Time
	TTFTMS, ElapsedMS                      *int64
	WorkRequests, SpeedSamples             int64
	SampledOutputTokens, SampledDurationMS int64
	SpeedSource, SpeedScope                string
	Totals                                 UsageTotals
}

func resolveMeteringConversation(ctx context.Context, tx *sql.Tx, run *Run) (string, error) {
	var owner string
	var err error
	switch run.Source {
	case RunSourceCompare:
		err = tx.QueryRowContext(ctx, `SELECT m.conversation_id FROM conversations c JOIN messages m ON m.id = c.compare_group_id
			WHERE c.id = ? AND c.archived = 1 AND m.role = 'user'`, run.ConversationID).Scan(&owner)
	case RunSourceSubagent:
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(metering_conversation_id,''),conversation_id) FROM runs WHERE id = ?`, run.ParentRunID).Scan(&owner)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if owner == "" {
		owner = run.ConversationID
	}
	return owner, nil
}

// RecordRunFirstReply persists the first visible Run reply without consulting diagnostics.
func (r *UsageRepo) RecordRunFirstReply(ctx context.Context, runID string, startedAt time.Time, ms int64) (int64, error) {
	if startedAt.IsZero() || ms < 0 {
		return 0, ErrUsageAttemptConflict
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE id = ? AND status = 'running')`, runID).Scan(&active); err != nil {
		return 0, err
	}
	if !active {
		return 0, ErrUsageAttemptConflict
	}
	revision, err := writeRunUsageMetrics(ctx, tx, runID, RunUsageMetricsInput{StartedAt: startedAt, TTFTMS: &ms})
	if err != nil {
		return 0, err
	}
	return revision, tx.Commit()
}

func writeRunUsageMetrics(ctx context.Context, tx *sql.Tx, runID string, input RunUsageMetricsInput) (int64, error) {
	if input.StartedAt.IsZero() || !nonnegativeUsage(input.TTFTMS, input.ElapsedMS) || usageSubsetExceeds(input.TTFTMS, input.ElapsedMS) {
		return 0, ErrUsageAttemptConflict
	}
	var startedAt time.Time
	var ttft, elapsed *int64
	var revision int64
	err := tx.QueryRowContext(ctx, `SELECT started_at,ttft_ms,elapsed_ms,revision FROM run_usage_metrics WHERE run_id = ?`, runID).
		Scan(&startedAt, &ttft, &elapsed, &revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	if err == nil {
		if !startedAt.Equal(input.StartedAt) || differentUsageValue(ttft, input.TTFTMS) || differentUsageValue(elapsed, input.ElapsedMS) ||
			usageSubsetExceeds(ttft, input.ElapsedMS) || usageSubsetExceeds(input.TTFTMS, elapsed) {
			return 0, ErrUsageAttemptConflict
		}
		if (ttft != nil || input.TTFTMS == nil) && (elapsed != nil || input.ElapsedMS == nil) {
			return revision, nil
		}
	}
	revision, err = nextUsageRevision(ctx, tx)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO run_usage_metrics (run_id,started_at,ttft_ms,elapsed_ms,revision) VALUES (?,?,?,?,?)
		ON CONFLICT (run_id) DO UPDATE SET ttft_ms = COALESCE(run_usage_metrics.ttft_ms,excluded.ttft_ms),
		elapsed_ms = COALESCE(run_usage_metrics.elapsed_ms,excluded.elapsed_ms),revision = excluded.revision`,
		runID, input.StartedAt.UTC(), input.TTFTMS, input.ElapsedMS, revision); err != nil {
		return 0, err
	}
	return revision, nil
}

func differentUsageValue(old, next *int64) bool { return old != nil && next != nil && *old != *next }
