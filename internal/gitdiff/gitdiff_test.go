package gitdiff

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangesReadsStagedUnstagedAndUntracked(t *testing.T) {
	repo := initRepo(t)
	writeFile(t, repo, "a.txt", "alpha\n")
	runGit(t, repo, "add", "a.txt")
	runGit(t, repo, "commit", "-q", "-m", "initial")
	writeFile(t, repo, "a.txt", "alpha\nstaged\n")
	runGit(t, repo, "add", "a.txt")
	writeFile(t, repo, "a.txt", "alpha\nstaged\nunstaged\n")
	writeFile(t, repo, "untracked.txt", "untracked\n")

	snapshot, err := Changes(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Available || len(snapshot.Changes) != 3 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	assertChange(t, snapshot.Changes, CategoryStaged, "a.txt", "")
	assertChange(t, snapshot.Changes, CategoryUnstaged, "a.txt", "")
	assertChange(t, snapshot.Changes, CategoryUntracked, "untracked.txt", "")
	for _, change := range snapshot.Changes {
		if change.Added == nil || *change.Added != 1 || change.Removed == nil || *change.Removed != 0 {
			t.Fatalf("missing per-category stats: %+v", change)
		}
	}

	staged, err := ReadDiff(context.Background(), repo, CategoryStaged, "a.txt", 1, 500)
	if err != nil || !strings.Contains(staged.Content, "+staged") || strings.Contains(staged.Content, "+unstaged") {
		t.Fatalf("staged diff = %+v, %v", staged, err)
	}
	unstaged, err := ReadDiff(context.Background(), repo, CategoryUnstaged, "a.txt", 1, 500)
	if err != nil || !strings.Contains(unstaged.Content, "+unstaged") {
		t.Fatalf("unstaged diff = %+v, %v", unstaged, err)
	}
	untracked, err := ReadDiff(context.Background(), repo, CategoryUntracked, "untracked.txt", 1, 500)
	if err != nil || !strings.Contains(untracked.Content, "+untracked") {
		t.Fatalf("untracked diff = %+v, %v", untracked, err)
	}
}

func TestNumstatHandlesRenameTabsAndBinary(t *testing.T) {
	changes := []Change{{Category: CategoryStaged, Path: "new\tname.go"}, {Category: CategoryStaged, Path: "data.bin"}}
	applyNumstat(changes, CategoryStaged, []byte("2\t4\t\x00before.go\x00new\tname.go\x00-\t-\tdata.bin\x00"))
	if changes[0].Added == nil || *changes[0].Added != 2 || *changes[0].Removed != 4 || changes[1].Added != nil {
		t.Fatal(changes)
	}
}

func TestChangesFiltersRepositorySubdirectory(t *testing.T) {
	repo := initRepo(t)
	writeFile(t, repo, "inside/sub/file.txt", "inside\n")
	writeFile(t, repo, "outside.txt", "outside\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "initial")
	writeFile(t, repo, "inside/sub/file.txt", "inside changed\n")
	writeFile(t, repo, "outside.txt", "outside changed\n")

	workspace := filepath.Join(repo, "inside")
	snapshot, err := Changes(context.Background(), workspace)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Changes) != 1 || snapshot.Changes[0].Path != "sub/file.txt" {
		t.Fatalf("subdirectory snapshot = %+v", snapshot)
	}
	diff, err := ReadDiff(context.Background(), workspace, CategoryUnstaged, "sub/file.txt", 1, 500)
	if err != nil || !strings.Contains(diff.Content, "+inside changed") {
		t.Fatalf("subdirectory diff = %+v, %v", diff, err)
	}
	outside, err := ReadDiff(context.Background(), workspace, CategoryUnstaged, "outside.txt", 1, 500)
	if err != nil || outside.Content != "" || outside.Message == "" {
		t.Fatalf("outside path must not expose a diff: %+v, %v", outside, err)
	}
}

func TestChangesReportsRenameEndpoints(t *testing.T) {
	repo := initRepo(t)
	writeFile(t, repo, "old.txt", "rename\n")
	runGit(t, repo, "add", "old.txt")
	runGit(t, repo, "commit", "-q", "-m", "initial")
	runGit(t, repo, "mv", "old.txt", "new.txt")

	snapshot, err := Changes(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	assertChange(t, snapshot.Changes, CategoryStaged, "new.txt", "old.txt")
	diff, err := ReadDiff(context.Background(), repo, CategoryStaged, "new.txt", 1, 500)
	if err != nil || !strings.Contains(diff.Content, "rename from old.txt") || !strings.Contains(diff.Content, "rename to new.txt") {
		t.Fatalf("rename diff = %+v, %v", diff, err)
	}
}

func TestReadDiffMarksBinaryAndPaginatesWithVersion(t *testing.T) {
	repo := initRepo(t)
	writeFile(t, repo, "binary.bin", "text\x00more")
	snapshot, err := Changes(context.Background(), repo)
	if err != nil || len(snapshot.Changes) != 1 {
		t.Fatalf("binary snapshot = %+v, %v", snapshot, err)
	}
	binary, err := ReadDiff(context.Background(), repo, CategoryUntracked, "binary.bin", 1, 500)
	if err != nil || !binary.Binary || binary.Content != "" {
		t.Fatalf("binary diff = %+v, %v", binary, err)
	}

	lines := make([]string, 600)
	for i := range lines {
		lines[i] = "line"
	}
	writeFile(t, repo, "large.txt", strings.Join(lines, "\n"))
	first, err := ReadDiff(context.Background(), repo, CategoryUntracked, "large.txt", 1, 500)
	if err != nil || !first.Truncated || first.NextOffset != 501 || first.Version == "" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	second, err := ReadDiff(context.Background(), repo, CategoryUntracked, "large.txt", first.NextOffset, 500)
	if err != nil || second.Truncated || second.Version != first.Version {
		t.Fatalf("second page = %+v, %v", second, err)
	}
	writeFile(t, repo, "large.txt", strings.Join(lines, "\n")+"changed")
	changed, err := ReadDiff(context.Background(), repo, CategoryUntracked, "large.txt", 1, 500)
	if err != nil || changed.Version == first.Version {
		t.Fatalf("changed version = %+v, %v", changed, err)
	}
}

func TestNonGitWorkspaceReturnsExplicitState(t *testing.T) {
	workspace := t.TempDir()
	snapshot, err := Changes(context.Background(), workspace)
	if err != nil || snapshot.Available || snapshot.Message == "" {
		t.Fatalf("non-git snapshot = %+v, %v", snapshot, err)
	}
	diff, err := ReadDiff(context.Background(), workspace, CategoryUnstaged, "a.txt", 1, 500)
	if err != nil || diff.Message == "" || diff.Content != "" {
		t.Fatalf("non-git diff = %+v, %v", diff, err)
	}
	repositoryContext, err := ReadContext(context.Background(), workspace)
	if err != nil || repositoryContext.Available || repositoryContext.Message == "" {
		t.Fatalf("non-git context = %+v, %v", repositoryContext, err)
	}
}

func TestReadContextTracksBranchAndDetachedHead(t *testing.T) {
	repo := initRepo(t)
	writeFile(t, repo, "a.txt", "alpha\n")
	runGit(t, repo, "add", "a.txt")
	runGit(t, repo, "commit", "-q", "-m", "initial")
	runGit(t, repo, "branch", "-M", "main")

	main, err := ReadContext(context.Background(), repo)
	if err != nil || !main.Available || main.Branch != "main" || main.Head == "" || main.Detached {
		t.Fatalf("main context = %+v, %v", main, err)
	}
	runGit(t, repo, "checkout", "-q", "-b", "feature/ui")
	feature, err := ReadContext(context.Background(), repo)
	if err != nil || feature.Branch != "feature/ui" || feature.Head != main.Head || feature.Detached {
		t.Fatalf("feature context = %+v, %v", feature, err)
	}
	runGit(t, repo, "checkout", "-q", "--detach")
	detached, err := ReadContext(context.Background(), repo)
	if err != nil || !detached.Available || !detached.Detached || detached.Branch != "" || detached.Head != main.Head {
		t.Fatalf("detached context = %+v, %v", detached, err)
	}
}

func assertChange(t *testing.T, changes []Change, category, path, oldPath string) {
	t.Helper()
	for _, change := range changes {
		if change.Category == category && change.Path == path && change.OldPath == oldPath {
			return
		}
	}
	t.Fatalf("change %s %s %q not found in %+v", category, path, oldPath, changes)
}

func initRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "config", "user.email", "test@example.com")
	runGit(t, repo, "config", "user.name", "Test")
	return repo
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func writeFile(t *testing.T, root, path, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadContextCountsDirtyWithinWorkspace(t *testing.T) {
	repo := initRepo(t)
	writeFile(t, repo, "inside/sub/a.txt", "alpha\n")
	writeFile(t, repo, "outside.txt", "outside\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-q", "-m", "initial")
	runGit(t, repo, "branch", "-M", "main")
	writeFile(t, repo, "inside/sub/a.txt", "alpha\nchanged\n")
	writeFile(t, repo, "inside/sub/untracked.txt", "untracked\n")
	writeFile(t, repo, "outside.txt", "outside changed\n")

	rootRaw, rootRawErr := runGitLimited(context.Background(), repo, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none", "--", ".")
	if rootRawErr != nil || len(rootRaw) == 0 {
		t.Fatalf("root status raw = %q, err = %v", rootRaw, rootRawErr)
	}
	rootCount, rootTruncated, rootErr := readDirtyCount(context.Background(), repo)
	if rootErr != nil || rootCount != 3 || rootTruncated {
		t.Fatalf("root dirty count = %d, truncated = %v, err = %v", rootCount, rootTruncated, rootErr)
	}
	workspace := filepath.Join(repo, "inside")
	context, err := ReadProjectContext(context.Background(), workspace)
	if err != nil {
		t.Fatal(err)
	}
	if !context.Available || context.Branch != "main" || !context.DirtyKnown || context.DirtyCount != 2 || context.DirtyTruncated {
		t.Fatalf("workspace context = %+v", context)
	}
	if strings.Contains(context.Branch, "inside") || strings.Contains(context.Head, workspace) {
		t.Fatalf("context leaked workspace path: %+v", context)
	}
}

func TestStatusCountingBufferReportsPartialLineCount(t *testing.T) {
	buffer := &statusCountingBuffer{limit: 5}
	written, err := buffer.Write([]byte("a\nb\nc\n"))
	if !errors.Is(err, ErrDiffTooLarge) || written != 5 || !buffer.exceeded || buffer.lines != 2 {
		t.Fatalf("buffer = %+v, written = %d, err = %v", buffer, written, err)
	}
}

func TestStatusCountingBufferReadFromCountsLines(t *testing.T) {
	buffer := &statusCountingBuffer{limit: 16}
	read, err := buffer.ReadFrom(strings.NewReader("a\nb\nc\n"))
	if err != nil || read != 6 || buffer.lines != 3 {
		t.Fatalf("buffer = %+v, read = %d, err = %v", buffer, read, err)
	}
}
