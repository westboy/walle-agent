package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestManagerRejectsNewOperationsAfterStop(t *testing.T) {
	manager := New()
	op, err := manager.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	manager.BeginStop(context.Background())
	if _, err := manager.Begin(context.Background()); !errors.Is(err, ErrStopping) {
		t.Fatalf("Begin after stop = %v, want ErrStopping", err)
	}
	select {
	case <-op.Context.Done():
	default:
		t.Fatal("operation context was not cancelled")
	}
	op.Done()
	if err := manager.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if manager.State() != StateStopped {
		t.Fatalf("state = %q, want stopped", manager.State())
	}
}

func TestManagerWaitTimeoutCanResume(t *testing.T) {
	manager := New()
	op, err := manager.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := manager.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait error = %v, want deadline exceeded", err)
	}
	if manager.State() != StateStopping {
		t.Fatalf("state = %q, want stopping", manager.State())
	}
	op.Done()
	if err := manager.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestManagerFinishContextCancelledAtDeadline(t *testing.T) {
	manager := New()
	op, err := manager.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	manager.BeginStop(ctx)
	select {
	case <-op.FinishContext.Done():
	case <-time.After(time.Second):
		t.Fatal("finish context was not cancelled at shutdown deadline")
	}
	op.Done()
}
