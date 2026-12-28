package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClassifyShellReadOnlyWhitelist(t *testing.T) {
	workspace := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workspace, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{
		"ls",
		"ls -la",
		"ls docs",
		"cat README.md",
		`cat "docs/My File.md"`,
		"head -n 20 README.md",
		"tail -n 5 README.md",
		"wc -l README.md",
		"pwd",
		"whoami",
		"hostname",
		"uname -a",
		"date",
		"echo hello",
		"go version",
		"node --version",
		"git --version",
	} {
		verdict := ClassifyShellReadOnly(workspace, workspace, command)
		if !verdict.ReadOnly {
			t.Fatalf("command %q should be read-only, got %+v", command, verdict)
		}
	}
}

func TestClassifyShellReadOnlyRejectsShellSyntax(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{
		"",
		"cat README.md && rm -rf .",
		"cat README.md | head -n 1",
		"echo x > README.md",
		"echo x >> README.md",
		"ls; rm -rf .",
		"ls $(whoami)",
		"cat $HOME/.ssh/id_rsa",
		"cat %USERPROFILE%/x",
		"ls *.go",
		"ls ?.go",
		"ls ~",
		"bash -c \"cat README.md\"",
		"cmd /c dir",
		"powershell -Command dir",
		"go test ./...",
		"rm -rf build",
		"cat README.md\nrm -rf .",
		"ls ..",
		"ls /etc",
		"ls C:/Windows",
		"cat ../outside.txt",
		"cat docs/../../outside.txt",
		"tail -f README.md",
		"ls --color=auto",
		"cat --pre=x README.md",
		"unknown-tool README.md",
		"./ls",
		"FOO=bar ls",
	} {
		verdict := ClassifyShellReadOnly(workspace, workspace, command)
		if verdict.ReadOnly {
			t.Fatalf("command %q must not be read-only, got %+v", command, verdict)
		}
	}
}

func TestClassifyShellReadOnlyUsesSubdirectory(t *testing.T) {
	workspace := t.TempDir()
	docs := filepath.Join(workspace, "docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "guide.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if verdict := ClassifyShellReadOnly(workspace, docs, "cat guide.md"); !verdict.ReadOnly {
		t.Fatalf("relative path inside subdirectory should be read-only: %+v", verdict)
	}
	if verdict := ClassifyShellReadOnly(workspace, docs, "cat ../README.md"); verdict.ReadOnly {
		t.Fatalf("parent traversal must be rejected: %+v", verdict)
	}
}

func TestClassifyShellReadOnlyRejectsSymlinkEscape(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(target, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workspace, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if verdict := ClassifyShellReadOnly(workspace, workspace, "cat link.txt"); verdict.ReadOnly {
		t.Fatalf("symlink escape must not be read-only: %+v", verdict)
	}
}
