package services

import (
	"testing"
	"time"

	"walle-agent/internal/storage"
)

func TestObservedContextAndSpeedUseIndependentDenominators(t *testing.T) {
	window, limit, reservation := int64(128000), int64(100000), int64(8000)
	estimated, input, cached, output, elapsed := int64(70000), int64(80000), int64(70000), int64(800), int64(25000)
	attempt := &storage.UsageAttempt{
		ID: "request", RunID: "run", ProviderID: "fixture", Model: "actual-model", StartedAt: time.Unix(100, 0),
		Context: storage.UsageContextSnapshot{EstimatedInput: &estimated, Window: &window, InputLimit: &limit, ReservedOutput: &reservation},
		Tokens:  storage.UsageTokenCounts{Input: &input, CacheRead: &cached},
	}
	model := modelContextDTO(attempt)
	if model.ModelRef != "fixture::actual-model" || model.Source != "reported" || *model.InputTokens != 80000 || *model.RemainingTokens != 20000 {
		t.Fatalf("unexpected context snapshot: %+v", model)
	}
	if recent := modelResponseDTO(attempt); recent.CacheHitPercent == nil || *recent.CacheHitPercent != 87.5 {
		t.Fatalf("cache must be a subset of input: %+v", recent)
	}
	attempt.Tokens.Input, attempt.Context.Window = nil, nil
	if model := modelContextDTO(attempt); model.Source != "estimated" || *model.InputTokens != 70000 || model.RemainingTokens != nil {
		t.Fatalf("unexpected unknown-window snapshot: %+v", model)
	}
	run := &storage.RunUsageMetrics{
		SpeedSamples: 2, SampledOutputTokens: 800, SampledDurationMS: 10000, ElapsedMS: &elapsed,
		Totals: storage.UsageTotals{OutputTokens: &output},
	}
	observed := observedRunDTO(run)
	if observed.OutputTokensPerSecond == nil || *observed.OutputTokensPerSecond != 80 || observed.EndToEndTokensPerSecond == nil || *observed.EndToEndTokensPerSecond != 32 {
		t.Fatalf("unexpected rates: %+v", observed)
	}
	run.Totals.IncompleteRequests = 1
	if observed := observedRunDTO(run); observed.OutputTokensPerSecond == nil || observed.EndToEndTokensPerSecond != nil {
		t.Fatalf("incomplete output should affect end-to-end only: %+v", observed)
	}
}
