package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type recordingHostChecker struct {
	checked []string
	missing map[string]bool
}

var errMissingHostTool = errors.New("missing host tool")

func (c *recordingHostChecker) CheckExecutable(_ context.Context, name string) error {
	c.checked = append(c.checked, name)
	if c.missing[name] {
		return errMissingHostTool
	}
	return nil
}

func TestValidateShellCommandWithHostRejectsKnownMissingTool(t *testing.T) {
	root := t.TempDir()
	checker := &recordingHostChecker{missing: map[string]bool{"pnpm": true}}
	err := ValidateShellCommandWithHost(t.Context(), root, root, "pnpm run build", checker)
	if err == nil || !errors.Is(err, errMissingHostTool) {
		t.Fatalf("expected host rejection, got %v", err)
	}
	if !reflect.DeepEqual(checker.checked, []string{"pnpm"}) {
		t.Fatalf("checked = %v", checker.checked)
	}
}

func TestValidateShellCommandWithHostAllowsUnknownAndBuiltinCommands(t *testing.T) {
	root := t.TempDir()
	checker := &recordingHostChecker{}
	if err := ValidateShellCommandWithHost(t.Context(), root, root, "cd . && custom-tool --version", checker); err != nil {
		t.Fatalf("unknown command rejected: %v", err)
	}
	if !reflect.DeepEqual(checker.checked, []string{"custom-tool"}) {
		t.Fatalf("checked = %v", checker.checked)
	}
}

func TestValidateShellCommandWithHostChecksNestedShellAndCommand(t *testing.T) {
	root := t.TempDir()
	checker := &recordingHostChecker{missing: map[string]bool{"pnpm": true}}
	err := ValidateShellCommandWithHost(t.Context(), root, root, `bash -c "pnpm test"`, checker)
	if err == nil {
		t.Fatal("expected nested pnpm rejection")
	}
	if !reflect.DeepEqual(checker.checked, []string{"bash", "pnpm"}) {
		t.Fatalf("checked = %v", checker.checked)
	}
}

func TestValidateShellCommandWithHostKeepsPackageManagerMismatchPrecedence(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"name":"web","packageManager":"pnpm@12.11.2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	checker := &recordingHostChecker{missing: map[string]bool{"npm": true}}
	err := ValidateShellCommandWithHost(t.Context(), root, root, "npm run build", checker)
	if !errors.Is(err, ErrPackageManagerMismatch) {
		t.Fatalf("error = %v, want package manager mismatch", err)
	}
}

func TestValidateFullAccessShellCommandWithHostKeepsHostCheck(t *testing.T) {
	root := t.TempDir()
	checker := &recordingHostChecker{missing: map[string]bool{"git": true}}
	if err := ValidateFullAccessShellCommandWithHost(t.Context(), root, root, "git status", checker); err == nil {
		t.Fatal("expected full-access host rejection")
	}
}
