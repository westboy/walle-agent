package agent

import (
	"testing"

	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

func TestGoalTransitionMatrix(t *testing.T) {
	allowed := [][2]string{{storage.GoalActive, storage.GoalPaused}, {storage.GoalPaused, storage.GoalActive}, {storage.GoalAwaitingReview, storage.GoalCompleted}, {storage.GoalBlocked, storage.GoalActive}}
	for _, pair := range allowed {
		if !GoalTransitionAllowed(pair[0], pair[1]) {
			t.Fatalf("transition %s -> %s should be allowed", pair[0], pair[1])
		}
	}
	for _, pair := range [][2]string{{storage.GoalFailed, storage.GoalActive}, {storage.GoalCompleted, storage.GoalActive}, {storage.GoalCancelled, storage.GoalActive}} {
		if GoalTransitionAllowed(pair[0], pair[1]) {
			t.Fatalf("terminal transition %s -> %s must be rejected", pair[0], pair[1])
		}
	}
}

func TestGoalEventRevision(t *testing.T) {
	goalEngine, _, bus, _ := setupGoalEngine(t, nil, "")
	goal := &storage.Goal{ID: "goal-event", ConversationID: "conversation-event", Revision: 7, StopReason: "confirmation_required", ActiveDurationMs: 1234}
	ch, unsubscribe := bus.Subscribe("chat:event")
	defer unsubscribe()
	goalEngine.emitProgress(goal, map[string]any{"turn": 2}, storage.GoalBlocked, "waiting")
	value := <-ch
	event := value.(events.StreamEvent)
	progress := event.Payload.(GoalProgress)
	if progress.Revision != 7 || progress.StopReason != "confirmation_required" || progress.ActiveDurationMs != 1234 {
		t.Fatalf("goal progress metadata = %+v", progress)
	}
}
