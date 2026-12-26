package builtin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/hostprobe"
	"walle-agent/internal/tools"
)

type missingHostToolChecker struct{}

func (missingHostToolChecker) CheckExecutable(_ context.Context, name string) error {
	if name == "pnpm" {
		return fmt.Errorf("%w: pnpm；请先安装或将其加入 PATH", hostprobe.ErrExecutableUnavailable)
	}
	return nil
}

func TestShellExecRejectsMissingHostToolBeforeLaunch(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "package.json"), []byte(`{"name":"web","packageManager":"pnpm@12.11.2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	shell, err := NewShellExecWithRecorderAndHost(workspace, nil, missingHostToolChecker{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = invoke(t, shell, `{"command":"pnpm run build"}`)
	if !errors.Is(err, tools.ErrToolRejected) || !errors.Is(err, hostprobe.ErrExecutableUnavailable) {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("missing actionable hint: %v", err)
	}
}
