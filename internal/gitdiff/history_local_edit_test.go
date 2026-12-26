package gitdiff

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"testing"
)

func shaHexOf(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestCaptureLocalEditDriftUsesRebaseAndUpdatesBaseline(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("A.java", []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &WriteHistory{}
	save := func(string) (string, error) { return "snap-hash", nil }
	r1, err := h.CaptureWrite("A.java", ReadVersion(root, "A.java"), "a", false, save)
	if err != nil {
		t.Fatal(err)
	}
	r1.Commit()

	// 模拟外部构建工具（如 Spotless）在两次写入之间格式化文件。
	if err := root.WriteFile("A.java", []byte("fmt(a)\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	content := "fmt(a)+edit"
	r2, err := h.CaptureLocalEdit("A.java", ReadVersion(root, "A.java"), content, save)
	if err != nil || r2 == nil {
		t.Fatalf("CaptureLocalEdit drift = %v, %v", r2, err)
	}
	if patch := r2.Commit(); patch.State != "excluded" {
		t.Fatalf("rebase patch state = %+v, want excluded", patch)
	}
	hashes := h.WrittenHashes()
	if hashes["A.java"] != shaHexOf(content) {
		t.Fatalf("WrittenHashes = %v, want %s", hashes, shaHexOf(content))
	}
	// 基线一旦发生分叉重定基，本 Run 内后续差异持续保持 excluded 归因（避免混入外部改动），但 WrittenHashes 基线哈希照常前进。
	if err := root.WriteFile("A.java", []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	r3, err := h.CaptureLocalEdit("A.java", ReadVersion(root, "A.java"), content+"-2", save)
	if err != nil {
		t.Fatal(err)
	}
	if patch := r3.Commit(); patch.State != "excluded" {
		t.Fatalf("rebased baseline should keep excluded attribution within run: %+v", patch)
	}
	if hashes := h.WrittenHashes(); hashes["A.java"] != shaHexOf(content+"-2") {
		t.Fatalf("post-rebase WrittenHashes = %v, want %s", hashes, shaHexOf(content+"-2"))
	}
}

func TestCaptureLocalEditNoDriftPreservesSnapshotBackup(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("x.txt", []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &WriteHistory{}
	saved := 0
	save := func(text string) (string, error) {
		saved++
		if text != "hello" {
			t.Fatalf("backup text = %q, want hello", text)
		}
		return shaHexOf(text), nil
	}
	r1, err := h.CaptureLocalEdit("x.txt", ReadVersion(root, "x.txt"), "hello world", save)
	if err != nil {
		t.Fatal(err)
	}
	if patch := r1.Commit(); patch.State != "modified" || patch.BeforeHash != shaHexOf("hello") {
		t.Fatalf("first local edit patch = %+v", patch)
	}
	if saved != 1 {
		t.Fatalf("save calls = %d, want 1", saved)
	}
	if err := root.WriteFile("x.txt", []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	r2, err := h.CaptureLocalEdit("x.txt", ReadVersion(root, "x.txt"), "hello world!", save)
	if err != nil {
		t.Fatal(err)
	}
	if patch := r2.Commit(); patch.State != "modified" || patch.State == "excluded" {
		t.Fatalf("non-drift local edit must keep snapshot attribution: %+v", patch)
	}
	if saved != 1 {
		t.Fatalf("existing baseline must not re-save original backup: saved=%d", saved)
	}
}

func TestCaptureLocalEditRejectsPendingAndSnapshotLimit(t *testing.T) {
	pending := &WriteHistory{files: map[string]*baseline{"x": {unavailable: "pending"}}}
	if r, err := pending.CaptureLocalEdit("x", FileVersion{Text: "a"}, "b", nil); !errors.Is(err, ErrWriteConflict) || r != nil {
		t.Fatalf("pending reservation = %v, %v, want ErrWriteConflict", r, err)
	}
	limited := &WriteHistory{files: map[string]*baseline{"x": {unavailable: "too_large"}}}
	if r, err := limited.CaptureLocalEdit("x", FileVersion{Text: "a"}, "b", nil); !errors.Is(err, ErrSnapshotLimit) || r != nil {
		t.Fatalf("unavailable baseline = %v, %v, want ErrSnapshotLimit", r, err)
	}
}

func TestCaptureWriteStillConflictsOnExternalDrift(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("a.txt", []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &WriteHistory{}
	r1, err := h.CaptureWrite("a.txt", ReadVersion(root, "a.txt"), "a", false, func(string) (string, error) { return "h0", nil })
	if err != nil {
		t.Fatal(err)
	}
	r1.Commit()

	if err := root.WriteFile("a.txt", []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := h.CaptureWrite("a.txt", ReadVersion(root, "a.txt"), "a2", false, nil); !errors.Is(err, ErrWriteConflict) || r != nil {
		t.Fatalf("full overwrite on drift = %v, %v, want ErrWriteConflict", r, err)
	}
	if hashes := h.WrittenHashes(); hashes["a.txt"] != shaHexOf("a") {
		t.Fatalf("failed capture must not advance baseline: %v", hashes)
	}
}
