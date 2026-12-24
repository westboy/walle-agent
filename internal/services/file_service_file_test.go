package services

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/storage"
	workspacepkg "walle-agent/internal/workspace"
)

func TestFileServiceOpenWorkspaceFileExtensionWhitelist(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	service := NewFileService(workspace)
	var opened []string
	service.openFileDefaultApp = func(_ string, path string) error {
		opened = append(opened, path)
		return nil
	}

	for _, extension := range []string{".docx", ".xlsx", ".pdf", ".pptx", ".odt", ".ods", ".odp", ".DOCX"} {
		path := "report" + extension
		writeFileTestFile(t, filepath.Join(workspace, path), "document")
		if err := service.OpenWorkspaceFile(fileTestConversationID, path); err != nil {
			t.Fatalf("OpenWorkspaceFile(%q) error = %v", path, err)
		}
	}
	if len(opened) != 8 {
		t.Fatalf("opened %d files, want 8", len(opened))
	}

	for _, name := range []string{
		"macro.docm", "macro.xlsm", "macro.pptm", "macro.xltm", "old.doc", "old.xls",
		"program.exe", "script.bat", "script.ps1", "shortcut.lnk", "shortcut.url",
		"shortcut.appref-ms", "registry.reg", "notes.txt", "unknown",
	} {
		writeFileTestFile(t, filepath.Join(workspace, name), "content")
		err := service.OpenWorkspaceFile(fileTestConversationID, name)
		if !errors.Is(err, errWorkspaceFileType) {
			t.Fatalf("OpenWorkspaceFile(%q) error = %v, want type rejection", name, err)
		}
		if err.Error() != "该文件类型不支持在聊天卡片中直接打开，请在右侧文件树中定位后自行核对" {
			t.Fatalf("type rejection leaked details: %q", err.Error())
		}
	}
	if len(opened) != 8 {
		t.Fatalf("rejected formats reached launcher; calls = %d", len(opened))
	}
}

func TestFileServiceOpenAndRevealCapturePrimaryFileArguments(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "nested", "季度报告.DOCX"), "document")
	writeFileTestFile(t, filepath.Join(workspace, "nested", "script.ps1"), "Write-Output ok")
	service := NewFileService(workspace)
	var openWorkspace, openPath, revealWorkspace, revealPath string
	service.openFileDefaultApp = func(root, path string) error {
		openWorkspace, openPath = root, path
		return nil
	}
	service.revealFile = func(root, path string) error {
		revealWorkspace, revealPath = root, path
		return nil
	}

	if err := service.OpenWorkspaceFile(fileTestConversationID, "nested/季度报告.DOCX"); err != nil {
		t.Fatal(err)
	}
	if err := service.RevealWorkspaceFile(fileTestConversationID, "nested/script.ps1"); err != nil {
		t.Fatalf("RevealWorkspaceFile must not use the open whitelist: %v", err)
	}
	canonical, _, err := workspacepkg.CanonicalizeDirectory(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if openWorkspace != canonical || openPath != filepath.Join(canonical, "nested", "季度报告.DOCX") {
		t.Fatalf("open arguments = (%q, %q)", openWorkspace, openPath)
	}
	if revealWorkspace != canonical || revealPath != filepath.Join(canonical, "nested", "script.ps1") {
		t.Fatalf("reveal arguments = (%q, %q)", revealWorkspace, revealPath)
	}
}

func TestFileServiceFileMethodsRejectInvalidPathsBeforeLaunch(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "report.docx"), "document")
	service := NewFileService(workspace)
	service.openFileDefaultApp = func(string, string) error {
		t.Fatal("invalid path reached opener")
		return nil
	}
	service.revealFile = func(string, string) error {
		t.Fatal("invalid path reached reveal")
		return nil
	}
	target := filepath.Join(t.TempDir(), "export.docx")

	for _, path := range []string{"", ".", "..", "../outside.docx", filepath.Join(workspace, "report.docx"), "bad\x00path.docx"} {
		if err := service.OpenWorkspaceFile(fileTestConversationID, path); !errors.Is(err, errWorkspaceFilePathInvalid) {
			t.Fatalf("OpenWorkspaceFile(%q) error = %v, want invalid path", path, err)
		}
		if err := service.RevealWorkspaceFile(fileTestConversationID, path); !errors.Is(err, errWorkspaceFilePathInvalid) {
			t.Fatalf("RevealWorkspaceFile(%q) error = %v, want invalid path", path, err)
		}
		if err := service.ExportWorkspaceFile(fileTestConversationID, path, target); !errors.Is(err, errWorkspaceFilePathInvalid) {
			t.Fatalf("ExportWorkspaceFile(%q) error = %v, want invalid path", path, err)
		}
	}
	if err := service.OpenWorkspaceFile("", "report.docx"); !errors.Is(err, errWorkspaceFilePathInvalid) {
		t.Fatalf("empty conversation ID error = %v", err)
	}
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("invalid requests created export target: %v", err)
	}
}

