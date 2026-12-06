package storage

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
)

func TestProjectRepoOpenReusesAndReopens(t *testing.T) {
	db := newTestDB(t)
	repo := NewProjectRepo(db)
	dir := t.TempDir()
	project, err := repo.Open(context.Background(), dir, filepath.ToSlash(dir), "项目")
	if err != nil {
		t.Fatal(err)
	}
	again, err := repo.Open(context.Background(), dir, filepath.ToSlash(dir), "重复")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != project.ID {
		t.Fatalf("same path returned project %q, want %q", again.ID, project.ID)
	}
	if err := repo.SetClosed(context.Background(), project.ID, true); err != nil {
		t.Fatal(err)
	}
	visible, err := repo.List(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 0 {
		t.Fatalf("closed project visible: %+v", visible)
	}
	reopened, err := repo.Open(context.Background(), dir, filepath.ToSlash(dir), "重开")
	if err != nil {
		t.Fatal(err)
	}
	if reopened.ID != project.ID || reopened.Closed {
		t.Fatalf("reopened project = %+v", reopened)
	}
}

func TestProjectRepoConcurrentOpenReturnsSingleID(t *testing.T) {
	db := newTestDB(t)
	repo := NewProjectRepo(db)
	dir := t.TempDir()
	key := filepath.ToSlash(dir)
	const workers = 16
	ids := make(chan string, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			project, err := repo.Open(context.Background(), dir, key, "并发")
			if err != nil {
				errs <- err
				return
			}
			ids <- project.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent open: %v", err)
	}
	var first string
	count := 0
	for id := range ids {
		count++
		if first == "" {
			first = id
		} else if id != first {
			t.Fatalf("concurrent open returned multiple IDs: %q and %q", first, id)
		}
	}
	if count != workers {
		t.Fatalf("successful opens = %d, want %d", count, workers)
	}
}

func TestProjectRepoCreatesBoundConversationAndRejectsClosedProject(t *testing.T) {
	db := newTestDB(t)
	projectRepo := NewProjectRepo(db)
	convRepo := NewConversationRepo(db)
	dir := t.TempDir()
	project, err := projectRepo.Open(context.Background(), dir, filepath.ToSlash(dir), "项目")
	if err != nil {
		t.Fatal(err)
	}
	conversation := &Conversation{Title: "项目会话", ModelID: "p::m"}
	if err := projectRepo.CreateConversationForProject(context.Background(), project.ID, conversation); err != nil {
		t.Fatal(err)
	}
	if conversation.ProjectID != project.ID || conversation.WorkspaceMode != WorkspaceBound || conversation.WorkspacePath != dir {
		t.Fatalf("project conversation = %+v", conversation)
	}
	if err := projectRepo.SetClosed(context.Background(), project.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := projectRepo.CreateConversationForProject(context.Background(), project.ID, &Conversation{Title: "关闭后", ModelID: "p::m"}); !errors.Is(err, ErrProjectClosed) {
		t.Fatalf("create after close = %v, want ErrProjectClosed", err)
	}
	if got, err := convRepo.Get(context.Background(), conversation.ID); err != nil || got.ProjectID != project.ID {
		t.Fatalf("stored conversation = %+v, err = %v", got, err)
	}
}

func TestProjectRepoBindWorkspaceOnlyOnce(t *testing.T) {
	db := newTestDB(t)
	projectRepo := NewProjectRepo(db)
	convRepo := NewConversationRepo(db)
	conversation := &Conversation{Title: "未绑定", ModelID: "p::m"}
	if err := convRepo.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := projectRepo.BindWorkspace(context.Background(), conversation.ID, dir); err != nil {
		t.Fatal(err)
	}
	got, err := convRepo.Get(context.Background(), conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkspaceMode != WorkspaceBound || got.WorkspacePath != dir {
		t.Fatalf("bound conversation = %+v", got)
	}
	if err := projectRepo.BindWorkspace(context.Background(), conversation.ID, t.TempDir()); !errors.Is(err, ErrWorkspaceBound) {
		t.Fatalf("second bind = %v, want ErrWorkspaceBound", err)
	}
	if err := projectRepo.BindWorkspace(context.Background(), "missing-conversation", dir); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing bind = %v, want ErrNotFound", err)
	}
}
