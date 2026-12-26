package services

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"walle-agent/internal/storage"
	"walle-agent/internal/workspace"
)

func TestFileServiceGitChangesAndReadDiff(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := initFileGitRepo(t)
	writeFileTestFile(t, filepath.Join(repo, "a.txt"), "alpha\n")
	runFileGit(t, repo, "add", "a.txt")
	runFileGit(t, repo, "commit", "-q", "-m", "initial")
	writeFileTestFile(t, filepath.Join(repo, "a.txt"), "alpha\nstaged\n")
	runFileGit(t, repo, "add", "a.txt")
	writeFileTestFile(t, filepath.Join(repo, "a.txt"), "alpha\nstaged\nunstaged\n")
	writeFileTestFile(t, filepath.Join(repo, "new.txt"), "new\n")
	conversation := &storage.Conversation{Title: "Git", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: repo}
	conversations := storage.NewConversationRepo(db)
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	service := NewFileService(t.TempDir(), workspace.NewResolver(conversations, t.TempDir()))
	changes, err := service.GitChanges(conversation.ID)
	if err != nil || !changes.Available || len(changes.Changes) != 3 {
		t.Fatalf("GitChanges = %+v, %v", changes, err)
	}
	staged, err := service.ReadDiff(conversation.ID, "staged", "a.txt", 1, 500)
	if err != nil || !strings.Contains(staged.Content, "+staged") {
		t.Fatalf("staged diff = %+v, %v", staged, err)
	}
	unstaged, err := service.ReadDiff(conversation.ID, "unstaged", "a.txt", 1, 500)
	if err != nil || !strings.Contains(unstaged.Content, "+unstaged") {
		t.Fatalf("unstaged diff = %+v, %v", unstaged, err)
	}
	untracked, err := service.ReadDiff(conversation.ID, "untracked", "new.txt", 1, 500)
	if err != nil || !strings.Contains(untracked.Content, "+new") {
		t.Fatalf("untracked diff = %+v, %v", untracked, err)
	}
}

func TestFileServiceGitNonGitAndUnbound(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conversations := storage.NewConversationRepo(db)
	nonGit := &storage.Conversation{Title: "非 Git", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: t.TempDir()}
	unbound := &storage.Conversation{Title: "未绑定", WorkspaceMode: storage.WorkspaceUnbound}
	for _, conversation := range []*storage.Conversation{nonGit, unbound} {
		if err := conversations.Create(context.Background(), conversation); err != nil {
			t.Fatal(err)
		}
	}
	service := NewFileService(t.TempDir(), workspace.NewResolver(conversations, t.TempDir()))
	changes, err := service.GitChanges(nonGit.ID)
	if err != nil || changes.Available || changes.Message == "" {
		t.Fatalf("non-git changes = %+v, %v", changes, err)
	}
	gitContext, err := service.GitContext(nonGit.ID)
	if err != nil || gitContext.Available || gitContext.Message == "" {
		t.Fatalf("non-git context = %+v, %v", gitContext, err)
	}
	if _, err := service.GitChanges(unbound.ID); !errors.Is(err, workspace.ErrWorkspaceUnbound) {
		t.Fatalf("unbound GitChanges error = %v", err)
	}
	if _, err := service.GitContext(unbound.ID); !errors.Is(err, workspace.ErrWorkspaceUnbound) {
		t.Fatalf("unbound GitContext error = %v", err)
	}
}

func TestFileServiceGitFiltersRepositorySubdirectory(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := initFileGitRepo(t)
	writeFileTestFile(t, filepath.Join(repo, "inside", "a.txt"), "inside\n")
	writeFileTestFile(t, filepath.Join(repo, "outside.txt"), "outside\n")
	runFileGit(t, repo, "add", ".")
	runFileGit(t, repo, "commit", "-q", "-m", "initial")
	writeFileTestFile(t, filepath.Join(repo, "inside", "a.txt"), "inside changed\n")
	writeFileTestFile(t, filepath.Join(repo, "outside.txt"), "outside changed\n")
	conversation := &storage.Conversation{Title: "子目录", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: filepath.Join(repo, "inside")}
	conversations := storage.NewConversationRepo(db)
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	service := NewFileService(t.TempDir(), workspace.NewResolver(conversations, t.TempDir()))
	changes, err := service.GitChanges(conversation.ID)
	if err != nil || len(changes.Changes) != 1 || changes.Changes[0].Path != "a.txt" {
		t.Fatalf("subdirectory changes = %+v, %v", changes, err)
	}
}

func TestFileServiceGitContext(t *testing.T) {
	t.Setenv("WALLE_DATA_DIR", t.TempDir())
	db, err := storage.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	repo := initFileGitRepo(t)
	writeFileTestFile(t, filepath.Join(repo, "a.txt"), "alpha\n")
	runFileGit(t, repo, "add", "a.txt")
	runFileGit(t, repo, "commit", "-q", "-m", "initial")
	runFileGit(t, repo, "branch", "-M", "main")
	conversation := &storage.Conversation{Title: "Git context", WorkspaceMode: storage.WorkspaceBound, WorkspacePath: repo}
	conversations := storage.NewConversationRepo(db)
	if err := conversations.Create(context.Background(), conversation); err != nil {
		t.Fatal(err)
	}
	service := NewFileService(t.TempDir(), workspace.NewResolver(conversations, t.TempDir()))
	gitContext, err := service.GitContext(conversation.ID)
	if err != nil || !gitContext.Available || gitContext.Branch != "main" || gitContext.Head == "" || gitContext.Detached {
		t.Fatalf("GitContext = %+v, %v", gitContext, err)
	}
	runFileGit(t, repo, "checkout", "-q", "--detach")
	gitContext, err = service.GitContext(conversation.ID)
	if err != nil || !gitContext.Available || !gitContext.Detached || gitContext.Branch != "" || gitContext.Head == "" {
		t.Fatalf("detached GitContext = %+v, %v", gitContext, err)
	}
}

func initFileGitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runFileGit(t, repo, "init", "-q")
	runFileGit(t, repo, "config", "user.email", "test@example.com")
	runFileGit(t, repo, "config", "user.name", "Test")
	return repo
}

func runFileGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}
