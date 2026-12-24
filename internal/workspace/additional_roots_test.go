package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"walle-agent/internal/storage"
)

func newAdditionalRootFixture(t *testing.T) (*Resolver, *storage.Conversation, string) {
	t.Helper()
	db, conversations := newWorkspaceTestDB(t)
	defaultRoot := t.TempDir()
	conversation := &storage.Conversation{Title: "附加根会话", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: defaultRoot}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	resolver := NewResolver(conversations, defaultRoot, storage.NewWorkspaceRootRepo(db))
	return resolver, conversation, defaultRoot
}

func TestAdditionalRootAbsolutePathUsesRegisteredRoot(t *testing.T) {
	resolver, conversation, primary := newAdditionalRootFixture(t)
	rootA := t.TempDir()
	rootB := t.TempDir()
	added, err := resolver.AddRoot(context.Background(), conversation.ID, rootB, "manual")
	if err != nil {
		t.Fatal(err)
	}
	got, relative, err := resolver.ResolveAbsolutePath(context.Background(), conversation.ID, filepath.Join(rootB, "nested", "file.txt"))
	if err != nil || got.ID != added.ID || got.Path != added.Path || relative != filepath.Join("nested", "file.txt") {
		t.Fatalf("absolute root = %+v, %q, %v", got, relative, err)
	}
	for _, path := range []string{filepath.Join(rootA, "file.txt"), filepath.Join(primary, "file.txt"), rootB + "-sibling/file.txt"} {
		if _, _, err := resolver.ResolveAbsolutePath(context.Background(), conversation.ID, path); !errors.Is(err, ErrWorkspaceRootNotFound) {
			t.Fatalf("outside path %q = %v", path, err)
		}
	}
}

func TestAdditionalRootRequiresValidIdentity(t *testing.T) {
	resolver, conversation, _ := newAdditionalRootFixture(t)
	rootPath := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(rootPath, 0o755); err != nil {
		t.Fatal(err)
	}
	added, err := resolver.AddRoot(context.Background(), conversation.ID, rootPath, "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(rootPath, rootPath+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(rootPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ResolveRoot(context.Background(), conversation.ID, added.ID); !errors.Is(err, ErrWorkspaceRootInvalid) {
		t.Fatalf("replaced directory = %v", err)
	}
}

func TestAdditionalRootRevokeAndUnbound(t *testing.T) {
	resolver, conversation, _ := newAdditionalRootFixture(t)
	added, err := resolver.AddRoot(context.Background(), conversation.ID, t.TempDir(), "manual")
	if err != nil {
		t.Fatal(err)
	}
	if err := resolver.RevokeRoot(context.Background(), conversation.ID, added.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ResolveRoot(context.Background(), conversation.ID, added.ID); !errors.Is(err, ErrWorkspaceRootRevoked) {
		t.Fatalf("revoked root = %v", err)
	}
}

func TestAdditionalRootOpenHandleSurvivesPathReplacement(t *testing.T) {
	resolver, conversation, _ := newAdditionalRootFixture(t)
	path := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "file.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	added, err := resolver.AddRoot(context.Background(), conversation.ID, path, "")
	if err != nil {
		t.Fatal(err)
	}
	root, resolved, err := resolver.OpenRoot(context.Background(), conversation.ID, added.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Rename(path, path+"-old"); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
	} else {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "file.txt"), []byte("new"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	data, err := root.ReadFile("file.txt")
	if err != nil || string(data) != "old" || resolved.ID != added.ID {
		t.Fatalf("open handle read = %q, %v, root %+v", data, err, resolved)
	}
}

func TestAdditionalRootSurvivesRestart(t *testing.T) {
	db, conversations := newWorkspaceTestDB(t)
	primary := t.TempDir()
	additional := t.TempDir()
	conversation := &storage.Conversation{Title: "重启", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: primary}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	resolver := NewResolver(conversations, primary, storage.NewWorkspaceRootRepo(db))
	added, err := resolver.AddRoot(context.Background(), conversation.ID, additional, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	resolver = NewResolver(storage.NewConversationRepo(reopened), primary, storage.NewWorkspaceRootRepo(reopened))
	root, relative, err := resolver.ResolveAbsolutePath(context.Background(), conversation.ID, filepath.Join(additional, "x"))
	if err != nil || root.ID != added.ID || relative != "x" {
		t.Fatalf("restart root = %+v, %q, %v", root, relative, err)
	}
}

func TestAdditionalRootRejectsClosedProject(t *testing.T) {
	db, conversations := newWorkspaceTestDB(t)
	projects := storage.NewProjectRepo(db)
	primary := t.TempDir()
	project, err := projects.Open(context.Background(), primary, "project-key", "project", "project-identity")
	if err != nil {
		t.Fatal(err)
	}
	conversation := &storage.Conversation{Title: "项目会话", ProjectID: project.ID, WorkspaceMode: storage.WorkspaceBound, WorkspacePath: primary}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	resolver := NewResolverWithProjects(conversations, projects, primary, storage.NewWorkspaceRootRepo(db))
	if _, err := resolver.AddRoot(context.Background(), conversation.ID, t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	if err := projects.SetClosed(context.Background(), project.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := resolver.ListRoots(context.Background(), conversation.ID); !errors.Is(err, storage.ErrProjectClosed) {
		t.Fatalf("closed project roots = %v", err)
	}
	if _, err := resolver.AddRoot(context.Background(), conversation.ID, t.TempDir(), ""); !errors.Is(err, storage.ErrProjectClosed) {
		t.Fatalf("closed project add = %v", err)
	}
}

func TestAdditionalRootRejectsUnboundConversation(t *testing.T) {
	db, conversations := newWorkspaceTestDB(t)
	defaultRoot := t.TempDir()
	unbound := &storage.Conversation{Title: "未绑定", WorkspaceMode: storage.WorkspaceUnbound}
	if err := conversations.Create(context.Background(), unbound); err != nil {
		t.Fatal(err)
	}
	resolver := NewResolver(conversations, defaultRoot, storage.NewWorkspaceRootRepo(db))
	if _, err := resolver.AddRoot(context.Background(), unbound.ID, t.TempDir(), "manual"); !errors.Is(err, ErrWorkspaceUnbound) {
		t.Fatalf("unbound add = %v", err)
	}
}
