package storage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

func TestRetryTransientSQLiteWriteRetriesBusyAndLocked(t *testing.T) {
	for _, code := range []int{5, 6, 5 | 1<<8} {
		t.Run(fmt.Sprintf("code_%d", code), func(t *testing.T) {
			attempts := 0
			err := retryTransientSQLiteWrite(t.Context(), func() error {
				attempts++
				if attempts == 1 {
					return fmt.Errorf("first write: %w", diagnosticCodedError(code))
				}
				return nil
			})
			if err != nil {
				t.Fatalf("retryTransientSQLiteWrite() error = %v", err)
			}
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
		})
	}
}

func TestRetryTransientSQLiteWriteStopsAfterBudget(t *testing.T) {
	last := fmt.Errorf("third write: %w", diagnosticCodedError(5))
	attempts := 0
	err := retryTransientSQLiteWrite(t.Context(), func() error {
		attempts++
		if attempts == 3 {
			return last
		}
		return fmt.Errorf("write %d: %w", attempts, diagnosticCodedError(5))
	})
	if !errors.Is(err, last) {
		t.Fatalf("retryTransientSQLiteWrite() error = %v, want last error", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
}

func TestRetryTransientSQLiteWriteDoesNotRetryOtherErrors(t *testing.T) {
	attempts := 0
	want := fmt.Errorf("constraint: %w", diagnosticCodedError(19))
	err := retryTransientSQLiteWrite(t.Context(), func() error {
		attempts++
		return want
	})
	if !errors.Is(err, want) {
		t.Fatalf("retryTransientSQLiteWrite() error = %v, want original", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestRetryTransientSQLiteWriteUsesDiagnosticCause(t *testing.T) {
	attempts := 0
	err := retryTransientSQLiteWrite(t.Context(), func() error {
		attempts++
		if attempts == 1 {
			return &diagnosticCauseOnlyWrapper{cause: fmt.Errorf("sqlite root: %w", diagnosticCodedError(6))}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("retryTransientSQLiteWrite() error = %v", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
}

func TestRetryTransientSQLiteWriteStopsWhenCanceledBeforeRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts := 0
	err := retryTransientSQLiteWrite(ctx, func() error {
		attempts++
		cancel()
		return diagnosticCodedError(5)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("retryTransientSQLiteWrite() error = %v, want context.Canceled", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

type cancelOnDoneContext struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func newCancelOnDoneContext() *cancelOnDoneContext {
	return &cancelOnDoneContext{Context: context.Background(), done: make(chan struct{})}
}

func (c *cancelOnDoneContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.done) })
	return c.done
}

func (c *cancelOnDoneContext) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}

func TestRetryTransientSQLiteWriteStopsWhenCanceledDuringBackoff(t *testing.T) {
	ctx := newCancelOnDoneContext()
	attempts := 0
	err := retryTransientSQLiteWrite(ctx, func() error {
		attempts++
		return diagnosticCodedError(5)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("retryTransientSQLiteWrite() error = %v, want context.Canceled", err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}
