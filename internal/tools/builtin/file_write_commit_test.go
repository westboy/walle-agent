package builtin

import (
	"context"
	"errors"
	"os"
	"runtime"
	"testing"

	"walle-agent/internal/gitdiff"
)

func TestCommitExistingFileReplacesOnlyAfterCompleteStage(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	called := false
	outcome, err := commitExistingFile(t.Context(), root, "target.txt", "new", "", func() { called = true })
	if err != nil || outcome != fileCommitCommitted || !called {
		t.Fatalf("commit = %v, %v, callback=%v", outcome, err, called)
	}
	if got, err := root.ReadFile("target.txt"); err != nil || string(got) != "new" {
		t.Fatalf("target = %q, %v", got, err)
	}
	if runtime.GOOS != "windows" {
		info, err := root.Stat("target.txt")
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o640 {
			t.Fatalf("mode = %o, want 640", info.Mode().Perm())
		}
	}
	entries, err := os.ReadDir(root.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "target.txt" {
		t.Fatalf("staging file was not cleaned: %+v", entries)
	}
}

func TestCommitExistingFileCancelledBeforeStageKeepsTarget(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	outcome, err := commitExistingFile(ctx, root, "target.txt", "new", "", nil)
	if outcome != fileCommitNotCommitted || !errors.Is(err, context.Canceled) {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	if got, err := root.ReadFile("target.txt"); err != nil || string(got) != "old" {
		t.Fatalf("target = %q, %v", got, err)
	}
}

func TestCommitExistingFileRejectsStaleExpectedVersion(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("target.txt", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	expected, err := fingerprintFile(root, "target.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("target.txt", []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	outcome, err := commitExistingFile(t.Context(), root, "target.txt", "new", expected.sum, nil)
	if outcome != fileCommitNotCommitted || !errors.Is(err, gitdiff.ErrWriteConflict) {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	if got, err := root.ReadFile("target.txt"); err != nil || string(got) != "external" {
		t.Fatalf("target = %q, %v", got, err)
	}
}
