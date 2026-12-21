package gitdiff

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestWriteHistoryRespectsBoundaries(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var history WriteHistory
	for _, test := range []struct{ name, old, next, state string }{
		{"created.txt", "", "first", "added"},
		{"empty.txt", "", "", "added"},
		{"unchanged.go", "same", "same", "unchanged"},
		{"binary.dat", "\x00bin", "text", "binary"},
		{"new.dat", "", "\x00bin", "binary"},
		{"oversize", "", strings.Repeat("x", maxSnapshotBytes+1), "too_large"},
		{"oversize-before", strings.Repeat("x", maxSnapshotBytes+1), "small", "too_large"},
		{".env.local", "secret", "updated", "excluded"},
	} {
		if test.old != "" {
			if err := root.WriteFile(test.name, []byte(test.old), 0600); err != nil {
				t.Fatal(err)
			}
		}
		capture, err := history.CaptureWrite(test.name, ReadVersion(root, test.name), test.next, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := capture.Commit()
		if got.State != test.state || (test.state != "added" && got.Content != "") {
			t.Fatalf("%s: %+v", test.name, got)
		}
	}
}

func TestWriteHistoryDoesNotAttributeInterveningChanges(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var h WriteHistory
	first, err := h.CaptureWrite("file", ReadVersion(root, "file"), "first", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	first.Commit()
	if err := root.WriteFile("file", []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	last, err := h.CaptureWrite("file", ReadVersion(root, "file"), "final", false, nil)
	if !errors.Is(err, ErrWriteConflict) || last != nil {
		t.Fatalf("intervening edit accepted: %v", err)
	}
}

func TestWriteReservationAbortReleasesPending(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("x", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var h WriteHistory
	first, err := h.CaptureWrite("x", ReadVersion(root, "x"), "new", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	first.Abort()
	first.Abort()
	second, err := h.CaptureWrite("x", ReadVersion(root, "x"), "new", false, nil)
	if err != nil {
		t.Fatalf("aborted reservation blocked retry: %v", err)
	}
	first.Abort()
	if _, err := h.CaptureWrite("x", ReadVersion(root, "x"), "other", false, nil); !errors.Is(err, ErrWriteConflict) {
		t.Fatalf("stale abort released the newer reservation: %v", err)
	}
	if patch := second.Commit(); patch.State != "modified" || patch.AfterHash == "" {
		t.Fatalf("retry patch = %+v", patch)
	}
}

func TestWriteReservationCommitIsIdempotentAndAbortPreservesHistory(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("x", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	var h WriteHistory
	reservation, err := h.CaptureWrite("x", ReadVersion(root, "x"), "new", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := reservation.Commit()
	second := reservation.Commit()
	if first != second {
		t.Fatalf("commit is not idempotent: %+v != %+v", first, second)
	}
	reservation.Abort()
	if got := h.WrittenHashes()["x"]; got != first.AfterHash {
		t.Fatalf("abort cleared committed history: %q != %q", got, first.AfterHash)
	}
}

func TestWriteHistoryNormalizesWindowsCase(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows path casing")
	}
	var history WriteHistory
	first, err := history.CaptureWrite("Foo.txt", FileVersion{Text: "old"}, "first", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	patch := first.Commit()
	if _, err := history.CaptureWrite("foo.txt", FileVersion{Text: "external"}, "second", false, nil); !errors.Is(err, ErrWriteConflict) {
		t.Fatalf("case variant bypassed conflict: %v", err)
	}
	if got := history.WrittenHashes()["Foo.txt"]; got != patch.AfterHash {
		t.Fatalf("display path casing changed: %q", got)
	}
}

func TestManagedRebaseRemainsMonitored(t *testing.T) {
	var history WriteHistory
	first, err := history.CaptureWrite("a.txt", FileVersion{Text: "old"}, "first", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	patch := first.Commit()
	history.CaptureManagedRebase("a.txt", "rebased").Commit()
	hashes := history.WrittenHashes()
	if hashes["a.txt"] == "" || hashes["a.txt"] == patch.AfterHash {
		t.Fatalf("rebase hash not monitored: %#v", hashes)
	}
	if _, err := history.CaptureWrite("a.txt", FileVersion{Text: "stale"}, "next", false, nil); !errors.Is(err, ErrWriteConflict) {
		t.Fatalf("stale write after rebase allowed: %v", err)
	}
}
