//go:build unix

package builtin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
)

func TestCommitExistingFileStageFailureKeepsTarget(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can bypass directory write permissions")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root.Name(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root.Name(), 0o700) })
	outcome, err := commitExistingFile(t.Context(), root, "target.txt", "new", "", nil)
	if err == nil || outcome != fileCommitNotCommitted {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	if got, err := root.ReadFile("target.txt"); err != nil || string(got) != "old" {
		t.Fatalf("target = %q, %v", got, err)
	}
	entries, err := os.ReadDir(root.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "target.txt" {
		t.Fatalf("staging file was not cleaned: %+v", entries)
	}
}

func TestCommitExistingFileRenameFailureKeepsTarget(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	outcome, err := commitExistingFile(t.Context(), root, "target.txt", "new", "", func() {
		// 用同名空目录替换暂存文件：目录不能覆盖普通文件，失败后须由提交逻辑清理。
		entries, err := os.ReadDir(root.Name())
		if err != nil {
			t.Fatal(err)
		}
		staging := ""
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".walle-write-") && strings.HasSuffix(entry.Name(), ".tmp") {
				staging = entry.Name()
				break
			}
		}
		if staging == "" {
			t.Fatal("staging file not found")
		}
		if err := root.Remove(staging); err != nil {
			t.Fatal(err)
		}
		if err := root.Mkdir(staging, 0o700); err != nil {
			t.Fatal(err)
		}
	})
	if err == nil || outcome != fileCommitNotCommitted {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	if got, err := root.ReadFile("target.txt"); err != nil || string(got) != "old" {
		t.Fatalf("target = %q, %v", got, err)
	}
	entries, err := os.ReadDir(root.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "target.txt" {
		t.Fatalf("staging file was not cleaned: %+v", entries)
	}
}

func TestCommitExistingFilePreservesSpecialModeBits(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(root.Name(), "target.txt")
	if err := root.WriteFile("target.txt", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o751|os.ModeSetuid|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	outcome, err := commitExistingFile(t.Context(), root, "target.txt", "new", "", nil)
	if err != nil || outcome != fileCommitCommitted {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid) == 0 {
		t.Fatalf("special mode bits lost: %v", info.Mode())
	}
}

func TestFileWriteStageFailureReleasesPendingForCorrectedRetry(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can bypass directory write permissions")
	}
	ws := t.TempDir()
	t.Cleanup(func() { _ = os.Chmod(ws, 0o700) })
	if err := os.WriteFile(filepath.Join(ws, "target.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	writer, err := NewFileWriteWithRecorder(ws, func(context.Context, *storage.RunFile) error { return nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	journal := &taskEffectReceiptJournal{}
	ctx := tools.WithRunContext(t.Context(), &tools.RunContext{
		PermissionMode: tools.PermAuto, RunID: "run", ConversationID: "conversation",
		Workspace: ws, WorkspaceMode: storage.WorkspaceBound, WorkspaceBound: true,
		OperationJournal: journal,
	})
	guard := &tools.GuardedTool{Entry: tools.Entry{
		Name: "file_write", Identity: "builtin:file_write", Risk: tools.RiskLow,
		Effect: tools.EffectReported, Tool: writer,
	}}
	if err := os.Chmod(ws, 0o500); err != nil {
		t.Fatal(err)
	}
	out, err := guard.InvokableRun(ctx, `{"path":"target.txt","content":"new"}`)
	if err != nil || !strings.Contains(out, "工具调用未执行") {
		t.Fatalf("stage failure = %q, %v", out, err)
	}
	if journal.result.Status != storage.TaskOperationFailed || !journal.result.NotStarted {
		t.Fatalf("stage failure receipt = %+v", journal.result)
	}
	if err := os.Chmod(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	out, err = guard.InvokableRun(ctx, `{"path":"target.txt","content":"new"}`)
	if err != nil || !strings.Contains(out, "已写入") {
		t.Fatalf("corrected retry = %q, %v", out, err)
	}
	if got, err := os.ReadFile(filepath.Join(ws, "target.txt")); err != nil || string(got) != "new" {
		t.Fatalf("target = %q, %v", got, err)
	}
}
