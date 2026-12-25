package builtin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"
)

func TestShellExecUsesSafeProjectDirectory(t *testing.T) {
	workspace := t.TempDir()
	frontend := filepath.Join(workspace, "frontend")
	if err := os.MkdirAll(frontend, 0o755); err != nil {
		t.Fatal(err)
	}
	shell, err := NewShellExec(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(t, shell, `{"command":"echo cwd-ok > marker.txt","cwd":"frontend"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(frontend, "marker.txt")); err != nil {
		t.Fatalf("command did not use cwd: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "marker.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("command unexpectedly ran at workspace root: %v", err)
	}
}

func TestShellExecRejectsOutsideProjectDirectory(t *testing.T) {
	workspace := t.TempDir()
	shell, err := NewShellExec(workspace)
	if err != nil {
		t.Fatal(err)
	}
	_, err = invoke(t, shell, `{"command":"echo escaped","cwd":"../outside"}`)
	if !errors.Is(err, tools.ErrToolRejected) || !errors.Is(err, workspacepkg.ErrInvalidProjectDirectory) {
		t.Fatalf("error = %v, want rejected project directory", err)
	}
}

func TestShellExecRejectsWrongPackageManagerBeforeLaunch(t *testing.T) {
	workspace := t.TempDir()
	frontend := filepath.Join(workspace, "frontend")
	if err := os.MkdirAll(frontend, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"web","packageManager":"pnpm@12.11.2","scripts":{"build":"node -e \"require('fs').writeFileSync('should-not-exist.txt','x')\""}}`
	if err := os.WriteFile(filepath.Join(frontend, "package.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(frontend, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell, err := NewShellExec(workspace)
	if err != nil {
		t.Fatal(err)
	}
	_, err = invoke(t, shell, `{"command":"npm run build","cwd":"frontend"}`)
	if !errors.Is(err, tools.ErrToolRejected) || !errors.Is(err, workspacepkg.ErrPackageManagerMismatch) {
		t.Fatalf("error = %v, want package manager rejection", err)
	}
	if !strings.Contains(err.Error(), "pnpm run build") {
		t.Fatalf("missing corrective command: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(frontend, "should-not-exist.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("wrong package manager command was executed: %v", statErr)
	}
}

func TestShellExecPackageManagerRejectionReachesModelAsToolResult(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "package.json"), []byte(`{"name":"web","packageManager":"pnpm@12.11.2"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "pnpm-lock.yaml"), []byte("lockfileVersion: '9.0'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell, err := NewShellExec(workspace)
	if err != nil {
		t.Fatal(err)
	}
	registry := tools.NewRegistry()
	if err := registry.Register(tools.Entry{Name: "shell_exec", Tool: shell, Risk: tools.RiskLow, Effect: tools.EffectReported}); err != nil {
		t.Fatal(err)
	}
	guarded, err := registry.WrapWhitelist([]string{"shell_exec"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := tools.WithRunContext(context.Background(), &tools.RunContext{
		Workspace: workspace, WorkspaceMode: "bound", WorkspaceBound: true, PermissionMode: tools.PermAuto,
	})
	output, err := guarded[0].(*tools.GuardedTool).InvokableRun(ctx, `{"command":"npm run build"}`)
	if err != nil {
		t.Fatalf("rejection should be a model-visible tool result: %v", err)
	}
	if !strings.Contains(output, "工具调用已拒绝") || !strings.Contains(output, "pnpm") {
		t.Fatalf("unexpected rejection output: %q", output)
	}
}
