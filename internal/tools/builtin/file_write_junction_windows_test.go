//go:build windows

package builtin

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"walle-agent/internal/tools"
)

func TestFileWriteJunctionRejectsOutsideTarget(t *testing.T) {
	workspace := t.TempDir()
	outside := filepath.Join(filepath.Dir(workspace), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "x")
	if err := os.WriteFile(target, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workspace, "_hlc")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
		t.Skipf("无法创建 Junction: %v, %s", err, output)
	}
	writer, err := NewFileWrite(workspace)
	if err != nil {
		t.Fatal(err)
	}
	_, err = writer.InvokableRun(t.Context(), `{"path":"_hlc/x","oldText":"outside","content":"changed"}`)
	if !errors.Is(err, tools.ErrOperationScope) {
		t.Fatalf("junction rejection = %v, want ErrOperationScope", err)
	}
	if got, readErr := os.ReadFile(target); readErr != nil || string(got) != "outside" {
		t.Fatalf("outside file changed: %q, %v", got, readErr)
	}
}