func TestFileServiceFileMethodsRejectMissingUnsafeAndNonRegularSources(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "real.docx"), "document")
	if err := os.Mkdir(filepath.Join(workspace, "folder.docx"), 0o755); err != nil {
		t.Fatal(err)
	}
	service := NewFileService(workspace)
	service.openFileDefaultApp = func(string, string) error {
		t.Fatal("unsafe source reached opener")
		return nil
	}
	service.revealFile = func(string, string) error {
		t.Fatal("unsafe source reached reveal")
		return nil
	}
	target := filepath.Join(t.TempDir(), "export.docx")

	err := service.OpenWorkspaceFile(fileTestConversationID, "missing.docx")
	if !errors.Is(err, errWorkspaceFileNotFound) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing source error = %v", err)
	}
	if err.Error() != "文件不存在" || strings.Contains(err.Error(), workspace) {
		t.Fatalf("missing source error leaked host path: %q", err.Error())
	}
	if err := service.RevealWorkspaceFile(fileTestConversationID, "folder.docx"); !errors.Is(err, errWorkspaceFileType) {
		t.Fatalf("directory reveal error = %v", err)
	}
	if err := service.ExportWorkspaceFile(fileTestConversationID, "folder.docx", target); !errors.Is(err, errWorkspaceFileType) {
		t.Fatalf("directory export error = %v", err)
	}

	if err := os.Symlink("real.docx", filepath.Join(workspace, "linked.docx")); err != nil {
		t.Skipf("无法创建符号链接: %v", err)
	}
	if err := os.Symlink("folder.docx", filepath.Join(workspace, "linked-dir")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"linked.docx", "linked-dir/real.docx"} {
		if err := service.OpenWorkspaceFile(fileTestConversationID, path); !errors.Is(err, errWorkspaceFilePathInvalid) {
			t.Fatalf("OpenWorkspaceFile(%q) error = %v", path, err)
		}
		if err := service.RevealWorkspaceFile(fileTestConversationID, path); !errors.Is(err, errWorkspaceFilePathInvalid) {
			t.Fatalf("RevealWorkspaceFile(%q) error = %v", path, err)
		}
		if err := service.ExportWorkspaceFile(fileTestConversationID, path, target); !errors.Is(err, errWorkspaceFilePathInvalid) {
			t.Fatalf("ExportWorkspaceFile(%q) error = %v", path, err)
		}
	}
}

func TestFileServiceLauncherErrorsKeepCauseWithoutHostPath(t *testing.T) {
	workspace := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(workspace, "report.docx"), "document")
	service := NewFileService(workspace)
	openCause := errors.New("open failed for " + workspace)
	revealCause := errors.New("reveal failed for " + workspace)
	service.openFileDefaultApp = func(string, string) error { return openCause }
	service.revealFile = func(string, string) error { return revealCause }

	openErr := service.OpenWorkspaceFile(fileTestConversationID, "report.docx")
	if !errors.Is(openErr, errWorkspaceFileOpenFailed) || !errors.Is(openErr, openCause) {
		t.Fatalf("open error = %v", openErr)
	}
	if openErr.Error() != "打开文件失败" || strings.Contains(openErr.Error(), workspace) {
		t.Fatalf("open error leaked details: %q", openErr.Error())
	}
	revealErr := service.RevealWorkspaceFile(fileTestConversationID, "report.docx")
	if !errors.Is(revealErr, errWorkspaceFileRevealFailed) || !errors.Is(revealErr, revealCause) {
		t.Fatalf("reveal error = %v", revealErr)
	}
	if revealErr.Error() != "定位文件失败" || strings.Contains(revealErr.Error(), workspace) {
		t.Fatalf("reveal error leaked details: %q", revealErr.Error())
	}
}

func TestFileServiceFileMethodsUseBoundRootAndRejectReplacement(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	boundRoot := newFileTestWorkspace(t)
	defaultRoot := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(boundRoot, "report.docx"), "bound")
	writeFileTestFile(t, filepath.Join(defaultRoot, "report.docx"), "default")
	conversation := &storage.Conversation{Title: "绑定", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: boundRoot}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	service := NewFileService(defaultRoot, workspacepkg.NewResolver(conversations, defaultRoot))
	var opened string
	service.openFileDefaultApp = func(root, path string) error {
		opened = path
		return nil
	}
	if err := service.OpenWorkspaceFile(conversation.ID, "report.docx"); err != nil {
		t.Fatal(err)
	}
	canonical, _, err := workspacepkg.CanonicalizeDirectory(boundRoot)
	if err != nil {
		t.Fatal(err)
	}
	if opened != filepath.Join(canonical, "report.docx") {
		t.Fatalf("opened %q, want bound root file", opened)
	}

	if err := os.Rename(boundRoot, boundRoot+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(boundRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileTestFile(t, filepath.Join(boundRoot, "report.docx"), "replacement")
	err = service.OpenWorkspaceFile(conversation.ID, "report.docx")
	if !errors.Is(err, errWorkspaceDirectoryChanged) || !errors.Is(err, workspacepkg.ErrWorkspaceIdentityInvalid) {
		t.Fatalf("replaced root error = %v", err)
	}
	if err.Error() != "工作区目录已变化，请重新打开项目" || strings.Contains(err.Error(), boundRoot) {
		t.Fatalf("identity error leaked host path: %q", err.Error())
	}
}
