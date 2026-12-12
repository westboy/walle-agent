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

	if err := service.OpenWorkspaceTarget(bound.ID, "zed"); err != nil {
		t.Fatal(err)
	}
	canonical, _, err := workspace.CanonicalizeDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	if gotWorkspace != canonical || gotTarget != "zed" {
		t.Fatalf("opener = (%q, %q), want (%q, zed)", gotWorkspace, gotTarget, canonical)
	}

	if err := service.OpenWorkspaceTarget(unbound.ID, "explorer"); !errors.Is(err, workspace.ErrWorkspaceUnbound) {
		t.Fatalf("unbound OpenWorkspaceTarget error = %v, want ErrWorkspaceUnbound", err)
	}
	if gotTarget != "zed" {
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
