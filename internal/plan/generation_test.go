package plan

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func testPlanForPath(p string) *StructuredPlan {
	return &StructuredPlan{
		Goal: "test", WritePaths: []string{p}, Steps: []Step{{Title: "step"}},
		Validations: []ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
}

func writePlanningFile(t *testing.T, root, name, value string, modTime time.Time) {
	t.Helper()
	filename := filepath.Join(root, name)
	if err := os.WriteFile(filename, []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filename, modTime, modTime); err != nil {
		t.Fatal(err)
	}
}

func TestGenerationChecksDeclaredPathEvenWithoutToolReads(t *testing.T) {
	ctx := context.Background()
	before := time.Now().Add(-time.Hour).Truncate(time.Second)
	after := before.Add(time.Minute)
	for _, operation := range []string{"modify", "create", "remove"} {
		t.Run(operation, func(t *testing.T) {
			root := t.TempDir()
			if operation != "create" {
				writePlanningFile(t, root, "a.txt", "before", before)
			}
			tracker, err := NewGenerationBaseline(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			if operation == "remove" {
				if err := os.Remove(filepath.Join(root, "a.txt")); err != nil {
					t.Fatal(err)
				}
			} else {
				writePlanningFile(t, root, "a.txt", "after!", after)
			}
			if _, err := tracker.Capture(ctx, testPlanForPath("a.txt")); err == nil {
				t.Fatalf("generation accepted a declared path changed by %s", operation)
			}
		})
	}
}

func TestGenerationChecksActualReadContentsEvenWhenMetadataMatches(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	before := time.Now().Add(-time.Hour).Truncate(time.Second)
	writePlanningFile(t, root, "dependency.txt", "before", before)
	tracker, err := NewGenerationBaseline(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.ObserveFile("dependency.txt", []byte("before")); err != nil {
		t.Fatal(err)
	}
	writePlanningFile(t, root, "dependency.txt", "after!", before)
	if _, err := tracker.Capture(ctx, testPlanForPath("target.txt")); err == nil {
		t.Fatal("generation published after a tool-read dependency changed")
	}
}

func TestGenerationPersistsObservedFileAndDirectoryForConfirmation(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	before := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Mkdir(filepath.Join(root, "components"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePlanningFile(t, root, "dependency.txt", "before", before)
	tracker, err := NewGenerationBaseline(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.ObserveFile("dependency.txt", []byte("before")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "components"))
	if err != nil {
		t.Fatal(err)
	}
	if err := tracker.ObserveDirectory("components", entries); err != nil {
		t.Fatal(err)
	}
	structured := testPlanForPath("target.txt")
	baseline, err := tracker.Capture(ctx, structured)
	if err != nil || len(baseline.ReadFiles) != 1 || len(baseline.Directories) != 1 {
		t.Fatalf("publish unchanged workspace: %+v, %v", baseline, err)
	}
	writePlanningFile(t, root, "dependency.txt", "after!", before)
	writePlanningFile(t, root, "components/new.txt", "new", before)
	changes, err := Verify(ctx, root, structured, baseline)
	if err != nil || len(changes) != 2 || changes[0].Kind != "observed_file" || changes[1].Kind != "observed_directory" {
		t.Fatalf("verify observed dependencies: %+v, %v", changes, err)
	}
}

func TestGenerationScopesGitDriftToRelevantPathsAndHead(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	ctx := context.Background()
	root := initGitRepo(t)
	structured := testPlanForPath("a.txt")
	tracker, err := NewGenerationBaseline(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	writePlanningFile(t, root, "unrelated.txt", "unrelated", time.Now())
	runGit(t, root, "add", "unrelated.txt")
	if _, err := tracker.Capture(ctx, structured); err != nil {
		t.Fatalf("unrelated staged change rejected: %v", err)
	}
	runGit(t, root, "commit", "-q", "-m", "advance HEAD")
	if _, err := tracker.Capture(ctx, structured); err == nil {
		t.Fatal("generation accepted a changed HEAD without tool reads")
	}
}

func TestGenerationBaselineSkipsIgnoredDirectoriesBeforeEntryLimit(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	for _, dir := range []string{"frontend/node_modules/pkg", "internal"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	before := time.Now().Add(-time.Hour).Truncate(time.Second)
	writePlanningFile(t, root, "a.txt", "alpha", before)
	writePlanningFile(t, root, "frontend/node_modules/pkg/index.js", "dependency", before)
	writePlanningFile(t, root, "internal/service.go", "source", before)

	// 依赖目录必须先于条目上限跳过，否则 internal 源码目录无法完成初始扫描。
	tracker, err := newGenerationBaseline(ctx, root, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tracker.Capture(ctx, testPlanForPath("internal/service.go")); err != nil {
		t.Fatalf("source plan rejected because dependency directory consumed scan budget: %v", err)
	}
	if _, err := tracker.Capture(ctx, testPlanForPath("frontend/node_modules/pkg/index.js")); err == nil {
		t.Fatal("plan published a path inside an intentionally unverified dependency directory")
	}
}
