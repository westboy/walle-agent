//go:build windows

package webview2poc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareProfileDirTemporaryOwnership(t *testing.T) {
	dir, owns, err := prepareProfileDir("")
	if err != nil {
		t.Fatalf("prepareProfileDir returned error: %v", err)
	}
	if !owns {
		t.Fatal("prepareProfileDir temporary directory ownership = false, want true")
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat temporary profile: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("temporary profile is not a directory")
	}
}

func TestPrepareProfileDirPersistentOwnership(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile")
	got, owns, err := prepareProfileDir(dir)
	if err != nil {
		t.Fatalf("prepareProfileDir returned error: %v", err)
	}
	if owns {
		t.Fatal("prepareProfileDir persistent directory ownership = true, want false")
	}
	if got != dir {
		t.Fatalf("prepareProfileDir path = %q, want %q", got, dir)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("stat persistent profile: %v", err)
	}
}
