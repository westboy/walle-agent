package workspace

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/storage"
)

func TestUndoRollsBackOnCommitFailure(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("after")))
	files := []storage.FileUndo{{Path: "edit.txt", AfterHash: hash, Original: []byte("before")}, {Path: "new.txt", AfterHash: hash, Created: true}}
	for _, item := range files {
		if err := root.WriteFile(item.Path, []byte("after"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	failure := errors.New("commit failed")
	err = UndoFiles(root, files, func() error {
		got, err := root.ReadFile("edit.txt")
		if err != nil || string(got) != "before" {
			t.Fatalf("before commit: %q %v", got, err)
		}
		if _, err := root.Stat("new.txt"); !os.IsNotExist(err) {
			t.Fatalf("new file still present: %v", err)
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	for _, item := range files {
		got, err := root.ReadFile(item.Path)
		if err != nil || string(got) != "after" {
			t.Fatalf("after rollback: %q %v", got, err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatalf("temporary files: %v, %v", entries, err)
	}
}

func TestUndoRejectsSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(target, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	f := storage.FileUndo{Path: "link", AfterHash: fmt.Sprintf("%x", sha256.Sum256([]byte("after"))), Created: true}
	if err := UndoFiles(root, []storage.FileUndo{f}, func() error { t.Fatal("unexpected commit"); return nil }); err == nil {
		t.Fatal("symlink accepted")
	}
}
