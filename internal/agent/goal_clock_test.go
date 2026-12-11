package agent

import (
	"testing"
	"time"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/schema"
)

type fakeGoalClock struct{ now time.Time }

func (f *fakeGoalClock) Now() time.Time                 { return f.now }
func (f *fakeGoalClock) Advance(duration time.Duration) { f.now = f.now.Add(duration) }

func timePtr(value time.Time) *time.Time { return &value }

func TestActiveDurationExcludesPausedTime(t *testing.T) {
	clock := &fakeGoalClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	goal := &storage.Goal{SchemaVersion: 2, ActiveStartedAt: timePtr(clock.now), ActiveHeartbeatAt: timePtr(clock.now)}
	clock.Advance(5 * time.Minute)
	if got := elapsedActive(goal, clock.now); got != 5*time.Minute {
		t.Fatalf("active elapsed = %v", got)
	}
	paused := *goal
	paused.ActiveStartedAt = nil
	paused.ActiveHeartbeatAt = nil
	clock.Advance(2 * time.Hour)
	if got := elapsedActive(&paused, clock.now); got != 0 {
		t.Fatalf("paused time counted: %v", got)
	}
}

func TestRepeatedTextWithNewEvidenceCountsAsProgress(t *testing.T) {
	progress := map[string]any{"noProgress": 2}
	noteEvidenceProgress(progress, EvidenceSnapshot{Revision: 4})
	if got := progress["noProgress"]; got != 0 {
		t.Fatalf("new evidence did not reset progress: %v", got)
	}
	noteEvidenceProgress(progress, EvidenceSnapshot{Revision: 4})
	if got := progress["noProgress"]; got != 1 {
		t.Fatalf("repeated evidence did not increment progress: %v", got)
	}
}

func TestGoalBudgetReplacesEstimateWithActual(t *testing.T) {
	budget := &goalTokenBudget{limit: 1000}
	budget.record("attempt-1", nil, 100, 20)
	budget.record("attempt-1", &schema.TokenUsage{PromptTokens: 80, CompletionTokens: 30}, 100, 20)
	input, output := budget.totals()
	if input != 80 || output != 30 {
		t.Fatalf("usage = %d/%d, want 80/30", input, output)
	}
	budget.record("attempt-2", &schema.TokenUsage{PromptTokens: 10, CompletionTokens: 5}, 50, 10)
	input, output = budget.totals()
	if input != 90 || output != 35 {
		t.Fatalf("usage after second attempt = %d/%d, want 90/35", input, output)
	}
}
