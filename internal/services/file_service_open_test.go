package services

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/workspace"
)

func TestFileServiceOpenWorkspaceTargetRejectsUnknownTarget(t *testing.T) {
	service := NewFileService(t.TempDir())
	service.openTarget = func(string, string) error {
		t.Fatal("unknown target must not launch a process")
		return nil
	}

	if err := service.OpenWorkspaceTarget("conversation-1", "shell"); !errors.Is(err, errInvalidWorkspaceTarget) {
		t.Fatalf("OpenWorkspaceTarget error = %v, want errInvalidWorkspaceTarget", err)
	}
}

func TestFileServiceOpenWorkspaceTargetUsesBoundConversationRoot(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	conversations := storage.NewConversationRepo(db)
	root := newFileTestWorkspace(t)
	bound := &storage.Conversation{Title: "已绑定", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	unbound := &storage.Conversation{Title: "未绑定", WorkspaceMode: storage.WorkspaceUnbound}
	for _, conversation := range []*storage.Conversation{bound, unbound} {
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}

	service := NewFileService(newFileTestWorkspace(t), workspace.NewResolver(conversations, newFileTestWorkspace(t)))
	var gotWorkspace, gotTarget string
	service.openTarget = func(workspacePath, target string) error {
		gotWorkspace, gotTarget = workspacePath, target
		return nil
	}

	if err := service.OpenWorkspaceTarget(bound.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	canonical, _, err := workspace.CanonicalizeDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	if gotWorkspace != canonical || gotTarget != "editor" {
		t.Fatalf("opener = (%q, %q), want (%q, editor)", gotWorkspace, gotTarget, canonical)
	}

	if err := service.OpenWorkspaceTarget(unbound.ID, "explorer"); !errors.Is(err, workspace.ErrWorkspaceUnbound) {
		t.Fatalf("unbound OpenWorkspaceTarget error = %v, want ErrWorkspaceUnbound", err)
	}
	if gotTarget != "editor" {
		t.Fatalf("unbound request changed opener target to %q", gotTarget)
	}
}

func TestFileServiceOpenWorkspaceTargetWrapsLauncherError(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	conversations := storage.NewConversationRepo(db)
	root := newFileTestWorkspace(t)
	bound := &storage.Conversation{Title: "已绑定", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	if err := conversations.Create(context.Background(), bound); err != nil {
		t.Fatal(err)
	}
	service := NewFileService(filepath.Dir(root), workspace.NewResolver(conversations, filepath.Dir(root)))
	launchErr := errors.New("launcher unavailable")
	service.openTarget = func(string, string) error { return launchErr }

	if err := service.OpenWorkspaceTarget(bound.ID, "terminal"); !errors.Is(err, launchErr) {
		t.Fatalf("OpenWorkspaceTarget error = %v, want wrapped launcher error", err)
	}
}

func TestFileServiceGetWorkspaceExternalAppsUsesBoundConversationRoot(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	conversations := storage.NewConversationRepo(db)
	root := newFileTestWorkspace(t)
	bound := &storage.Conversation{Title: "已绑定", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	unbound := &storage.Conversation{Title: "未绑定", WorkspaceMode: storage.WorkspaceUnbound}
	for _, conversation := range []*storage.Conversation{bound, unbound} {
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}
	service := NewFileService(root, workspace.NewResolver(conversations, root))
	service.externalApps = func() workspaceExternalApps {
		return workspaceExternalApps{
			Editor:   "Visual Studio Code",
			Terminal: "Windows Terminal",
			Editors: []workspaceCodeEditor{
				{ID: "vscode", Label: "Visual Studio Code", Executable: "code"},
				{ID: "goland", Label: "GoLand", Executable: "goland"},
			},
		}
	}
	service.projectKinds = func(string) []string { return []string{"go"} }
	service.codeEditorIcon = func(workspaceCodeEditor) string { return "data:image/png;base64,AAAA" }

	apps, err := service.GetWorkspaceExternalApps(bound.ID)
	if err != nil {
		t.Fatal(err)
	}
	if apps.Editor != "Visual Studio Code" || apps.Terminal != "Windows Terminal" {
		t.Fatalf("external apps = %+v", apps)
	}
	if apps.CodeEditor == nil || apps.CodeEditor.ID != "goland" || apps.CodeEditor.Label != "GoLand" ||
		apps.CodeEditor.Language != "Go" || apps.CodeEditor.Icon != "data:image/png;base64,AAAA" {
		t.Fatalf("recommended code editor = %+v", apps.CodeEditor)
	}
	if len(apps.CodeEditors) != 2 {
		t.Fatalf("code editors = %+v, want two detected editors", apps.CodeEditors)
	}
	if apps.CodeEditors[0].ID != "goland" || apps.CodeEditors[0].Language != "Go" ||
		apps.CodeEditors[0].Icon != "data:image/png;base64,AAAA" {
		t.Fatalf("first code editor = %+v, want recommended GoLand with icon and language", apps.CodeEditors[0])
	}
	if apps.CodeEditors[1].ID != "vscode" || apps.CodeEditors[1].Language != "" ||
		apps.CodeEditors[1].Icon != "data:image/png;base64,AAAA" {
		t.Fatalf("second code editor = %+v, want VS Code without recommendation language", apps.CodeEditors[1])
	}
	if _, err := service.GetWorkspaceExternalApps(unbound.ID); !errors.Is(err, workspace.ErrWorkspaceUnbound) {
		t.Fatalf("unbound GetWorkspaceExternalApps error = %v, want ErrWorkspaceUnbound", err)
	}
}

func TestFileServiceGetWorkspaceExternalAppsOmitsEditorWhenNoneDetected(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	conversations := storage.NewConversationRepo(db)
	root := newFileTestWorkspace(t)
	bound := &storage.Conversation{Title: "已绑定", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	if err := conversations.Create(context.Background(), bound); err != nil {
		t.Fatal(err)
	}
	service := NewFileService(root, workspace.NewResolver(conversations, root))
	service.externalApps = func() workspaceExternalApps {
		return workspaceExternalApps{Editor: "notepad", Terminal: "Windows Terminal"}
	}
	service.projectKinds = func(string) []string { return []string{"go"} }

	apps, err := service.GetWorkspaceExternalApps(bound.ID)
	if err != nil {
		t.Fatal(err)
	}
	if apps.CodeEditor != nil {
		t.Fatalf("code editor = %+v, want nil when nothing is detected", apps.CodeEditor)
	}
	if len(apps.CodeEditors) != 0 {
		t.Fatalf("code editors = %+v, want empty when nothing is detected", apps.CodeEditors)
	}
	if apps.Editor != "notepad" || apps.Terminal != "Windows Terminal" {
		t.Fatalf("external apps = %+v", apps)
	}
}

func TestFileServiceOpenWorkspaceInCodeEditorUsesBoundConversationRoot(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	conversations := storage.NewConversationRepo(db)
	root := newFileTestWorkspace(t)
	bound := &storage.Conversation{Title: "已绑定", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	unbound := &storage.Conversation{Title: "未绑定", WorkspaceMode: storage.WorkspaceUnbound}
	for _, conversation := range []*storage.Conversation{bound, unbound} {
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}

	service := NewFileService(newFileTestWorkspace(t), workspace.NewResolver(conversations, newFileTestWorkspace(t)))
	var gotWorkspace, gotEditor string
	service.openCodeEditor = func(workspacePath, editorID string) error {
		gotWorkspace, gotEditor = workspacePath, editorID
		return nil
	}

	if err := service.OpenWorkspaceInCodeEditor(bound.ID, " goland "); err != nil {
		t.Fatal(err)
	}
	canonical, _, err := workspace.CanonicalizeDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	if gotWorkspace != canonical || gotEditor != "goland" {
		t.Fatalf("code editor opener = (%q, %q), want (%q, goland)", gotWorkspace, gotEditor, canonical)
	}

	if err := service.OpenWorkspaceInCodeEditor(unbound.ID, "goland"); !errors.Is(err, workspace.ErrWorkspaceUnbound) {
		t.Fatalf("unbound OpenWorkspaceInCodeEditor error = %v, want ErrWorkspaceUnbound", err)
	}
	if gotEditor != "goland" {
		t.Fatalf("unbound request changed opener editor to %q", gotEditor)
	}
}

func TestFileServiceOpenWorkspaceInCodeEditorRejectsEmptyEditorID(t *testing.T) {
	service := NewFileService(t.TempDir())
	service.openCodeEditor = func(string, string) error {
		t.Fatal("empty editor id must not launch a process")
		return nil
	}

	if err := service.OpenWorkspaceInCodeEditor("conversation-1", "  "); !errors.Is(err, errCodeEditorNotFound) {
		t.Fatalf("OpenWorkspaceInCodeEditor error = %v, want errCodeEditorNotFound", err)
	}
}

func TestFileServiceOpenWorkspaceInCodeEditorWrapsLauncherError(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	conversations := storage.NewConversationRepo(db)
	root := newFileTestWorkspace(t)
	bound := &storage.Conversation{Title: "已绑定", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	if err := conversations.Create(context.Background(), bound); err != nil {
		t.Fatal(err)
	}
	service := NewFileService(filepath.Dir(root), workspace.NewResolver(conversations, filepath.Dir(root)))
	launchErr := errors.New("editor unavailable")
	service.openCodeEditor = func(string, string) error { return launchErr }

	if err := service.OpenWorkspaceInCodeEditor(bound.ID, "goland"); !errors.Is(err, launchErr) {
		t.Fatalf("OpenWorkspaceInCodeEditor error = %v, want wrapped launcher error", err)
	}
}
