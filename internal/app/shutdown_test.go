package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
)

func TestStartedSchedulerAcceptsTasksAfterStartupOperation(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	a, err := New(Options{Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := a.startOperation(ctx, a.scheduler.Start); err != nil {
		t.Fatal(err)
	}
	conversation := &storage.Conversation{Title: "启动后的任务"}
	if err := a.convRepo.Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	scheduledAt := time.Now().Add(time.Hour)
	task, err := a.scheduler.AddOnceTask(ctx, conversation.ID, "等待触发", scheduledAt, "standard")
	if err != nil || task.ConversationID != conversation.ID || task.NextRunAt == nil || !task.NextRunAt.Equal(scheduledAt) {
		t.Fatalf("scheduled task = %+v, %v", task, err)
	}
	cancel()
	if _, err := a.scheduler.AddOnceTask(context.Background(), conversation.ID, "应用已退出", scheduledAt, "standard"); err == nil {
		t.Fatal("scheduler still accepted work after the run context was cancelled")
	}
}

func TestShutdownTimeoutKeepsDataDirLock(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	t.Setenv("WALLE_WORKSPACE", t.TempDir())
	a, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	op, err := a.lifecycle.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := a.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown error = %v, want deadline exceeded", err)
	}
	if _, err := storage.Open(); !errors.Is(err, storage.ErrDataDirBusy) {
		t.Fatalf("storage open during shutdown = %v, want ErrDataDirBusy", err)
	}
	if _, err := a.lifecycle.Begin(context.Background()); !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("Begin during shutdown = %v, want ErrStopping", err)
	}

	op.Done()
	if err := a.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown after operation completion: %v", err)
	}
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("storage open after shutdown: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownWithoutOperationsReleasesLock(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("WALLE_DATA_DIR", dir)
	t.Setenv("WALLE_WORKSPACE", t.TempDir())
	a, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open()
	if err != nil {
		t.Fatalf("storage open after shutdown: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
