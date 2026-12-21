//go:build windows

package builtin

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/tools"

	"golang.org/x/sys/windows"
)

func lockWindowsFile(t *testing.T, path string) windows.Handle {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return handle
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
	var lock windows.Handle
	outcome, err := commitExistingFile(t.Context(), root, "target.txt", "new", "", func() {
		lock = lockWindowsFile(t, filepath.Join(root.Name(), "target.txt"))
	})
	if lock != 0 {
		_ = windows.CloseHandle(lock)
	}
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

func TestCommitExistingFileUnknownRenameResultIsNotRetried(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var lock windows.Handle
	outcome, err := commitExistingFile(t.Context(), root, "target.txt", "new", "", func() {
		if err := root.Rename("target.txt", "old.txt"); err != nil {
			t.Fatal(err)
		}
		if err := root.WriteFile("target.txt", []byte("external"), 0o600); err != nil {
			t.Fatal(err)
		}
		lock = lockWindowsFile(t, filepath.Join(root.Name(), "target.txt"))
	})
	if lock != 0 {
		_ = windows.CloseHandle(lock)
	}
	if err == nil || outcome != fileCommitUnknown {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	if got, err := root.ReadFile("target.txt"); err != nil || string(got) != "external" {
		t.Fatalf("target = %q, %v", got, err)
	}
	entries, err := os.ReadDir(root.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".walle-write-") {
			if err := os.Remove(filepath.Join(root.Name(), entry.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestFileWriteOriginalReadSharingViolationIsNotScopeChange(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "target.txt")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(lock)
	writer, err := NewFileWrite(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = writer.InvokableRun(t.Context(), `{"path":"target.txt","oldText":"old","content":"new"}`)
	if !errors.Is(err, tools.ErrToolNotStarted) || errors.Is(err, tools.ErrOperationScope) {
		t.Fatalf("sharing violation error = %v", err)
	}
}
