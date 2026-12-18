package plan

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDiffBaselinesReportsContentAndGitChanges(t *testing.T) {
	before := &Baseline{Git: &GitBaseline{Root: "repo", Branch: "main", Head: "a"}, Files: []FileBaseline{{Path: "a.txt", Worktree: &FileState{Exists: true, Type: "file", SHA256: "a"}}}}
	after := &Baseline{Git: &GitBaseline{Root: "repo", Branch: "main", Head: "b"}, Files: []FileBaseline{{Path: "a.txt", Worktree: &FileState{Exists: true, Type: "file", SHA256: "b"}}}}
	changes := DiffBaselines(before, after)
	if len(changes) != 2 || changes[0].Kind != "git" || changes[1].Kind != "worktree" {
		t.Fatalf("changes = %+v", changes)
	}
}

func TestBaselineCapturesAndVerifiesNonGitFiles(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	structured := &StructuredPlan{
		Goal: "test", Dependencies: []string{"a.txt"}, WritePaths: []string{"new.txt"},
		Steps: []Step{{Title: "step"}}, Validations: []ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
	baseline, err := Capture(ctx, workspace, structured)
	if err != nil {
		t.Fatal(err)
	}
	if baseline.Git != nil {
		t.Fatalf("non-git workspace has git baseline: %+v", baseline.Git)
	}
	if len(baseline.Files) != 2 || !baseline.Files[0].Worktree.Exists || baseline.Files[1].Worktree.Exists {
		t.Fatalf("unexpected file baseline: %+v", baseline.Files)
	}
	changes, err := Verify(ctx, workspace, structured, baseline)
	if err != nil || len(changes) != 0 {
		t.Fatalf("unchanged baseline = %+v, %v", changes, err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	changes, err = Verify(ctx, workspace, structured, baseline)
	if err != nil || len(changes) != 1 || changes[0].Kind != "worktree" || changes[0].Path != "a.txt" {
		t.Fatalf("content change = %+v, %v", changes, err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "new.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	changes, err = Verify(ctx, workspace, structured, baseline)
	if err != nil || len(changes) != 2 {
		t.Fatalf("new file change = %+v, %v", changes, err)
	}
}

func TestDirectoryDriftOnlyAllowedInTaskBaseline(t *testing.T) {
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, "result"), 0o755); err != nil {
		t.Fatal(err)
	}
	task, err := CapturePaths(t.Context(), workspace, []string{"result"})
	if err != nil || len(task.Files) != 1 || task.Files[0].Worktree.Type != "directory" {
		t.Fatalf("task baseline = %+v, %v", task, err)
	}
	structured := &StructuredPlan{
		Goal: "test", Dependencies: []string{"result"}, WritePaths: []string{"new.txt"},
		Steps: []Step{{Title: "step"}}, Validations: []ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
	if err := structured.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := Capture(t.Context(), workspace, structured); err == nil {
		t.Fatal("plan accepted a directory instead of a file")
	}
}

func TestBaselineRejectsSymbolicLinks(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(workspace, "link.txt")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	structured := &StructuredPlan{
		Goal: "test", WritePaths: []string{"link.txt"}, Steps: []Step{{Title: "step"}},
		Validations: []ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
	if _, err := Capture(context.Background(), workspace, structured); err == nil {
		t.Fatal("symbolic link must be rejected")
	}
}

func TestGitBaselineTracksHeadIndexWorktreeAndBranch(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	ctx := context.Background()
	workspace := initGitRepo(t)
	structured := &StructuredPlan{
		Goal: "test", Dependencies: []string{"a.txt"}, WritePaths: []string{"b.txt"},
		Steps: []Step{{Title: "step"}}, Validations: []ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
	baseline, err := Capture(ctx, workspace, structured)
	if err != nil {
		t.Fatal(err)
	}
	if baseline.Git == nil || baseline.Git.Head == "" || baseline.Git.Branch == "" {
		t.Fatalf("git context missing: %+v", baseline.Git)
	}
	if !baseline.Files[0].Index.Exists || !baseline.Files[0].Worktree.Exists || baseline.Files[0].Index.SHA256 != baseline.Files[0].Worktree.SHA256 {
		t.Fatalf("tracked file baseline mismatch: %+v", baseline.Files[0])
	}
	changes, err := Verify(ctx, workspace, structured, baseline)
	if err != nil || len(changes) != 0 {
		t.Fatalf("unchanged git baseline = %+v, %v", changes, err)
	}

	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("worktree change"), 0o644); err != nil {
		t.Fatal(err)
	}
	changes, err = Verify(ctx, workspace, structured, baseline)
	if err != nil || len(changes) != 1 || changes[0].Kind != "worktree" {
		t.Fatalf("worktree change = %+v, %v", changes, err)
	}
	baseline, err = Capture(ctx, workspace, structured)
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, workspace, "add", "a.txt")
	changes, err = Verify(ctx, workspace, structured, baseline)
	if err != nil || len(changes) != 1 || changes[0].Kind != "index" {
		t.Fatalf("index change = %+v, %v", changes, err)
	}
	baseline, err = Capture(ctx, workspace, structured)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "b.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	changes, err = Verify(ctx, workspace, structured, baseline)
	if err != nil || len(changes) != 2 {
		t.Fatalf("untracked new file = %+v, %v", changes, err)
	}
	baseline, err = Capture(ctx, workspace, structured)
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, workspace, "checkout", "-q", "-b", "other")
	changes, err = Verify(ctx, workspace, structured, baseline)
	if err != nil || len(changes) != 1 || changes[0].Kind != "git" {
		t.Fatalf("branch change = %+v, %v", changes, err)
	}
}

func TestGitBaselineCapturesRenameEndpoints(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	workspace := initGitRepo(t)
	runGit(t, workspace, "mv", "a.txt", "renamed.txt")
	structured := &StructuredPlan{
		Goal: "test", WritePaths: []string{"renamed.txt"}, Renames: []Rename{{From: "a.txt", To: "renamed.txt"}},
		Steps: []Step{{Title: "step"}}, Validations: []ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
	baseline, err := Capture(context.Background(), workspace, structured)
	if err != nil {
		t.Fatal(err)
	}
	want := []RenameState{{From: "a.txt", To: "renamed.txt"}}
	if baseline.Git == nil || !reflect.DeepEqual(baseline.Git.Renames, want) {
		t.Fatalf("rename baseline = %+v, want %+v", baseline.Git, want)
	}
}

func TestGitBaselineRejectsUnmergedIndex(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	workspace := initGitRepo(t)
	command := exec.Command("git", "-C", workspace, "symbolic-ref", "--short", "HEAD")
	mainBranch, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	runGit(t, workspace, "checkout", "-q", "-b", "side")
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("side"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, workspace, "add", "a.txt")
	runGit(t, workspace, "commit", "-q", "-m", "side")
	runGit(t, workspace, "checkout", "-q", strings.TrimSpace(string(mainBranch)))
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("main"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, workspace, "add", "a.txt")
	runGit(t, workspace, "commit", "-q", "-m", "main")
	merge := exec.Command("git", "-C", workspace, "merge", "side")
	if err := merge.Run(); err == nil {
		t.Fatal("expected merge conflict")
	}
	structured := &StructuredPlan{
		Goal: "test", Dependencies: []string{"a.txt"}, WritePaths: []string{"b.txt"},
		Steps: []Step{{Title: "step"}}, Validations: []ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
	_, err = Capture(t.Context(), workspace, structured)
	if !errors.Is(err, ErrBaselineTemporary) {
		t.Fatalf("unmerged baseline error = %v, want ErrBaselineTemporary", err)
	}
}

func TestGitBaselineBatchesMultipleIndexedFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	workspace := initGitRepo(t)
	if err := os.WriteFile(filepath.Join(workspace, "c.txt"), []byte("charlie"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, workspace, "add", "c.txt")
	runGit(t, workspace, "commit", "-q", "-m", "add c")
	structured := &StructuredPlan{
		Goal: "test", Dependencies: []string{"a.txt", "c.txt"}, WritePaths: []string{"b.txt"},
		Steps: []Step{{Title: "step"}}, Validations: []ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
	baseline, err := Capture(t.Context(), workspace, structured)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range baseline.Files {
		if file.Path == "b.txt" {
			if file.Index != nil || file.Worktree == nil || file.Worktree.Exists {
				t.Fatalf("unexpected write-path baseline: %+v", file)
			}
			continue
		}
		if file.Index == nil || file.Worktree == nil || file.Index.SHA256 != file.Worktree.SHA256 {
			t.Fatalf("batched baseline mismatch for %s: %+v", file.Path, file)
		}
	}
	changes, err := Verify(t.Context(), workspace, structured, baseline)
	if err != nil || len(changes) != 0 {
		t.Fatalf("unchanged batched baseline = %+v, %v", changes, err)
	}
}

func TestGitPathspecBatchingStaysWithinCommandLimits(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	workspace := initGitRepo(t)
	paths := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		paths = append(paths, strings.Repeat("x", 150)+string(rune('a'+i%26))+".txt")
	}
	raw, err := gitRawOutputPathspecs(t.Context(), workspace, []string{"ls-files", "--stage", "-z", "--"}, paths)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 0 {
		t.Fatalf("unexpected index output for missing paths: %q", raw)
	}
}

func TestBaselineCaptureDeadlineIsTemporary(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	structured := &StructuredPlan{
		Goal: "test", WritePaths: []string{"a.txt"}, Steps: []Step{{Title: "step"}},
		Validations: []ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
	_, err := Capture(ctx, t.TempDir(), structured)
	if !errors.Is(err, ErrBaselineTemporary) {
		t.Fatalf("canceled baseline error = %v, want ErrBaselineTemporary", err)
	}
}

func initGitRepo(t *testing.T) string {
	t.Helper()
	workspace := t.TempDir()
	runGit(t, workspace, "init", "-q")
	runGit(t, workspace, "config", "user.email", "test@example.com")
	runGit(t, workspace, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, workspace, "add", "a.txt")
	runGit(t, workspace, "commit", "-q", "-m", "initial")
	return workspace
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}
