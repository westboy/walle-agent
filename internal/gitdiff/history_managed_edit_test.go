package gitdiff

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCaptureManagedEditRejectsSnapshotLimitBeforeBackup(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	original := "a\r\nb" + strings.Repeat("z", maxSnapshotBytes-4)
	if err := root.WriteFile("x", []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	expanded := "X\r\n\r\nY" + strings.Repeat("z", maxSnapshotBytes-4)
	saved := 0
	capture, err := (&WriteHistory{}).CaptureManagedEdit("x", ReadVersion(root, "x"), expanded, func(string) (string, error) {
		saved++
		return "hash", nil
	})
	if !errors.Is(err, ErrSnapshotLimit) || capture != nil || saved != 0 {
		t.Fatalf("expanded edit = %v, saved %d", err, saved)
	}
}

func TestCaptureManagedEditRejectsLineAndBaselineLimits(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("x", []byte("ab"), 0o600); err != nil {
		t.Fatal(err)
	}
	version := ReadVersion(root, "x")
	if capture, err := (&WriteHistory{}).CaptureManagedEdit("x", version, strings.Repeat("x\n", 10001), func(string) (string, error) {
		return "hash", nil
	}); !errors.Is(err, ErrSnapshotLimit) || capture != nil {
		t.Fatalf("line limit = %v", err)
	}
	h := &WriteHistory{bytes: (4 << 20) - 1}
	if capture, err := h.CaptureManagedEdit("x", version, "small", func(string) (string, error) {
		return "hash", nil
	}); !errors.Is(err, ErrSnapshotLimit) || capture != nil {
		t.Fatalf("baseline limit = %v", err)
	}
}

func TestCaptureManagedEditRejectsUnavailableBaseline(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("x", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &WriteHistory{files: map[string]*baseline{"x": {unavailable: "too_large"}}}
	if capture, err := h.CaptureManagedEdit("x", ReadVersion(root, "x"), "new", func(string) (string, error) {
		return "hash", nil
	}); !errors.Is(err, ErrSnapshotLimit) || capture != nil {
		t.Fatalf("unavailable baseline = %v", err)
	}
}

func TestCaptureManagedEditRequiresBackupFunction(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("x", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if capture, err := (&WriteHistory{}).CaptureManagedEdit("x", ReadVersion(root, "x"), "new", nil); !errors.Is(err, ErrSnapshotBackupUnavailable) || capture != nil {
		t.Fatalf("missing backup = %v", err)
	}
}

func TestCaptureManagedEditPreservesUndoEvidence(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("x", []byte("a\r\nb\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &WriteHistory{}
	capture, err := h.CaptureManagedEdit("x", ReadVersion(root, "x"), "c\r\nd\r\n", func(text string) (string, error) {
		if text != "a\r\nb\r\n" {
			t.Fatalf("backup text = %q", text)
		}
		return "before", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	patch := capture.Commit()
	if patch.State != "modified" || patch.BeforeHash != "before" || patch.AfterHash == "" {
		t.Fatalf("patch = %+v", patch)
	}
}

func TestCaptureManagedEditReservesAggregateBaseline(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{"a", "b"} {
		if err := root.WriteFile(name, []byte("ab"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := &WriteHistory{bytes: (4 << 20) - 2}
	release := make(chan struct{})
	time.AfterFunc(25*time.Millisecond, func() { close(release) })
	save := func(string) (string, error) {
		<-release
		return "hash", nil
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			capture, err := h.CaptureManagedEdit(name, ReadVersion(root, name), "new", save)
			if err == nil {
				capture.Commit()
			}
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	var succeeded, limited int
	for err := range errs {
		if err == nil {
			succeeded++
		} else if errors.Is(err, ErrSnapshotLimit) {
			limited++
		} else {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if succeeded != 1 || limited != 1 {
		t.Fatalf("concurrent baseline results: succeeded %d limited %d", succeeded, limited)
	}
}

func TestCaptureWriteRejectsConcurrentFirstWriteToSamePath(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("x", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &WriteHistory{}
	release := make(chan struct{})
	time.AfterFunc(25*time.Millisecond, func() { close(release) })
	save := func(string) (string, error) {
		<-release
		return "hash", nil
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			capture, err := h.CaptureWrite("x", ReadVersion(root, "x"), "new", false, save)
			if err == nil {
				capture.Commit()
			}
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	var succeeded, conflicts int
	for err := range errs {
		if err == nil {
			succeeded++
		} else if errors.Is(err, ErrWriteConflict) {
			conflicts++
		} else {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if succeeded != 1 || conflicts != 1 {
		t.Fatalf("same-path results: succeeded %d conflicts %d", succeeded, conflicts)
	}
}
