package storage

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestWorkspaceRootRepoConcurrentAddAndRevoke(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	conversation := &Conversation{Title: "附加根", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	repo := NewWorkspaceRootRepo(db)
	sharedPath := t.TempDir()
	makeRoot := func() *WorkspaceRoot {
		return &WorkspaceRoot{ConversationID: conversation.ID, Path: sharedPath, PathKey: "same-key", DisplayName: "shared", Source: "manual", Status: WorkspaceRootActive, Identity: "identity"}
	}
	ids := make(chan string, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			root := makeRoot()
			if err := repo.Add(ctx, root); err != nil {
				errs <- err
				return
			}
			ids <- root.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	var gotID string
	for id := range ids {
		if gotID != "" && gotID != id {
			t.Fatalf("concurrent add returned different IDs: %q %q", gotID, id)
		}
		gotID = id
	}
	if gotID == "" {
		t.Fatal("missing root ID")
	}
	rows, err := repo.ListActive(ctx, conversation.ID)
	if err != nil || len(rows) != 1 || rows[0].PathKey != "same-key" {
		t.Fatalf("active roots = %+v, %v", rows, err)
	}
	if err := repo.Revoke(ctx, conversation.ID, rows[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetActive(ctx, conversation.ID, rows[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked root active error = %v", err)
	}
	stored, err := repo.Get(ctx, conversation.ID, rows[0].ID)
	if err != nil || stored.Status != WorkspaceRootRevoked || stored.RevokedAt == nil {
		t.Fatalf("revoked root = %+v, %v", stored, err)
	}
	other := &Conversation{Title: "其他会话", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, other.ID, rows[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-conversation root read = %v", err)
	}
}

func TestWorkspaceRootRepoReaddCreatesNewAuthorization(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	conversation := &Conversation{Title: "重新添加", WorkspaceMode: WorkspaceBound, WorkspacePath: t.TempDir()}
	if err := NewConversationRepo(db).Create(ctx, conversation); err != nil {
		t.Fatal(err)
	}
	repo := NewWorkspaceRootRepo(db)
	first := &WorkspaceRoot{ConversationID: conversation.ID, Path: t.TempDir(), PathKey: "same", DisplayName: "shared", Source: "manual", Status: WorkspaceRootActive, Identity: "one"}
	if err := repo.Add(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := &WorkspaceRoot{ConversationID: conversation.ID, Path: first.Path, PathKey: first.PathKey, DisplayName: "shared", Source: "manual", Status: WorkspaceRootActive, Identity: "two"}
	if err := repo.Add(ctx, second); err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID {
		t.Fatal("identity drift reused the old authorization ID")
	}
	old, err := repo.Get(ctx, conversation.ID, first.ID)
	if err != nil || old.Status != WorkspaceRootInvalid {
		t.Fatalf("old root = %+v, %v", old, err)
	}
	if err := repo.Revoke(ctx, conversation.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	third := &WorkspaceRoot{ConversationID: conversation.ID, Path: first.Path, PathKey: first.PathKey, DisplayName: "shared", Source: "manual", Status: WorkspaceRootActive, Identity: "two"}
	if err := repo.Add(ctx, third); err != nil {
		t.Fatal(err)
	}
	if third.ID == second.ID || third.ID == first.ID {
		t.Fatal("re-add after revoke reused a stale authorization ID")
	}
}

func TestWorkspaceRootRepoRejectsInvalidMetadata(t *testing.T) {
	db := newTestDB(t)
	repo := NewWorkspaceRootRepo(db)
	now := time.Now()
	if err := repo.Add(context.Background(), &WorkspaceRoot{ConversationID: "missing", Path: "/tmp", PathKey: "x", DisplayName: "x", Source: "invalid", Status: WorkspaceRootActive, Identity: "x", CreatedAt: now, UpdatedAt: now}); err == nil {
		t.Fatal("invalid source accepted")
	}
}
