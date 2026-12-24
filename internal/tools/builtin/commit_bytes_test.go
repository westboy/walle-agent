package builtin

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"walle-agent/internal/gitdiff"
)

func TestCommitBytesCreatesNestedFileAndCleansStaging(t *testing.T) {
	root := openCommitBytesTestRoot(t)
	data := []byte{0x00, 0xff, 'w', 'a', 'l', 'l', 'e', '\n'}
	called := 0
	outcome, err := commitBytesFile(t.Context(), root, filepath.Join("output", "nested", "document.bin"), data, false, "", func() error {
		called++
		return nil
	})
	if err != nil || outcome != fileCommitCommitted {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	if called != 1 {
		t.Fatalf("beforeCommit calls = %d, want 1", called)
	}
	got, err := root.ReadFile(filepath.Join("output", "nested", "document.bin"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("content = %v, %v", got, err)
	}
	info, err := root.Stat(filepath.Join("output", "nested", "document.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %o, want 644", info.Mode().Perm())
	}
	assertNoCommitBytesStaging(t, root.Name())
}

func TestCommitBytesConcurrentCreatesAllowOnlyOneSuccess(t *testing.T) {
	root := openCommitBytesTestRoot(t)
	type result struct {
		outcome fileCommitOutcome
		err     error
		data    []byte
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, data := range [][]byte{[]byte("first writer"), []byte("second writer")} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			outcome, err := commitBytesFile(t.Context(), root, "contended.bin", data, false, "", nil)
			results <- result{outcome: outcome, err: err, data: data}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	successes := 0
	var winner []byte
	for result := range results {
		if result.outcome == fileCommitCommitted && result.err == nil {
			successes++
			winner = result.data
			continue
		}
		if result.outcome != fileCommitNotCommitted || !errors.Is(result.err, gitdiff.ErrWriteConflict) {
			t.Fatalf("losing commit = %v, %v", result.outcome, result.err)
		}
	}
	if successes != 1 {
		t.Fatalf("successful commits = %d, want 1", successes)
	}
	got, err := root.ReadFile("contended.bin")
	if err != nil || !bytes.Equal(got, winner) {
		t.Fatalf("content = %q, winner = %q, err = %v", got, winner, err)
	}
	assertNoCommitBytesStaging(t, root.Name())
}

func TestCommitBytesExpectedExistsReplacesExistingFile(t *testing.T) {
	root := openCommitBytesTestRoot(t)
	if err := root.WriteFile("document.bin", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectedHash := commitBytesTestHash(t, root, "document.bin")
	data := []byte{0x00, 0x01, 0xfe, 0xff}
	called := 0
	outcome, err := commitBytesFile(t.Context(), root, "document.bin", data, true, expectedHash, func() error {
		called++
		return nil
	})
	if err != nil || outcome != fileCommitCommitted || called != 1 {
		t.Fatalf("commit = %v, %v, callback calls = %d", outcome, err, called)
	}
	got, err := root.ReadFile("document.bin")
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("content = %v, %v", got, err)
	}
	assertNoCommitBytesStaging(t, root.Name())
}

func TestCommitBytesRejectsStaleExpectedHash(t *testing.T) {
	root := openCommitBytesTestRoot(t)
	if err := root.WriteFile("document.bin", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectedHash := commitBytesTestHash(t, root, "document.bin")
	if err := root.WriteFile("document.bin", []byte("external"), 0o600); err != nil {
		t.Fatal(err)
	}
	called := false
	outcome, err := commitBytesFile(t.Context(), root, "document.bin", []byte("new"), true, expectedHash, func() error {
		called = true
		return nil
	})
	if outcome != fileCommitNotCommitted || !errors.Is(err, gitdiff.ErrWriteConflict) || called {
		t.Fatalf("commit = %v, %v, callback=%v", outcome, err, called)
	}
	got, err := root.ReadFile("document.bin")
	if err != nil || string(got) != "external" {
		t.Fatalf("content = %q, %v", got, err)
	}
	assertNoCommitBytesStaging(t, root.Name())
}

func TestCommitBytesRechecksFingerprintAfterBeforeCommit(t *testing.T) {
	root := openCommitBytesTestRoot(t)
	if err := root.WriteFile("document.bin", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	expectedHash := commitBytesTestHash(t, root, "document.bin")
	called := 0
	outcome, err := commitBytesFile(t.Context(), root, "document.bin", []byte("new"), true, expectedHash, func() error {
		called++
		return root.WriteFile("document.bin", []byte("external"), 0o600)
	})
	if outcome != fileCommitNotCommitted || !errors.Is(err, gitdiff.ErrWriteConflict) || called != 1 {
		t.Fatalf("commit = %v, %v, callback calls = %d", outcome, err, called)
	}
	got, err := root.ReadFile("document.bin")
	if err != nil || string(got) != "external" {
		t.Fatalf("content = %q, %v", got, err)
	}
	assertNoCommitBytesStaging(t, root.Name())
}

func TestCommitBytesOverwriteDoesNotInheritSpecialModeBits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose POSIX setuid/setgid/sticky mode bits")
	}
	root := openCommitBytesTestRoot(t)
	if err := root.WriteFile("document.bin", []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Chmod("document.bin", 0o755|os.ModeSetuid|os.ModeSetgid|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	expectedHash := commitBytesTestHash(t, root, "document.bin")
	outcome, err := commitBytesFile(t.Context(), root, "document.bin", []byte("new"), true, expectedHash, nil)
	if err != nil || outcome != fileCommitCommitted {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	info, err := root.Lstat("document.bin")
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		t.Fatalf("special mode bits were inherited: %v", info.Mode())
	}
}

func TestCommitBytesRejectsParentSymlink(t *testing.T) {
	root := openCommitBytesTestRoot(t)
	realDir := t.TempDir()
	alias := filepath.Join(root.Name(), "alias")
	if runtime.GOOS == "windows" {
		// 普通 Windows 用户不能创建符号链接，但可创建 Junction；两者都必须被拒绝。
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", alias, realDir).CombinedOutput(); err != nil {
			t.Skipf("无法创建测试用目录 Junction: %v: %s", err, output)
		}
	} else if err := os.Symlink(realDir, alias); err != nil {
		t.Skipf("无法创建测试用符号链接: %v", err)
	}
	outcome, err := commitBytesFile(t.Context(), root, filepath.Join("alias", "nested", "document.bin"), []byte("data"), false, "", nil)
	if err == nil || outcome != fileCommitNotCommitted {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	if _, err := os.Lstat(filepath.Join(realDir, "nested", "document.bin")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("symlink target was modified: %v", err)
	}
	assertNoCommitBytesStaging(t, root.Name())
}

func TestCommitBytesBeforeCommitErrorDoesNotLandTarget(t *testing.T) {
	for _, expectedExists := range []bool{false, true} {
		name := "create"
		if expectedExists {
			name = "replace"
		}
		t.Run(name, func(t *testing.T) {
			root := openCommitBytesTestRoot(t)
			path := filepath.Join("output", "document.bin")
			expectedHash := ""
			if expectedExists {
				if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := root.WriteFile(path, []byte("old"), 0o600); err != nil {
					t.Fatal(err)
				}
				expectedHash = commitBytesTestHash(t, root, path)
			}
			reviewErr := errors.New("workspace changed")
			called := 0
			outcome, err := commitBytesFile(t.Context(), root, path, []byte("new"), expectedExists, expectedHash, func() error {
				called++
				return reviewErr
			})
			if outcome != fileCommitNotCommitted || !errors.Is(err, reviewErr) || called != 1 {
				t.Fatalf("commit = %v, %v, callback calls = %d", outcome, err, called)
			}
			got, readErr := root.ReadFile(path)
			if expectedExists {
				if readErr != nil || string(got) != "old" {
					t.Fatalf("existing target = %q, %v", got, readErr)
				}
			} else if !errors.Is(readErr, fs.ErrNotExist) {
				t.Fatalf("new target read error = %v, want not exist", readErr)
			}
			assertNoCommitBytesStaging(t, root.Name())
		})
	}
}

func TestCommitBytesTargetAppearingBeforeLinkIsConflictAndCleansStaging(t *testing.T) {
	root := openCommitBytesTestRoot(t)
	outcome, err := commitBytesFile(t.Context(), root, "contended.bin", []byte("new"), false, "", func() error {
		return root.WriteFile("contended.bin", []byte("external"), 0o600)
	})
	if outcome != fileCommitNotCommitted || !errors.Is(err, gitdiff.ErrWriteConflict) {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	got, err := root.ReadFile("contended.bin")
	if err != nil || string(got) != "external" {
		t.Fatalf("content = %q, %v", got, err)
	}
	assertNoCommitBytesStaging(t, root.Name())
}

func TestCommitBytesCancelledBeforeCommitDoesNotLandTarget(t *testing.T) {
	root := openCommitBytesTestRoot(t)
	ctx, cancel := context.WithCancel(t.Context())
	outcome, err := commitBytesFile(ctx, root, "document.bin", []byte("data"), false, "", func() error {
		cancel()
		return nil
	})
	if outcome != fileCommitNotCommitted || !errors.Is(err, context.Canceled) {
		t.Fatalf("commit = %v, %v", outcome, err)
	}
	if _, err := root.Lstat("document.bin"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("target stat error = %v, want not exist", err)
	}
	assertNoCommitBytesStaging(t, root.Name())
}

func openCommitBytesTestRoot(t *testing.T) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func commitBytesTestHash(t *testing.T, root *os.Root, path string) string {
	t.Helper()
	fingerprint, err := fingerprintFile(root, path)
	if err != nil {
		t.Fatal(err)
	}
	return fingerprint.sum
}

func assertNoCommitBytesStaging(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), ".walle-write-") {
			t.Errorf("staging file was not cleaned: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
