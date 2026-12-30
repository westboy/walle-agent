package browser

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureProfileDirCreatesIsolatedDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "browser")
	profile, err := ensureProfileDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "profile"); profile != want {
		t.Fatalf("profile = %q, want %q", profile, want)
	}
	info, err := os.Stat(profile)
	if err != nil || !info.IsDir() {
		t.Fatalf("profile directory = %v, %v", info, err)
	}
}

func TestEnsureProfileDirRejectsFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "browser")
	if err := os.WriteFile(root, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ensureProfileDir(root)
	if !errors.Is(err, ErrStartFailed) {
		t.Fatalf("error = %v, want ErrStartFailed", err)
	}
}

func TestEnsureProfileDirRejectsSymbolicLink(t *testing.T) {
	root := filepath.Join(t.TempDir(), "browser")
	target := t.TempDir()
	if err := os.Symlink(target, root); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	_, err := ensureProfileDir(root)
	if !errors.Is(err, ErrStartFailed) {
		t.Fatalf("error = %v, want ErrStartFailed", err)
	}
}
