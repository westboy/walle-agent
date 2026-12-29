package trajectory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"

	"go.uber.org/zap"
)

func newTestRecorder(t *testing.T) (*Recorder, *storage.TrajectoryRepo, *storage.UsageRepo) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	trajRepo := storage.NewTrajectoryRepo(db)
	usageRepo := storage.NewUsageRepo(db)
	return NewRecorder(trajRepo, zap.NewNop()), trajRepo, usageRepo
}

// TestRecorderCapturesEvents 验证诊断落盘与业务用量隔离。
func TestRecorderCapturesEvents(t *testing.T) {
	rec, trajRepo, usageRepo := newTestRecorder(t)
	bus := eventbus.New(64)
	unsub := rec.Start(bus)
	defer unsub()

	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-1", Seq: 1, Type: events.EventDelta,
		Payload: events.DeltaPayload{Text: "hello"}, Timestamp: 1,
	})
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-1", Seq: 2, Type: events.EventUsage,
		Payload: events.UsagePayload{InputTokens: 100, OutputTokens: 50, ProviderID: "p1", Model: "m1"},
	})
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-1", Seq: 3, Type: events.EventDone,
		Payload: events.DonePayload{Status: "done"},
	})
	time.Sleep(150 * time.Millisecond)

	list, err := trajRepo.ListByRun(context.Background(), "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 diagnostic events, got %d", len(list))
	}
	if list[0].Seq != 2 || list[0].Type != string(events.EventUsage) || list[1].Seq != 3 || list[1].Type != string(events.EventDone) {
		t.Fatalf("events not ordered or transient delta recorded: %+v", list)
	}
	var usage events.UsagePayload
	if err := json.Unmarshal(list[0].Payload, &usage); err != nil {
		t.Fatal(err)
	}
	if usage.InputTokens != 100 || usage.OutputTokens != 50 {
		t.Fatalf("usage payload lost: %+v", usage)
	}

	// 诊断事件只写轨迹，避免和模型请求账本重复计数。
	in, out, err := usageRepo.SumByRunIDs(context.Background(), []string{"run-1"})
	if err != nil {
		t.Fatal(err)
	}
	if in != 0 || out != 0 {
		t.Fatalf("usage sum = %d/%d", in, out)
	}

	// RunIDs 列表
	ids, err := trajRepo.RunIDs(context.Background(), 10)
	if err != nil || len(ids) != 1 || ids[0] != "run-1" {
		t.Fatalf("RunIDs: %v %v", ids, err)
	}
}

// TestRecorderStopDrainsAcceptedEvents 验证停止后退订并等待已接收事件全部落盘。
func TestRecorderStopDrainsAcceptedEvents(t *testing.T) {
	rec, trajRepo, _ := newTestRecorder(t)
	bus := eventbus.New(64)
	rec.Start(bus)
	for seq := int64(1); seq <= 3; seq++ {
		bus.Publish("chat:event", events.StreamEvent{
			RunID: "run-drain", Seq: seq, Type: events.EventToolCall,
			Payload:   map[string]any{"toolCallId": fmt.Sprintf("call-%d", seq), "name": "file_read", "status": "running"},
			Timestamp: seq,
		})
	}
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-drain", Seq: 4, Type: events.EventRunMetrics,
		Payload: events.RunMetricsPayload{ElapsedMs: 100, TotalTokens: 10},
	})
	if err := rec.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	list, err := trajRepo.ListByRun(context.Background(), "run-drain")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("drained events = %d, want 3 whitelisted diagnostic events", len(list))
	}
}

func TestRecorderCapturesFullAccessDiagnosticsAndRedactsCredentials(t *testing.T) {
	rec, trajRepo, usageRepo := newTestRecorder(t)
	bus := eventbus.New(64)
	rec.Start(bus)
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-full", Seq: 1, Type: events.EventToolCall,
		Payload: map[string]any{
			"toolCallId": "call-full", "name": "shell_exec", "status": "running",
			"input": json.RawMessage(`{"command":"git diff --check","api_key":"sk-123456789abcdef"}`),
		},
	})
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-full", Seq: 2, Type: events.EventToolResult,
		Payload: map[string]any{
			"toolCallId": "call-full", "name": "shell_exec", "status": "done", "durationMs": 12,
			"output": "src/main.go:12: trailing whitespace\nexit_code=1",
			"error":  "Authorization: Bearer abcdef123456",
		},
	})
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-full", Seq: 3, Type: events.EventUsage,
		Payload: events.UsagePayload{InputTokens: 10, OutputTokens: 5, ProviderID: "p", Model: "m"},
	})
	if err := rec.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	list, err := trajRepo.ListByRun(t.Context(), "run-full")
	if err != nil || len(list) != 3 {
		t.Fatalf("expected full-access diagnostics, got %+v, %v", list, err)
	}
	var recorded strings.Builder
	for _, event := range list {
		recorded.Write(event.Payload)
	}
	text := recorded.String()
	for _, unwanted := range []string{"sk-123456789abcdef", "abcdef123456"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("credential %q leaked: %s", unwanted, text)
		}
	}
	for _, want := range []string{"git diff --check", "src/main.go:12", "trailing whitespace", "exit_code=1", "durationMs", "[redacted]"} {
		if !strings.Contains(text, want) {
			t.Fatalf("diagnostic context %q missing: %s", want, text)
		}
	}
	input, output, err := usageRepo.SumByRunIDs(t.Context(), []string{"run-full"})
	if err != nil || input != 0 || output != 0 {
		t.Fatalf("usage sum = %d/%d, %v", input, output, err)
	}
}

