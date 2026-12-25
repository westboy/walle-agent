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
	// Junction 逃逸仍拒绝访问该路径本身且绝不回退，但属于单次 ErrToolRejected，不伪装主工作区身份失效（§5.7）。
	if !errors.Is(err, tools.ErrToolRejected) || errors.Is(err, tools.ErrOperationScope) || errors.Is(err, tools.ErrWorkspaceIdentity) {
		t.Fatalf("junction rejection = %v, want non-fatal ErrToolRejected", err)
	}
	if got, readErr := os.ReadFile(target); readErr != nil || string(got) != "outside" {
		t.Fatalf("outside file changed: %q, %v", got, readErr)
	}
}
