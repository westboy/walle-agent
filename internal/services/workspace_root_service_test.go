package services

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/workspace"
)

func newWorkspaceRootServiceFixture(t *testing.T) (*ProjectService, *FileService, *storage.Conversation, string, string) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conversations := storage.NewConversationRepo(db)
	primary := newFileTestWorkspace(t)
	additional := newFileTestWorkspace(t)
	conversation := &storage.Conversation{Title: "附加根", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: primary}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	resolver := workspace.NewResolver(conversations, primary, storage.NewWorkspaceRootRepo(db))
	manager := workspace.NewManager(storage.NewProjectRepo(db), conversations)
	return NewProjectService(manager, resolver), NewFileService(primary, resolver), conversation, primary, additional
}

func TestFileServiceReadsOnlyAuthorizedAdditionalRoot(t *testing.T) {
	projects, files, conversation, _, additional := newWorkspaceRootServiceFixture(t)
	writeFileTestFile(t, filepath.Join(additional, "nested", "shared.txt"), "shared-content")
	if _, err := files.ReadFileAtRoot(conversation.ID, "missing", "nested/shared.txt", 1, 10); !errors.Is(err, workspace.ErrWorkspaceRootNotFound) {
		t.Fatalf("unregistered root error = %v", err)
	}
	root, err := projects.AddWorkspaceRoot(conversation.ID, additional)
	if err != nil {
		t.Fatal(err)
	}
	content, err := files.ReadFileAtRoot(conversation.ID, root.ID, "nested/shared.txt", 1, 10)
	if err != nil || content.Content != "shared-content" || content.RootID != root.ID {
		t.Fatalf("additional read = %+v, %v", content, err)
	}
	listing, err := files.ListDirectoryAtRoot(conversation.ID, root.ID, "nested")
	if err != nil || len(listing.Entries) != 1 || listing.Entries[0].Path != "nested/shared.txt" {
		t.Fatalf("additional listing = %+v, %v", listing, err)
	}
	search, err := files.SearchFilesAtRoot(conversation.ID, root.ID, "shared")
	if err != nil || len(search.Entries) != 1 || search.Entries[0].Path != "nested/shared.txt" {
		t.Fatalf("additional search = %+v, %v", search, err)
	}
	if err := projects.RevokeWorkspaceRoot(conversation.ID, root.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := files.ReadFileAtRoot(conversation.ID, root.ID, "nested/shared.txt", 1, 10); !errors.Is(err, workspace.ErrWorkspaceRootRevoked) {
		t.Fatalf("revoked read error = %v", err)
	}
}

func TestSymlinkIsReportedWithoutBeingFollowed(t *testing.T) {
	projects, files, conversation, primary, additional := newWorkspaceRootServiceFixture(t)
	writeFileTestFile(t, filepath.Join(additional, "secret.txt"), "secret")
	if err := os.Symlink(additional, filepath.Join(primary, "_hlc")); err != nil {
		t.Skipf("无法创建符号链接: %v", err)
	}
	listing, err := files.ListDirectory(conversation.ID, "")
	if err != nil || len(listing.Entries) != 1 || !listing.Entries[0].IsSymlink || listing.Entries[0].IsDir {
		t.Fatalf("symlink listing = %+v, %v", listing, err)
	}
	if _, err := files.ReadFile(conversation.ID, "_hlc/secret.txt", 1, 10); err == nil {
		t.Fatal("symlink was followed before authorization")
	}
	root, err := projects.AddWorkspaceRoot(conversation.ID, filepath.Join(primary, "_hlc"))
	if err != nil {
		t.Fatal(err)
	}
	if root.Source != "symlink" {
		t.Fatalf("symlink source = %q", root.Source)
	}
	if root.Path == filepath.Join(primary, "_hlc") {
		t.Fatalf("symlink root was not canonicalized: %q", root.Path)
	}
	if content, err := files.ReadFileAtRoot(conversation.ID, root.ID, "secret.txt", 1, 10); err != nil || content.Content != "secret" {
		t.Fatalf("authorized symlink read = %+v, %v", content, err)
	}
}
