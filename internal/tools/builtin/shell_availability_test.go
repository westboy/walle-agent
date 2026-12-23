package builtin

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestFullAccessShellProbeRetriesFailureAndCachesSuccess(t *testing.T) {
	var calls atomic.Int32
	probe := newFullAccessShellProbeCache(func() error {
		if calls.Add(1) == 1 {
			return newFullAccessShellFailure("shell_start_failed", "无法启动受管命令进程，请重试", true, errors.New("temporary"))
		}
		return nil
	})

	first := probe.inspect()
	if first.Available || first.ReasonCode != "shell_start_failed" || !first.Retryable || first.Err == nil {
		t.Fatalf("first probe = %+v", first)
	}
	second := probe.inspect()
	if !second.Available || second.ReasonCode != "" || second.Err != nil {
		t.Fatalf("second probe = %+v", second)
	}
	third := probe.inspect()
	if !third.Available || calls.Load() != 2 {
		t.Fatalf("successful probe was not cached: %+v, calls=%d", third, calls.Load())
	}
}

func TestFullAccessShellProbeMergesConcurrentCalls(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	probe := newFullAccessShellProbeCache(func() error {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return nil
	})

	results := make(chan FullAccessShellStatus, 4)
	for range 4 {
		go func() { results <- probe.inspect() }()
	}
	<-started
	close(release)
	for range 4 {
		if status := <-results; !status.Available {
			t.Fatalf("concurrent probe = %+v", status)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("concurrent probes = %d, want 1", calls.Load())
	}
}

func TestFullAccessShellProbePreservesFailureCause(t *testing.T) {
	cause := errors.New("root cause")
	probe := newFullAccessShellProbeCache(func() error {
		return newFullAccessShellFailure("job_object_failed", "无法创建受管命令进程组，请重试", true, cause)
	})
	status := probe.inspect()
	if !errors.Is(status.Err, cause) || status.ReasonCode != "job_object_failed" {
		t.Fatalf("failure cause = %+v", status)
	}
	if status.CheckedAt.IsZero() || time.Since(status.CheckedAt) > time.Minute {
		t.Fatalf("checkedAt = %v", status.CheckedAt)
	}
}
