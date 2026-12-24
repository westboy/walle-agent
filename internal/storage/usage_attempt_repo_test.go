package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func usagePtr[T any](value T) *T { return &value }

func usageFixtureConversation(t *testing.T, db *DB, conversation Conversation) Conversation {
	t.Helper()
	if err := NewConversationRepo(db).Create(t.Context(), &conversation); err != nil {
		t.Fatal(err)
	}
	return conversation
}

func usageFixtureRun(t *testing.T, db *DB, input PrepareRunInput) *Run {
	t.Helper()
	input.Content = "计量测试提示"
	prepared, err := NewRunRepo(db, testTaskPolicy()).Prepare(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	return prepared.Run
}

func registerUsageFixtureAttempt(t *testing.T, repo *UsageRepo, runID, key, purpose string, start time.Time, tokens UsageTokenCounts, speed *UsageSpeedSample) *UsageAttempt {
	t.Helper()
	input := BeginUsageAttemptInput{ID: key, LogicalRequestID: "logical-" + key, RunID: runID,
		ProviderID: "fixture", Model: "fixture-model", Purpose: purpose, StartedAt: start}
	if _, err := repo.BeginAttempt(t.Context(), input); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.MarkAttemptDispatched(t.Context(), key, start); err != nil {
		t.Fatal(err)
	}
	end := start.Add(12 * time.Second)
	receipt, err := repo.FinishAttempt(t.Context(), FinishUsageAttemptInput{ID: key, State: UsageAttemptCompleted, FinishedAt: end,
		RespondedAt: usagePtr(start.Add(time.Second)), Tokens: tokens, Speed: speed})
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestUsageAttemptIdempotenceNullablePriceAndDistinctAttempts(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	conversation := usageFixtureConversation(t, db, Conversation{Title: "幂等计量"})
	run := usageFixtureRun(t, db, PrepareRunInput{ConversationID: conversation.ID})
	prices, usage := NewPriceRepo(db), NewUsageRepo(db)
	price := ModelPrice{ProviderID: "p", Model: "m", Currency: "USD", InputPerMillion: 10, OutputPerMillion: 20,
		CacheReadPerMillion: usagePtr(2.0), CacheWritePerMillion: usagePtr(4.0)}
	if err := prices.Set(ctx, &price); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC()
	begin := BeginUsageAttemptInput{ID: "actual-1", LogicalRequestID: "logical", RunID: run.ID, ProviderID: "p", Model: "m", Purpose: UsagePurposeWork,
		EndpointID: strings.Repeat("a", 64), StartedAt: start, Context: UsageContextSnapshot{EstimatedInput: usagePtr(int64(900_000)), Window: usagePtr(int64(2_000_000)), WindowSource: "configured"}}
	started, err := usage.BeginAttempt(ctx, begin)
	if err != nil || started.State != UsageAttemptPrepared || started.Price.Currency != "USD" {
		t.Fatalf("begin: %+v %v", started, err)
	}
	if replay, err := usage.BeginAttempt(ctx, begin); err != nil || !replay.Replayed || replay.Revision != started.Revision {
		t.Fatalf("begin replay: %+v %v", replay, err)
	}
	beginChanged := begin
	beginChanged.Model = "different"
	if _, err := usage.BeginAttempt(ctx, beginChanged); !errors.Is(err, ErrUsageAttemptConflict) {
		t.Fatalf("reused attempt identity accepted different model: %v", err)
	}
	price.Currency, price.InputPerMillion = "CNY", 400
	if err := prices.Set(ctx, &price); err != nil {
		t.Fatal(err)
	}
	dispatched, err := usage.MarkAttemptDispatched(ctx, started.ID, start)
	if err != nil || dispatched.State != UsageAttemptDispatched || dispatched.Revision <= started.Revision {
		t.Fatalf("dispatch: %+v %v", dispatched, err)
	}
	if replay, err := usage.MarkAttemptDispatched(ctx, started.ID, start); err != nil || !replay.Replayed || replay.Revision != dispatched.Revision {
		t.Fatalf("dispatch replay: %+v %v", replay, err)
	}
	receipt := FinishUsageAttemptInput{ID: started.ID, State: UsageAttemptCompleted, FinishedAt: start.Add(time.Second), Tokens: UsageTokenCounts{
		Input: usagePtr(int64(1_000_000)), Output: usagePtr(int64(1_000_000)), Total: usagePtr(int64(2_010_000)),
		CacheRead: usagePtr(int64(600_000)), CacheWrite: usagePtr(int64(100_000)),
	}}
	finished, err := usage.FinishAttempt(ctx, receipt)
	// 300k uncached at 10, 600k read at 2, 100k write at 4, and 1M output at 20.
	if err != nil || finished.Currency != "USD" || finished.CostEstimate == nil || *finished.CostEstimate != 24.6 || finished.Tokens.Reasoning != nil {
		t.Fatalf("immutable tariff or nullable fields lost: %+v %v", finished, err)
	}
	if replay, err := usage.FinishAttempt(ctx, receipt); err != nil || !replay.Replayed || replay.Revision != finished.Revision {
		t.Fatalf("finish replay: %+v %v", replay, err)
	}
	receipt.Tokens.CacheRead = usagePtr(int64(1))
	if _, err := usage.FinishAttempt(ctx, receipt); !errors.Is(err, ErrUsageAttemptConflict) {
		t.Fatalf("terminal attempt overwritten: %v", err)
	}
	begin.ID = "actual-2"
	if _, err := usage.BeginAttempt(ctx, begin); err != nil {
		t.Fatal(err)
	}
	if _, err := usage.MarkAttemptDispatched(ctx, begin.ID, start); err != nil {
		t.Fatal(err)
	}
	second, err := usage.FinishAttempt(ctx, FinishUsageAttemptInput{ID: begin.ID, State: UsageAttemptCompleted, FinishedAt: start.Add(time.Second),
		Tokens: UsageTokenCounts{Input: usagePtr(int64(0)), Output: usagePtr(int64(0)), CacheRead: nil}})
	if err != nil || second.Currency != "CNY" || second.Tokens.Input == nil || *second.Tokens.Input != 0 || second.Tokens.CacheRead != nil || second.CostEstimate != nil {
		t.Fatalf("known zero or unknown cache write became an estimate: %+v %v", second, err)
	}
	view, err := usage.GetConversationObservability(ctx, conversation.ID, run.ID)
	if err != nil || view.Totals.RecordedRequests != 2 || view.Totals.UnpricedRequests != 1 || *view.Totals.TotalTokens != 2_000_000 ||
		view.Totals.CacheComparableInput != 1_000_000 || view.Totals.CacheComparableRead != 600_000 || len(view.Totals.Costs) != 1 {
		t.Fatalf("attempt ledger counted incompatible detail or duplicates: %+v %v", view, err)
	}
}

func TestUsageObservabilityGroupsOneOwnerAndKeepsComparableRunSamples(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	usage := NewUsageRepo(db)
	conversation := usageFixtureConversation(t, db, Conversation{Title: "主会话"})
	other := usageFixtureConversation(t, db, Conversation{Title: "无关会话"})
	prompt := &Message{ConversationID: conversation.ID, Role: RoleUser, Status: StatusDone}
	if err := NewMessageRepo(db).Create(ctx, prompt); err != nil {
		t.Fatal(err)
	}
	shadow := usageFixtureConversation(t, db, Conversation{Title: "对比", Archived: true, CompareGroupID: prompt.ID})
	shadowRun := usageFixtureRun(t, db, PrepareRunInput{ConversationID: shadow.ID, Source: RunSourceCompare})
	childRun := usageFixtureRun(t, db, PrepareRunInput{ConversationID: other.ID, Source: RunSourceSubagent, ParentRunID: shadowRun.ID})
	workRun := usageFixtureRun(t, db, PrepareRunInput{ConversationID: conversation.ID, Source: RunSourceChat})
	start := time.Now().UTC()
	shadowAttempt := registerUsageFixtureAttempt(t, usage, shadowRun.ID, "contrast", UsagePurposeWork, start, UsageTokenCounts{Input: usagePtr(int64(12)), Output: usagePtr(int64(6))}, nil)
	child := registerUsageFixtureAttempt(t, usage, childRun.ID, "child", UsagePurposeWork, start, UsageTokenCounts{Input: usagePtr(int64(5)), Output: usagePtr(int64(2))}, nil)
	if shadowAttempt.OwnerConversationID != conversation.ID || child.OwnerConversationID != conversation.ID || child.ConversationID != other.ID {
		t.Fatalf("incorrect execution owner resolution: %+v / %+v", shadowAttempt, child)
	}
	registerUsageFixtureAttempt(t, usage, workRun.ID, "slow-work", UsagePurposeWork, start, UsageTokenCounts{Input: usagePtr(int64(10)), Output: usagePtr(int64(600))},
		&UsageSpeedSample{OutputTokens: 600, DurationMS: 6000, Source: "provider", Scope: "output"})
	registerUsageFixtureAttempt(t, usage, workRun.ID, "fast-work", UsagePurposeWork, start.Add(time.Second), UsageTokenCounts{Input: usagePtr(int64(20)), Output: usagePtr(int64(200))},
		&UsageSpeedSample{OutputTokens: 200, DurationMS: 4000, Source: "provider", Scope: "output"})
	registerUsageFixtureAttempt(t, usage, workRun.ID, "compaction", UsagePurposeHistorySummary, start.Add(2*time.Second), UsageTokenCounts{Input: usagePtr(int64(30)), Output: usagePtr(int64(15))},
		&UsageSpeedSample{OutputTokens: 15, DurationMS: 100, Source: "stream", Scope: "text"})
	if _, err := usage.RecordRunFirstReply(ctx, workRun.ID, start, 1200); err != nil {
		t.Fatal(err)
	}
	var finalRevision int64
	if err := NewRunRepo(db, testTaskPolicy()).Finish(ctx, FinishRunInput{RunID: workRun.ID, ConversationID: conversation.ID, AssistantMessageID: workRun.AssistantMessageID,
		MessageStatus: StatusDone, UsageMetrics: &RunUsageMetricsInput{StartedAt: start, ElapsedMS: usagePtr(int64(25_000))}, UsageMetricsRevision: &finalRevision}); err != nil {
		t.Fatal(err)
	}
	view, err := usage.GetConversationObservability(ctx, conversation.ID, workRun.ID)
	if err != nil || view.Revision != finalRevision || view.Run.Status != RunDone || *view.Run.TTFTMS != 1200 || *view.Run.ElapsedMS != 25_000 ||
		view.Run.WorkRequests != 2 || view.Run.SpeedSamples != 2 || view.Run.SampledOutputTokens != 800 || view.Run.SampledDurationMS != 10_000 {
		t.Fatalf("invalid Run sample selection: %+v, %v", view, err)
	}
	if view.Context.ID != "fast-work" || view.LatestResponse.ID != "fast-work" || len(view.Sources) != 4 || view.Totals.RecordedRequests != 5 {
		t.Fatalf("auxiliary/derived calls leaked into visible latest or attribution: %+v", view)
	}
	if _, err := usage.GetConversationObservability(ctx, conversation.ID, shadowRun.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("shared billing owner granted another conversation's explicit Run: %v", err)
	}
	if err := NewMessageRepo(db).Create(ctx, &Message{ConversationID: conversation.ID, Role: RoleAssistant, Status: StatusDone, RunID: shadowRun.ID}); err != nil {
		t.Fatal(err)
	}
	if err := usage.Create(ctx, &UsageRecord{RunID: shadowRun.ID, ProviderID: "fixture", Model: "fixture-model", InputTokens: 10_000, CreatedAt: start}); err != nil {
		t.Fatal(err)
	}
	newRun := usageFixtureRun(t, db, PrepareRunInput{ConversationID: conversation.ID, Source: RunSourceChat})
	latest, err := usage.GetConversationObservability(ctx, conversation.ID, "")
	if err != nil || latest.Run.RunID != newRun.ID || latest.Context.ID != "fast-work" || latest.Totals.LegacyRecords != 0 || *latest.Totals.InputTokens != 77 {
		t.Fatalf("context fallback or cutover/adoption duplicate: %+v, %v", latest, err)
	}
	selected, err := usage.GetConversationObservability(ctx, conversation.ID, newRun.ID)
	if err != nil || selected.Context != nil || selected.LatestResponse.ID != "fast-work" {
		t.Fatalf("explicit Run context crossed its request boundary: %+v, %v", selected, err)
	}
}

func TestUsageObservabilityHidesInternalGoalCriteriaRuns(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	usage := NewUsageRepo(db)
	conversation := usageFixtureConversation(t, db, Conversation{Title: "目标会话"})
	visible := usageFixtureRun(t, db, PrepareRunInput{ConversationID: conversation.ID, Source: RunSourceChat, PresetID: "standard"})
	start := time.Now().UTC()
	registerUsageFixtureAttempt(t, usage, visible.ID, "visible-work", UsagePurposeWork, start, UsageTokenCounts{Input: usagePtr(int64(10)), Output: usagePtr(int64(5))}, nil)
	internalRuns := []*Run{
		usageFixtureRun(t, db, PrepareRunInput{ConversationID: conversation.ID, Source: RunSourceGoalCriteria, PresetID: "goal-criteria"}),
		usageFixtureRun(t, db, PrepareRunInput{ConversationID: conversation.ID, Source: RunSourcePlanGeneration, PresetID: "goal-criteria"}),
	}
	for i, run := range internalRuns {
		registerUsageFixtureAttempt(t, usage, run.ID, fmt.Sprintf("internal-work-%d", i), UsagePurposeWork, start.Add(time.Duration(i+1)*time.Second), UsageTokenCounts{Input: usagePtr(int64(20)), Output: usagePtr(int64(10))}, nil)
	}
	view, err := usage.GetConversationObservability(ctx, conversation.ID, "")
	if err != nil || view.Run == nil || view.Run.RunID != visible.ID || view.Context == nil || view.Context.ID != "visible-work" || view.LatestResponse == nil || view.LatestResponse.ID != "visible-work" {
		t.Fatalf("internal criterion run became visible metrics: %+v, %v", view, err)
	}
	for _, run := range internalRuns {
		if _, err := usage.GetConversationObservability(ctx, conversation.ID, run.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("explicit internal run %s was readable: %v", run.ID, err)
		}
	}
}

func TestUsageAttemptRecoversPreparedAndMaybeSentWithoutInventingUsage(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	conversation := usageFixtureConversation(t, db, Conversation{Title: "恢复请求"})
	r := NewRunRepo(db, testTaskPolicy())
	run := usageFixtureRun(t, db, PrepareRunInput{ConversationID: conversation.ID})
	usage := NewUsageRepo(db)
	start := time.Now().UTC()
	for _, key := range []string{"prepared-before-crash", "dispatched-before-crash"} {
		if _, err := usage.BeginAttempt(ctx, BeginUsageAttemptInput{ID: key, LogicalRequestID: key, RunID: run.ID, ProviderID: "p", Model: "m", Purpose: UsagePurposeWork, StartedAt: start}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := usage.MarkAttemptDispatched(ctx, "dispatched-before-crash", start); err != nil {
		t.Fatal(err)
	}
	if n, err := r.RecoverInterrupted(ctx); err != nil || n != 1 {
		t.Fatalf("recovery %d: %v", n, err)
	}
	if n, err := usage.RecoverInterrupted(ctx); err != nil || n != 0 {
		t.Fatalf("duplicate recovery mutated rows %d: %v", n, err)
	}
	view, err := usage.GetConversationObservability(ctx, conversation.ID, run.ID)
	if err != nil || view.Run.Status != RunInterrupted || view.Run.ElapsedMS != nil || view.Totals.RecordedRequests != 1 || view.Totals.IncompleteRequests != 1 || view.Totals.TotalTokens != nil || view.LatestResponse != nil {
		t.Fatalf("interrupted attempts incorrectly billed or timed: %+v %v", view, err)
	}
	prepared, err := getUsageAttempt(ctx, db.SQL, "prepared-before-crash")
	if err != nil || prepared.State != UsageAttemptNotSent || prepared.DispatchedAt != nil {
		t.Fatalf("prepared receipt status: %+v %v", prepared, err)
	}
	sent, err := getUsageAttempt(ctx, db.SQL, "dispatched-before-crash")
	if err != nil || sent.State != UsageAttemptUnknown || sent.DispatchedAt == nil || sent.Tokens.Input != nil {
		t.Fatalf("possible dispatch receipt status: %+v %v", sent, err)
	}
}

func TestUsageMigrationRetainsLegacyCoverageAndDoesNotGuessAmbiguousOwners(t *testing.T) {
	dir := t.TempDir()
	legacy, err := sql.Open("sqlite", filepath.Join(dir, "walle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.Exec(`CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	entries, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(filepath.Base(entry), "%d_", &version); err != nil {
			t.Fatal(err)
		}
		if version >= 21 {
			break
		}
		script, err := migrationsFS.ReadFile(entry)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(string(script)); err != nil {
			t.Fatal(err)
		}
		if _, err := legacy.Exec(`INSERT INTO schema_migrations(version,applied_at) VALUES (?,CURRENT_TIMESTAMP)`, version); err != nil {
			t.Fatal(err)
		}
	}
	applyWorkspaceIdentityMigrationForTest(t, legacy)
	previous := &DB{SQL: legacy}
	one := usageFixtureConversation(t, previous, Conversation{Title: "已知来源"})
	two := usageFixtureConversation(t, previous, Conversation{Title: "另一个引用"})
	msg := NewMessageRepo(previous)
	for _, link := range []struct{ run, conv string }{{"known", one.ID}, {"ambiguous", one.ID}, {"ambiguous", two.ID}} {
		if err := msg.Create(t.Context(), &Message{RunID: link.run, ConversationID: link.conv, Role: RoleAssistant, Status: StatusDone}); err != nil {
			t.Fatal(err)
		}
	}
	for _, runID := range []string{"known", "ambiguous"} {
		if _, err := legacy.Exec(`INSERT INTO usage_records(id,run_id,provider_id,model,input_tokens,output_tokens,cost_estimate,created_at)
			VALUES (?,?,'p','m',10,5,0,?)`, runID, runID, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WALLE_DATA_DIR", dir)
	upgraded, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	usage := NewUsageRepo(upgraded)
	view, err := usage.GetConversationObservability(t.Context(), one.ID, "")
	if err != nil || view.Totals.LegacyRecords != 1 || *view.Totals.TotalTokens != 15 || view.Totals.CacheReadTokens != nil || len(view.Totals.Costs) != 0 {
		t.Fatalf("legacy values were invented or duplicated: %+v %v", view, err)
	}
	report, err := usage.GetUsageReport(context.Background(), time.Time{}, time.Time{}, 10)
	if err != nil || report.Totals.LegacyRecords != 2 || *report.Totals.TotalTokens != 30 || report.Totals.UnpricedRequests != 2 ||
		len(report.ByConversation) != 2 || report.ByConversation[0].Key != "" {
		t.Fatalf("ambiguous old metering owner was guessed or history lost: %+v %v", report, err)
	}
}
