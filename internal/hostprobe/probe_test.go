package hostprobe

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestProbeClassifiesToolsAndStoresOnlySanitizedVersion(t *testing.T) {
	probe := New()
	probe.lookPath = func(name string) (string, error) {
		switch name {
		case "git":
			return `C:\secret\git.exe`, nil
		case "python":
			return `C:\secret\python.exe`, nil
		default:
			return "", exec.ErrNotFound
		}
	}
	probe.runCommand = func(_ context.Context, program string, _ []string) ([]byte, error) {
		if strings.Contains(program, "python") {
			return []byte("Python 3.13.1\nC:\\secret\\python"), nil
		}
		return []byte("git version 2.50.1.windows.1\nC:\\secret\\git"), nil
	}

	git := probe.Ensure(t.Context(), "git")
	if git.Status != StatusAvailable || git.Version != "2.50.1" || git.CheckedAt.IsZero() {
		t.Fatalf("git entry = %+v", git)
	}
	if strings.Contains(git.Version, "secret") || strings.Contains(git.Version, "windows") {
		t.Fatalf("version leaked raw output: %q", git.Version)
	}
	python := probe.Ensure(t.Context(), "python")
	if python.Status != StatusAvailable || python.Version != "3.13.1" {
		t.Fatalf("python entry = %+v", python)
	}
	node := probe.Ensure(t.Context(), "node")
	if node.Status != StatusUnavailable {
		t.Fatalf("node entry = %+v", node)
	}
}

func TestProbeMarksLocatedButBrokenToolAsDegraded(t *testing.T) {
	probe := New()
	probe.lookPath = func(name string) (string, error) {
		if name == "node" {
			return "/opt/node", nil
		}
		return "", exec.ErrNotFound
	}
	probe.runCommand = func(context.Context, string, []string) ([]byte, error) {
		return []byte("raw failure with /secret/path"), errors.New("boom")
	}
	entry := probe.Ensure(t.Context(), "node")
	if entry.Status != StatusDegraded || entry.Version != "" {
		t.Fatalf("entry = %+v", entry)
	}
}

func TestProbeCachesByStatusTTLAndRefreshBypassesCache(t *testing.T) {
	probe := New()
	now := time.Date(2026, time.December, 26, 10, 0, 0, 0, time.UTC)
	probe.now = func() time.Time { return now }
	var lookups int
	var runs int
	probe.lookPath = func(name string) (string, error) {
		lookups++
		if name == "git" {
			return "/usr/bin/git", nil
		}
		return "", exec.ErrNotFound
	}
	probe.runCommand = func(context.Context, string, []string) ([]byte, error) {
		runs++
		return []byte("git version 2.50.1"), nil
	}

	probe.Ensure(t.Context(), "git")
	probe.Ensure(t.Context(), "git")
	if runs != 1 {
		t.Fatalf("cached available tool ran %d times", runs)
	}
	probe.Ensure(t.Context(), "node")
	probe.Ensure(t.Context(), "node")
	if lookups != 2 {
		t.Fatalf("cached unavailable tool looked up %d times", lookups)
	}

	now = now.Add(unavailableTTL + time.Second)
	probe.Ensure(t.Context(), "node")
	if lookups != 3 {
		t.Fatalf("expired unavailable tool did not re-probe: %d", lookups)
	}

	probe.Refresh(t.Context())
	if runs != 2 {
		t.Fatalf("manual refresh did not bypass cache: runs=%d", runs)
	}
}

func TestProbeCoalescesConcurrentCalls(t *testing.T) {
	probe := New()
	probe.lookPath = func(string) (string, error) { return "/usr/bin/git", nil }
	started := make(chan struct{})
	release := make(chan struct{})
	var runs atomic.Int32
	probe.runCommand = func(context.Context, string, []string) ([]byte, error) {
		if runs.Add(1) == 1 {
			close(started)
		}
		<-release
		return []byte("git version 2.50.1"), nil
	}

	const callers = 8
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			probe.Ensure(t.Context(), "git")
		}()
	}
	<-started
	close(release)
	wg.Wait()
	if got := runs.Load(); got != 1 {
		t.Fatalf("concurrent probe ran %d times", got)
	}
}

func TestCheckExecutableOnlyRejectsConfirmedKnownTools(t *testing.T) {
	probe := New()
	probe.lookPath = func(name string) (string, error) {
		if name == "py" {
			return "/usr/bin/py", nil
		}
		return "", exec.ErrNotFound
	}
	if err := probe.CheckExecutable(t.Context(), "pnpm"); !errors.Is(err, ErrExecutableUnavailable) {
		t.Fatalf("pnpm error = %v", err)
	}
	if err := probe.CheckExecutable(t.Context(), "python"); err != nil {
		t.Fatalf("python alias was rejected: %v", err)
	}
	if err := probe.CheckExecutable(t.Context(), "custom-tool"); err != nil {
		t.Fatalf("unknown command was rejected: %v", err)
	}
}

func TestAvailabilityIgnoresStaleEntriesAndSummaryIsCompact(t *testing.T) {
	snapshot := Snapshot{Entries: []Entry{
		{Name: "git", Status: StatusAvailable},
		{Name: "node", Status: StatusUnavailable, Stale: true},
	}}
	if got := Availability(snapshot, "node"); got != StatusUnknown {
		t.Fatalf("stale availability = %q", got)
	}
	summary := FormatSummary(snapshot)
	if !strings.Contains(summary, "git✓") || strings.Contains(summary, "node") {
		t.Fatalf("summary = %q", summary)
	}
}

func TestStartProbesCoreAsynchronouslyAndStopWaits(t *testing.T) {
	probe := New()
	probe.lookPath = func(string) (string, error) { return "/usr/bin/tool", nil }
	probe.runCommand = func(context.Context, string, []string) ([]byte, error) {
		return []byte("tool version 1.2.3"), nil
	}
	probe.Start(t.Context())
	deadline := time.Now().Add(2 * time.Second)
	for {
		snapshot := probe.Snapshot()
		found := false
		for _, entry := range snapshot.Entries {
			if entry.Name == "git" && entry.Status == StatusAvailable {
				found = true
				break
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("core probe did not run asynchronously")
		}
		time.Sleep(5 * time.Millisecond)
	}
	probe.Stop()
	probe.Stop()
}

func TestProbeTimeoutDoesNotCacheUnknown(t *testing.T) {
	probe := New()
	probe.lookPath = func(string) (string, error) { return "/usr/bin/git", nil }
	probe.runCommand = func(ctx context.Context, _ string, _ []string) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	entry := probe.Ensure(t.Context(), "git")
	if entry.Status != StatusDegraded {
		t.Fatalf("timeout entry = %+v", entry)
	}
	if got := probe.Snapshot().Entries[0].Status; got != StatusDegraded {
		t.Fatalf("timeout result not cached: %q", got)
	}
}
