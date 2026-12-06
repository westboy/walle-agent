package trajectory

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"walle-agent/internal/eventbus"
	"walle-agent/internal/events"
	"walle-agent/internal/storage"
)

func newTestRecorder(t *testing.T, enabled bool) (*Recorder, *storage.TrajectoryRepo, *storage.UsageRepo) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	trajRepo := storage.NewTrajectoryRepo(db)
	usageRepo := storage.NewUsageRepo(db)
	return NewRecorder(trajRepo, usageRepo, enabled), trajRepo, usageRepo
}

type deltaPayload struct {
	Text string `json:"text"`
}

// TestRecorderCapturesEvents 验证事件落盘与 usage 转换。
func TestRecorderCapturesEvents(t *testing.T) {
	rec, trajRepo, usageRepo := newTestRecorder(t, true)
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
	if len(list) != 3 {
		t.Fatalf("expected 3 events, got %d", len(list))
	}
	// seq 升序
	if list[0].Seq != 1 || list[2].Seq != 3 {
		t.Fatalf("events not ordered: %+v", list)
	}
	// payload 完整保留
	var delta deltaPayload
	if err := json.Unmarshal(list[0].Payload, &delta); err != nil {
		t.Fatal(err)
	}
	if delta.Text != "hello" {
		t.Fatalf("payload lost: %+v", delta)
	}

	// usage 转用量记录
	in, out, err := usageRepo.SumByRunIDs(context.Background(), []string{"run-1"})
	if err != nil {
		t.Fatal(err)
	}
	if in != 100 || out != 50 {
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
	rec, trajRepo, _ := newTestRecorder(t, true)
	bus := eventbus.New(64)
	rec.Start(bus)
	for seq := int64(1); seq <= 3; seq++ {
		bus.Publish("chat:event", events.StreamEvent{
			RunID: "run-drain", Seq: seq, Type: events.EventDelta,
			Payload: events.DeltaPayload{Text: "x"}, Timestamp: seq,
		})
	}
	if err := rec.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	list, err := trajRepo.ListByRun(context.Background(), "run-drain")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("drained events = %d, want 3", len(list))
	}
}

// TestRecorderDisabled 验证关闭开关不落盘。
func TestRecorderDisabled(t *testing.T) {
	rec, trajRepo, _ := newTestRecorder(t, false)
	bus := eventbus.New(64)
	unsub := rec.Start(bus)
	defer unsub()

	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-x", Seq: 1, Type: events.EventDelta, Payload: events.DeltaPayload{Text: "x"},
	})
	time.Sleep(100 * time.Millisecond)

	list, err := trajRepo.ListByRun(context.Background(), "run-x")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("disabled recorder should not persist, got %d", len(list))
	}

	// 运行期开启后生效
	rec.SetEnabled(true)
	bus.Publish("chat:event", events.StreamEvent{
		RunID: "run-x", Seq: 1, Type: events.EventDelta, Payload: events.DeltaPayload{Text: "x"},
	})
	time.Sleep(100 * time.Millisecond)
	list, _ = trajRepo.ListByRun(context.Background(), "run-x")
	if len(list) != 1 {
		t.Fatalf("re-enabled recorder should persist, got %d", len(list))
	}
}

// TestTrajectoryPurge 验证保留期清理。
func TestTrajectoryPurge(t *testing.T) {
	_, trajRepo, _ := newTestRecorder(t, true)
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
	n, err := trajRepo.PurgeOlderThan(ctx, 90)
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
