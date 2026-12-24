package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"walle-agent/internal/storage"
)

func newWorkspaceTestDB(t *testing.T) (*storage.DB, *storage.ConversationRepo) {
	t.Helper()
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, storage.NewConversationRepo(db)
}

func TestCanonicalizeDirectoryValidatesAndNormalizes(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	canonical, key, err := CanonicalizeDirectory(filepath.Join(child, "..", "child"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(child)
	if err != nil {
		t.Fatal(err)
	}
	if canonical != want || key == "" {
		t.Fatalf("canonical = %q, key = %q, want %q", canonical, key, want)
	}
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CanonicalizeDirectory(file); err == nil {
		t.Fatal("file path should be rejected")
	}
}

func TestResolverModes(t *testing.T) {
	_, conversations := newWorkspaceTestDB(t)
	defaultRoot := t.TempDir()
	boundRoot := t.TempDir()
	unbound := &storage.Conversation{Title: "未绑定", ModelID: "p::m", WorkspaceMode: storage.WorkspaceUnbound}
	bound := &storage.Conversation{Title: "已绑定", ModelID: "p::m", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: boundRoot}
	legacy := &storage.Conversation{Title: "旧会话", ModelID: "p::m", WorkspaceMode: storage.WorkspaceLegacy}
	invalid := &storage.Conversation{Title: "失效", ModelID: "p::m", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: filepath.Join(defaultRoot, "missing")}
	for _, conversation := range []*storage.Conversation{unbound, bound, legacy, invalid} {
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}
	wantBound, _, err := CanonicalizeDirectory(boundRoot)
	if err != nil {
		t.Fatal(err)
	}
	wantLegacy, _, err := CanonicalizeDirectory(defaultRoot)
	if err != nil {
		t.Fatal(err)
	}
	resolver := NewResolver(conversations, defaultRoot)
	if got, err := resolver.Resolve(context.Background(), unbound.ID); err != nil || got.Path != "" || got.Mode != storage.WorkspaceUnbound {
		t.Fatalf("unbound resolve = %+v, err = %v", got, err)
	}
	if got, err := resolver.Resolve(context.Background(), bound.ID); err != nil || got.Path != wantBound {
		t.Fatalf("bound resolve = %+v, err = %v", got, err)
	}
	if got, err := resolver.Resolve(context.Background(), legacy.ID); err != nil || got.Path != wantLegacy {
		t.Fatalf("legacy resolve = %+v, err = %v", got, err)
	}
	if _, err := resolver.Resolve(context.Background(), invalid.ID); err == nil {
		t.Fatal("invalid bound workspace should fail")
	}
}

func replaceWorkspaceDirectory(t *testing.T, path string) {
	t.Helper()
	if err := os.Rename(path, path+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestResolverPersistsAndRejectsReplacedBoundDirectory(t *testing.T) {
	_, conversations := newWorkspaceTestDB(t)
	root := t.TempDir()
	conversation := &storage.Conversation{Title: "绑定目录", ModelID: "p::m", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	resolver := NewResolver(conversations, t.TempDir())
	resolved, err := resolver.Resolve(context.Background(), conversation.ID)
	if err != nil || resolved.Identity == "" {
		t.Fatalf("first resolve = %+v, %v", resolved, err)
	}
	stored, err := conversations.Get(context.Background(), conversation.ID)
	if err != nil || stored.WorkspaceIdentity != resolved.Identity {
		t.Fatalf("stored identity = %+v, %v; want %q", stored, err, resolved.Identity)
	}
	replaceWorkspaceDirectory(t, root)
	if _, err := resolver.Resolve(context.Background(), conversation.ID); !errors.Is(err, ErrWorkspaceIdentityInvalid) {
		t.Fatalf("replaced directory error = %v, want ErrWorkspaceIdentityInvalid", err)
	}
}

func TestResolverLegacyIdentityBackfillRejectsReplacement(t *testing.T) {
	_, conversations := newWorkspaceTestDB(t)
	defaultRoot := t.TempDir()
	conversation := &storage.Conversation{Title: "旧会话", ModelID: "p::m", WorkspaceMode: storage.WorkspaceLegacy}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	resolver := NewResolver(conversations, defaultRoot)
	resolved, err := resolver.Resolve(context.Background(), conversation.ID)
	if err != nil || resolved.Identity == "" {
		t.Fatalf("legacy resolve = %+v, %v", resolved, err)
	}
	stored, err := conversations.Get(context.Background(), conversation.ID)
	if err != nil || stored.WorkspaceIdentity != resolved.Identity {
		t.Fatalf("legacy identity = %+v, %v", stored, err)
	}
	replaceWorkspaceDirectory(t, defaultRoot)
	if _, err := resolver.Resolve(context.Background(), conversation.ID); !errors.Is(err, ErrWorkspaceIdentityInvalid) {
		t.Fatalf("replaced legacy root error = %v", err)
	}
}

func TestManagerOpenProjectRejectsReplacedDirectory(t *testing.T) {
	db, conversations := newWorkspaceTestDB(t)
	manager := NewManager(storage.NewProjectRepo(db), conversations)
	root := t.TempDir()
	project, err := manager.OpenProject(context.Background(), root, "")
	if err != nil || project.Identity == "" {
		t.Fatalf("open project = %+v, %v", project, err)
	}
	replaceWorkspaceDirectory(t, root)
	if _, err := manager.OpenProject(context.Background(), root, ""); !errors.Is(err, ErrWorkspaceIdentityInvalid) {
		t.Fatalf("replaced project error = %v", err)
	}
}

func TestManagerOpenAndBindConversation(t *testing.T) {
	db, conversations := newWorkspaceTestDB(t)
	manager := NewManager(storage.NewProjectRepo(db), conversations)
	dir := t.TempDir()
	project, err := manager.OpenProject(context.Background(), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	again, err := manager.OpenProject(context.Background(), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != project.ID {
		t.Fatalf("same directory returned project %q, want %q", again.ID, project.ID)
	}
	conversation := &storage.Conversation{Title: "未绑定", ModelID: "p::m"}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	bound, err := manager.BindConversationWorkspace(context.Background(), conversation.ID, dir)
	if err != nil {
		t.Fatal(err)
	}
	if bound.WorkspaceMode != storage.WorkspaceBound || bound.WorkspacePath != project.Path || bound.WorkspaceIdentity != project.Identity {
		t.Fatalf("bound conversation = %+v", bound)
	}
	if _, err := manager.BindConversationWorkspace(context.Background(), conversation.ID, t.TempDir()); !errors.Is(err, storage.ErrWorkspaceBound) {
		t.Fatalf("second bind = %v, want ErrWorkspaceBound", err)
	}
}
