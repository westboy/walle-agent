package agent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestEngineForegroundReservationExclusiveAndConditionalRelease(t *testing.T) {
	e := NewEngine(EngineDeps{})
	ctx := context.Background()
	res1, err := e.ReserveForeground(ctx, "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ReserveForeground(ctx, "conv-1"); !errors.Is(err, ErrConversationBusy) {
		t.Fatalf("expected ErrConversationBusy, got %v", err)
	}
	// 预留期即可取消。
	select {
	case <-res1.Context().Done():
		t.Fatal("unexpected canceled before cancel")
	default:
	}
	e.Cancel(res1.RunID)
	select {
	case <-res1.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("cancel during reservation did not fire")
	}
	e.ReleaseForeground(res1)

	res2, err := e.ReserveForeground(ctx, "conv-1")
	if err != nil {
		t.Fatal(err)
	}
	// 重复释放旧预留不得删除新预留占用。
	e.ReleaseForeground(res1)
	if runID, ok := e.ForegroundRunID("conv-1"); !ok || runID != res2.RunID {
		t.Fatalf("old release removed newer reservation: %s %v", runID, ok)
	}
	e.ReleaseForeground(res2)
	if e.IsBusy("conv-1") {
		t.Fatal("expected slot released")
	}
}

func TestEngineForegroundReservationConcurrentOnlyOneWins(t *testing.T) {
	e := NewEngine(EngineDeps{})
	start := make(chan struct{})
	results := make(chan *ForegroundReservation, 32)
	var attempts sync.WaitGroup
	for i := 0; i < 32; i++ {
		attempts.Add(1)
		go func() {
			defer attempts.Done()
			<-start
			res, err := e.ReserveForeground(context.Background(), "conv-race")
			if err == nil {
				results <- res
			}
		}()
	}
	close(start)
	attempts.Wait()
	close(results)
	var winners []*ForegroundReservation
	for res := range results {
		winners = append(winners, res)
	}
	if len(winners) != 1 {
		t.Fatalf("expected exactly one simultaneous reservation winner, got %d", len(winners))
	}
	e.ReleaseForeground(winners[0])
}

func TestEngineForegroundObserverOutsideLockAndCancelImmediate(t *testing.T) {
	e := NewEngine(EngineDeps{})
	ch, unsubscribe := e.SubscribeForeground(16)
	defer unsubscribe()

	res, err := e.ReserveForeground(context.Background(), "conv-obs")
	if err != nil {
		t.Fatal(err)
	}
	// 在预留尚未进入 run 时取消预留后立刻重新预留，不串状态。
	e.Cancel(res.RunID)
	e.ReleaseForeground(res)
	res2, err := e.ReserveForeground(context.Background(), "conv-obs")
	if err != nil {
		t.Fatal(err)
	}
	defer e.ReleaseForeground(res2)

	deadline := time.After(2 * time.Second)
	sawTrue, sawFalse := false, false
	for !(sawTrue && sawFalse) {
		select {
		case change := <-ch:
			if change.RunID == res.RunID && !change.Running {
				sawFalse = true
			}
			if change.RunID == res2.RunID && change.Running {
				sawTrue = true
			}
		case <-deadline:
			t.Fatalf("missing foreground notifications: true=%v false=%v", sawTrue, sawFalse)
		}
	}
	// 订阅回调若尝试重入 IsBusy/Reserve 不会死锁。
	if e.IsBusy("conv-obs") != true {
		t.Fatal("expected conversation busy")
	}
}
