package services

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"walle-agent/internal/lifecycle"
)

func TestExportWorkspaceFileCopiesWithoutOpenWhitelist(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "notes.txt"), "plain text export")
	target := filepath.Join(t.TempDir(), "copied.txt")

	if err := NewFileService(workspace).ExportWorkspaceFile(fileTestConversationID, "notes.txt", target); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "plain text export" {
		t.Fatalf("exported data = %q", data)
	}
}

func TestExportWorkspaceFilePreservesPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows Chmod 仅映射只读位，ACL 由目标目录继承")
	}
	t.Run("新目标继承源权限", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		source := filepath.Join(workspace, "private.txt")
		writeFileTestFile(t, source, "private")
		if err := os.Chmod(source, 0o640); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "copy.txt")
		if err := NewFileService(workspace).ExportWorkspaceFile(fileTestConversationID, "private.txt", target); err != nil {
			t.Fatal(err)
		}
		assertFileTestPermission(t, target, 0o640)
	})

	t.Run("已有目标保留原权限", func(t *testing.T) {
		workspace := newFileTestWorkspace(t)
		writeFileTestFile(t, filepath.Join(workspace, "source.txt"), "source")
		target := filepath.Join(t.TempDir(), "existing.txt")
		writeFileTestFile(t, target, "old")
		if err := os.Chmod(target, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := NewFileService(workspace).ExportWorkspaceFile(fileTestConversationID, "source.txt", target); err != nil {
			t.Fatal(err)
		}
		assertFileTestPermission(t, target, 0o600)
		data, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "source" {
			t.Fatalf("existing target content = %q", data)
		}
	})
}

func TestExportWorkspaceFileSameFileShortCircuits(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	source := filepath.Join(workspace, "same.txt")
	writeFileTestFile(t, source, "unchanged")
	target := source
	if runtime.GOOS == "windows" {
		target = strings.ToUpper(source)
	}

	if err := NewFileService(workspace).ExportWorkspaceFile(fileTestConversationID, "same.txt", target); err != nil {
		t.Fatalf("same-file export error = %v", err)
	}
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "unchanged" {
		t.Fatalf("same-file export changed source to %q", data)
	}
}

func TestWorkspaceFileRejectsHeldHandleIdentityMismatch(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "report.docx"), "verified")
	replacement := filepath.Join(t.TempDir(), "replacement.docx")
	writeFileTestFile(t, replacement, "replacement")
	service := NewFileService(workspace)
	opened := false
	service.openFileDefaultApp = func(string, string) error {
		opened = true
		return nil
	}
	service.holdFileHandle = func(string) (*os.File, error) { return os.Open(replacement) }
	err := service.OpenWorkspaceFile(fileTestConversationID, "report.docx")
	if !errors.Is(err, errWorkspaceFilePathInvalid) || opened {
		t.Fatalf("held identity mismatch = %v, opened=%v", err, opened)
	}
	if strings.Contains(err.Error(), workspace) || strings.Contains(err.Error(), replacement) {
		t.Fatalf("identity mismatch leaked host path: %v", err)
	}
}

func TestWorkspaceFileUnsafePlatformErrorsRemainExplicit(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "report.docx"), "verified")
	service := NewFileService(workspace)
	service.openFileDefaultApp = func(string, string) error { return errWorkspaceFileOpenUnsafe }
	if err := service.OpenWorkspaceFile(fileTestConversationID, "report.docx"); !errors.Is(err, errWorkspaceFileOpenUnsafe) {
		t.Fatalf("open unsafe error = %v", err)
	}
	service.revealFile = func(string, string) error { return errWorkspaceFileRevealUnsafe }
	if err := service.RevealWorkspaceFile(fileTestConversationID, "report.docx"); !errors.Is(err, errWorkspaceFileRevealUnsafe) {
		t.Fatalf("reveal unsafe error = %v", err)
	}
}

func TestExportWorkspaceFileRejectsInvalidOrUnwritableTargets(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "source.txt"), "source")
	service := NewFileService(workspace)

	for _, test := range []struct {
		name   string
		target string
		want   error
	}{
		{name: "空路径", target: "", want: errExportTargetAbsolutePath},
		{name: "相对路径", target: "relative.txt", want: errExportTargetAbsolutePath},
		{name: "NUL", target: "bad\x00path", want: errExportTargetInvalid},
		{name: "目录", target: t.TempDir(), want: errExportTargetUnwritable},
		{name: "父目录不存在", target: filepath.Join(t.TempDir(), "missing", "copy.txt"), want: errExportTargetUnwritable},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := service.ExportWorkspaceFile(fileTestConversationID, "source.txt", test.target)
			if !errors.Is(err, test.want) {
				t.Fatalf("ExportWorkspaceFile target error = %v, want %v", err, test.want)
			}
			if strings.Contains(err.Error(), workspace) {
				t.Fatalf("target error leaked host path: %q", err.Error())
			}
		})
	}
}

func TestExportWorkspaceFileRejectsOversizedSource(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	source := filepath.Join(workspace, "large.bin")
	file, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(maxExportBytes + 1); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "large-copy.bin")

	err = NewFileService(workspace).ExportWorkspaceFile(fileTestConversationID, "large.bin", target)
	if !errors.Is(err, errExportTooLarge) {
		t.Fatalf("oversized export error = %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("oversized export created target: %v", err)
	}
}

func TestExportWorkspaceFileCanceledBeforeCopyLeavesNoArtifacts(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "source.txt"), "source")
	targetDir := t.TempDir()
	target := filepath.Join(targetDir, "copy.txt")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := NewFileService(workspace).exportWorkspaceFile(ctx, fileTestConversationID, "source.txt", target)
	if !errors.Is(err, errExportCanceled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled export error = %v", err)
	}
	if err.Error() != "导出已取消" {
		t.Fatalf("canceled export error = %q", err.Error())
	}
	entries, err := os.ReadDir(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("canceled export left artifacts: %+v", entries)
	}
}

func TestExportWorkspaceFileRejectedDuringShutdownAsCanceled(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "source.txt"), "source")
	manager := lifecycle.New()
	manager.BeginStop(context.Background())
	service := NewFileServiceWithLifecycle(workspace, nil, manager)
	target := filepath.Join(t.TempDir(), "copy.txt")

	err := service.ExportWorkspaceFile(fileTestConversationID, "source.txt", target)
	if !errors.Is(err, errExportCanceled) || !errors.Is(err, lifecycle.ErrStopping) {
		t.Fatalf("shutdown export error = %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("shutdown export created target: %v", err)
	}
}

func TestCopyExportFileChecksCancellationBetweenChunks(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := &cancelAfterReadReader{reader: strings.NewReader("payload"), cancel: cancel}
	var destination bytes.Buffer

	written, err := copyExportFile(ctx, &destination, source)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("copy error = %v, want context cancellation", err)
	}
	if written != 0 || destination.Len() != 0 {
		t.Fatalf("canceled chunk was written: count=%d data=%q", written, destination.String())
	}
}

type cancelAfterReadReader struct {
	reader io.Reader
	cancel context.CancelFunc
}

func (r *cancelAfterReadReader) Read(buffer []byte) (int, error) {
	count, err := r.reader.Read(buffer)
	r.cancel()
	return count, err
}

func assertFileTestPermission(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("permission for %s = %#o, want %#o", path, got, want)
	}
}