func TestRecorderStillOmitsExplicitlyProtectedPayloads(t *testing.T) {
	rec, trajRepo, _ := newTestRecorder(t)
	bus := eventbus.New(64)
	rec.Start(bus)
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-protected", Seq: 1, Type: events.EventToolCall, OmitDiagnostics: true,
		Payload: map[string]any{"input": "protected command arguments"},
	})
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-protected", Seq: 2, Type: events.EventDelta, OmitDiagnostics: true,
		Payload: events.DeltaPayload{Text: "protected content"},
	})
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-protected", Seq: 3, Type: events.EventUsage, OmitDiagnostics: true,
		Payload: events.UsagePayload{InputTokens: 10, OutputTokens: 5, ProviderID: "p", Model: "m"},
	})
	if err := rec.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	list, err := trajRepo.ListByRun(t.Context(), "run-protected")
	if err != nil || len(list) != 1 || list[0].Type != string(events.EventUsage) {
		t.Fatalf("expected usage metadata only: %+v, %v", list, err)
	}
}

func TestDiagnosticEventWhitelist(t *testing.T) {
	allowed := []events.EventType{
		events.EventToolCall, events.EventToolResult, events.EventError, events.EventInterrupt,
		events.EventSubagentStart, events.EventSubagentEnd, events.EventModelRetry, events.EventModelFailover,
		events.EventUsage, events.EventDone,
	}
	for _, eventType := range allowed {
		if !shouldRecordDiagnosticEvent(eventType) {
			t.Errorf("diagnostic event %q was rejected", eventType)
		}
	}
	denied := []events.EventType{
		events.EventDelta, events.EventThinking, events.EventRunMetrics,
		events.EventConversationProgressChanged, events.EventConversationObservabilityChanged,
		events.EventConversationTaskChanged, events.EventWorkItemsChanged, events.EventRunFileChanged,
		events.EventFullAccessChanged, events.EventPlanChanged, events.EventContextCompressionStatus,
		events.EventType("future_event"),
	}
	for _, eventType := range denied {
		if shouldRecordDiagnosticEvent(eventType) {
			t.Errorf("non-diagnostic event %q was accepted", eventType)
		}
	}
}

func TestRecorderOmitsTransientAndBusinessEvents(t *testing.T) {
	rec, trajRepo, _ := newTestRecorder(t)
	bus := eventbus.New(64)
	rec.Start(bus)
	eventTypes := []events.EventType{
		events.EventDelta, events.EventThinking, events.EventConversationTaskChanged,
		events.EventWorkItemsChanged, events.EventPlanChanged, events.EventContextCompressionStatus,
		events.EventType("future_event"),
	}
	for index, eventType := range eventTypes {
		bus.Publish("chat:event", events.StreamEvent{
			RunID: "run-whitelist", Seq: int64(index + 1), Type: eventType,
			Payload: map[string]any{"text": "must not be persisted"},
		})
	}
	if err := rec.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	list, err := trajRepo.ListByRun(t.Context(), "run-whitelist")
	if err != nil || len(list) != 0 {
		t.Fatalf("transient/business events entered trajectory: %+v, %v", list, err)
	}
}

// TestTrajectoryPurge 验证保留期清理。
func TestTrajectoryPurge(t *testing.T) {
	_, trajRepo, _ := newTestRecorder(t)
	ctx := context.Background()

	// 直接插入一条"过去"的事件
	old := &storage.RunEvent{
		RunID: "run-old", Seq: 1, Type: "delta",
		Payload:   json.RawMessage(`{}`),
		CreatedAt: time.Now().UTC().AddDate(0, 0, -100),
	}
	if err := trajRepo.Append(ctx, old); err != nil {
		t.Fatal(err)
	}
	n, err := trajRepo.PurgeOlderThan(ctx, RetentionDays)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 purged, got %d", n)
	}
	list, _ := trajRepo.ListByRun(ctx, "run-old")
	if len(list) != 0 {
		t.Fatal("old event should be purged")
	}
}

func TestTrajectoryPurgeBatchCommitsAtMost500Rows(t *testing.T) {
	_, trajRepo, _ := newTestRecorder(t)
	ctx := t.Context()
	old := time.Now().UTC().AddDate(0, 0, -RetentionDays-1)
	for index := 0; index < 600; index++ {
		if err := trajRepo.Append(ctx, &storage.RunEvent{
			RunID: "run-batch", Seq: int64(index + 1), Type: "tool_call", Payload: json.RawMessage(`{}`), CreatedAt: old,
		}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := trajRepo.PurgeOlderThanBatch(ctx, RetentionDays, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if first.Deleted != 500 || !first.HasMore {
		t.Fatalf("first batch = %+v, want 500 and more", first)
	}
	second, err := trajRepo.PurgeOlderThanBatch(ctx, RetentionDays, 500)
	if err != nil {
		t.Fatal(err)
	}
	if second.Deleted != 100 || second.HasMore {
		t.Fatalf("second batch = %+v, want 100 and done", second)
	}
}

// TestRecorderOmitsRunFileChanged 验证文件展示事件不进入诊断轨迹。
func TestRecorderOmitsRunFileChanged(t *testing.T) {
	rec, trajRepo, _ := newTestRecorder(t)
	bus := eventbus.New(64)
	rec.Start(bus)
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-file-change", Seq: 1, Type: events.EventRunFileChanged,
		Payload: events.RunFileChangedPayload{Path: "src/a.go", Source: "file_write", State: "modified", Recorded: true},
	})
	if err := rec.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	list, err := trajRepo.ListByRun(t.Context(), "run-file-change")
	if err != nil || len(list) != 0 {
		t.Fatalf("file change event must not be recorded: %+v, %v", list, err)
	}
}
