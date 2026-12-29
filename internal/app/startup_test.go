package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/trajectory"
)

func TestStartBackgroundOperationTracksActualCompletion(t *testing.T) {
	a := &App{lifecycle: lifecycle.New()}
	started := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan struct{})
	if err := a.startBackgroundOperation(context.Background(), "test", func(context.Context) error {
		close(started)
		<-release
		close(finished)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	<-started

	stopCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := a.lifecycle.Wait(stopCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait while background work is blocked = %v, want deadline exceeded", err)
	}
	close(release)
	<-finished
	if err := a.lifecycle.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStartBackgroundOperationRejectsAfterStop(t *testing.T) {
	a := &App{lifecycle: lifecycle.New()}
	a.lifecycle.BeginStop(context.Background())
	called := false
	err := a.startBackgroundOperation(context.Background(), "test", func(context.Context) error {
		called = true
		return nil
	})
	if !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("startBackgroundOperation after stop = %v, want ErrStopping", err)
	}
	if called {
		t.Fatal("background work started after shutdown")
	}
}

func TestNewDefersTrajectoryPurgeUntilBackgroundMaintenance(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dataDir)
	t.Setenv("WALLE_WORKSPACE", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	repo := storage.NewTrajectoryRepo(db)
	oldEvent := &storage.RunEvent{ID: "old", RunID: "run-old", Seq: 1, Type: "test", CreatedAt: time.Now().AddDate(0, 0, -trajectory.RetentionDays-1)}
	freshEvent := &storage.RunEvent{ID: "fresh", RunID: "run-fresh", Seq: 1, Type: "test", CreatedAt: time.Now()}
	if err := repo.Append(context.Background(), oldEvent); err != nil {
		t.Fatal(err)
	}
	if err := repo.Append(context.Background(), freshEvent); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	a, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	var oldCount int
	if err := a.db.SQL.QueryRow(`SELECT COUNT(*) FROM run_events WHERE id = ?`, oldEvent.ID).Scan(&oldCount); err != nil {
		t.Fatal(err)
	}
	if oldCount != 1 {
		t.Fatal("New must not synchronously purge trajectory during core assembly")
	}

	a.purgeTrajectory(context.Background())
	if err := a.db.SQL.QueryRow(`SELECT COUNT(*) FROM run_events WHERE id = ?`, oldEvent.ID).Scan(&oldCount); err != nil {
		t.Fatal(err)
	}
	if oldCount != 0 {
		t.Fatal("background maintenance did not remove expired trajectory")
	}
	var freshCount int
	if err := a.db.SQL.QueryRow(`SELECT COUNT(*) FROM run_events WHERE id = ?`, freshEvent.ID).Scan(&freshCount); err != nil {
		t.Fatal(err)
	}
	if freshCount != 1 {
		t.Fatal("trajectory maintenance removed a fresh event")
	}
}

func TestStartBackgroundServicesDoesNotWaitForMCP(t *testing.T) {
	requestStarted := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		<-r.Context().Done()
	}))
	defer server.Close()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	t.Setenv("WALLE_WORKSPACE", t.TempDir())
	a, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		_ = a.Close()
	}()
	mcpServer := &storage.MCPServer{ID: "blocked", Name: "blocked", Transport: "sse", URL: server.URL, Enabled: true}
	if err := storage.NewMCPServerRepo(a.db).Create(ctx, mcpServer); err != nil {
		t.Fatal(err)
	}

	started := time.Now()
	if err := a.startBackgroundServices(ctx); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("background service dispatch blocked for %s", elapsed)
	}
	select {
	case <-requestStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("MCP connection did not start in the background")
	}
}
