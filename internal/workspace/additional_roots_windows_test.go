//go:build windows

package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestAdditionalRootCanonicalizesNonBMPPath(t *testing.T) {
	resolver, conversation, _ := newAdditionalRootFixture(t)
	path := filepath.Join(t.TempDir(), "附加😀")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := resolver.AddRoot(context.Background(), conversation.ID, path, "")
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := resolver.ResolveRoot(context.Background(), conversation.ID, root.ID)
	if err != nil || resolved.Path != path {
		t.Fatalf("non-BMP root = %+v, %v, want %q", resolved, err, path)
	}
}

func TestAdditionalRootJunctionCanonicalizesOnlyAfterAdd(t *testing.T) {
	resolver, conversation, primary := newAdditionalRootFixture(t)
	target := t.TempDir()
	link := filepath.Join(primary, "_hlc")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("无法创建 Junction: %v, %s", err, output)
	}
	if _, _, err := resolver.ResolveAbsolutePath(context.Background(), conversation.ID, filepath.Join(link, "x")); err == nil {
		t.Fatal("junction path resolved before explicit authorization")
	}
	added, err := resolver.AddRoot(context.Background(), conversation.ID, link, "symlink")
	if err != nil {
		t.Fatal(err)
	}
	wantTarget, _, err := CanonicalizeDirectory(target)
	if err != nil || added.Path != wantTarget || added.Source != "symlink" {
		t.Fatalf("added junction = %+v, %v, want target %q", added, err, wantTarget)
	}
	root, relative, err := resolver.ResolveAbsolutePath(context.Background(), conversation.ID, filepath.Join(wantTarget, "x"))
	if err != nil || root.ID != added.ID || relative != "x" {
		t.Fatalf("authorized junction root = %+v, %q, %v", root, relative, err)
	}
}
