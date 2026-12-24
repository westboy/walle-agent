package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/workspace"
)

func TestFileServiceUsesConversationWorkspace(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	conversations := storage.NewConversationRepo(db)
	dirA := newFileTestWorkspace(t)
	dirB := newFileTestWorkspace(t)
	defaultRoot := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(dirA, "same.txt"), "from-a")
	writeFileTestFile(t, filepath.Join(dirB, "same.txt"), "from-b")
	writeFileTestFile(t, filepath.Join(dirA, "only-a.txt"), "only-a")
	writeFileTestFile(t, filepath.Join(defaultRoot, "legacy.txt"), "legacy")

	boundA := &storage.Conversation{Title: "A", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: dirA}
	boundB := &storage.Conversation{Title: "B", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: dirB}
	unbound := &storage.Conversation{Title: "未绑定", WorkspaceMode: storage.WorkspaceUnbound}
	legacy := &storage.Conversation{Title: "旧会话", WorkspaceMode: storage.WorkspaceLegacy}
	for _, conversation := range []*storage.Conversation{boundA, boundB, unbound, legacy} {
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}

	resolver := workspace.NewResolver(conversations, defaultRoot)
	service := NewFileService(defaultRoot, resolver)
	for _, tt := range []struct {
		name           string
		conversationID string
		want           string
	}{
		{name: "项目 A", conversationID: boundA.ID, want: "from-a"},
		{name: "项目 B", conversationID: boundB.ID, want: "from-b"},
		{name: "旧兼容根", conversationID: legacy.ID, want: "legacy"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			content, err := service.ReadFile(tt.conversationID, map[string]string{boundA.ID: "same.txt", boundB.ID: "same.txt", legacy.ID: "legacy.txt"}[tt.conversationID], 1, 10)
			if err != nil || content.Content != tt.want {
				t.Fatalf("ReadFile = %+v, %v; want %q", content, err, tt.want)
			}
		})
	}

	if _, err := service.ListDirectory(unbound.ID, ""); !errors.Is(err, workspace.ErrWorkspaceUnbound) {
		t.Fatalf("unbound ListDirectory error = %v", err)
	}
	if _, err := service.ReadFile("", "same.txt", 1, 10); err == nil {
		t.Fatal("missing conversation ID must be rejected")
	}
	if _, err := service.ReadFile(boundA.ID, filepath.Join(dirB, "same.txt"), 1, 10); err == nil {
		t.Fatal("cross-workspace absolute path must be rejected")
	}

	search, err := service.SearchFiles(boundA.ID, "only-a")
	entries := search.Entries
	if err != nil || len(entries) != 1 || entries[0].Path != "only-a.txt" {
		t.Fatalf("SearchFiles A = %+v, %v", entries, err)
	}
	search, err = service.SearchFiles(boundB.ID, "only-a")
	entries = search.Entries
	if err != nil || len(entries) != 0 {
		t.Fatalf("SearchFiles B leaked A: %+v, %v", entries, err)
	}

	invalid := &storage.Conversation{Title: "失效", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: filepath.Join(t.TempDir(), "missing")}
	if err := conversations.Create(context.Background(), invalid); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ReadFile(invalid.ID, "legacy.txt", 1, 10); err == nil {
		t.Fatal("invalid bound workspace must not fall back to default root")
	}
}

func TestFileServiceConcurrentConversationIsolation(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	dirA := newFileTestWorkspace(t)
	dirB := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(dirA, "same.txt"), "from-a")
	writeFileTestFile(t, filepath.Join(dirB, "same.txt"), "from-b")
	boundA := &storage.Conversation{Title: "A", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: dirA}
	boundB := &storage.Conversation{Title: "B", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: dirB}
	for _, conversation := range []*storage.Conversation{boundA, boundB} {
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}
	service := NewFileService(t.TempDir(), workspace.NewResolver(conversations, t.TempDir()))
	const iterations = 20
	errCh := make(chan error, iterations*2)
	var wg sync.WaitGroup
	for i := 0; i < iterations; i++ {
		for _, target := range []struct {
			id   string
			want string
		}{{boundA.ID, "from-a"}, {boundB.ID, "from-b"}} {
			wg.Add(1)
			go func(id, want string) {
				defer wg.Done()
				content, err := service.ReadFile(id, "same.txt", 1, 10)
				if err != nil {
					errCh <- err
					return
				}
				if content.Content != want {
					errCh <- fmt.Errorf("conversation %s read %q, want %q", id, content.Content, want)
				}
			}(target.id, target.want)
		}
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}

func TestFileServiceRejectsReplacedPrimaryWorkspace(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	root := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(root, "a.txt"), "original")
	conversation := &storage.Conversation{Title: "固定目录", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: root}
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	service := NewFileService(root, workspace.NewResolver(conversations, root))
	if _, err := service.ReadFile(conversation.ID, "a.txt", 1, 10); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFileTestFile(t, filepath.Join(root, "a.txt"), "replacement")
	if _, err := service.ReadFile(conversation.ID, "a.txt", 1, 10); !errors.Is(err, workspace.ErrWorkspaceIdentityInvalid) {
		t.Fatalf("replaced workspace error = %v", err)
	}
}

func TestFileServiceFixedRootRequiresConversationID(t *testing.T) {
	root := newFileTestWorkspace(t)
	writeFileTestFile(t, filepath.Join(root, "a.txt"), "a")
	service := NewFileService(root)
	if _, err := service.ReadFile(fileTestConversationID, "a.txt", 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); err != nil {
		t.Fatal(err)
	}
}
