package gitdiff

import (
	"errors"
	"os"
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
		got := capture()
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
	first()
	if err := root.WriteFile("file", []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	last, err := h.CaptureWrite("file", ReadVersion(root, "file"), "final", false, nil)
	if !errors.Is(err, ErrWriteConflict) || last != nil {
		t.Fatalf("intervening edit accepted: %v", err)
	}
}
