package services

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/lifecycle"

	"go.uber.org/zap"
)

func TestOpenLogDirectoryUsesInstanceDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "测试 日志")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	manager := lifecycle.New()
	service := NewTrajectoryService(nil, nil, zap.NewAtomicLevel(), dir, manager)
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	launchErr := errors.New("launch failed")
	calls := 0
	service.openTarget = func(path, target string) error {
		calls++
		if path != dir || target != "explorer" {
			t.Fatalf("unexpected target %q %q", path, target)
		}
		return launchErr
	}
	if err := service.OpenLogDirectory(); !errors.Is(err, launchErr) {
		t.Fatalf("launcher error lost: %v", err)
	}
	manager.BeginStop(t.Context())
	if err := service.OpenLogDirectory(); !errors.Is(err, lifecycle.ErrStopping) || calls != 1 {
		t.Fatalf("launched during shutdown: calls=%d err=%v", calls, err)
	}
}

func TestOpenLogDirectoryDoesNotCreateOrOpenInvalidTarget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	service := NewTrajectoryService(nil, nil, zap.NewAtomicLevel(), dir, nil)
	service.openTarget = func(string, string) error {
		t.Fatal("invalid target was opened")
		return nil
	}
	if err := service.OpenLogDirectory(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing log directory: %v", err)
	}
	if err := os.WriteFile(dir, []byte("existing file"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := service.OpenLogDirectory(); err == nil {
		t.Fatal("regular file accepted as log directory")
	}
}
