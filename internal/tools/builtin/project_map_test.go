package builtin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/plan"
	"walle-agent/internal/provider"
	"walle-agent/internal/tools"
)

func TestProjectMapDefaultsBudgetAndCache(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"src/main.go": "package main",
		"go.mod":      "module demo",
		"README.md":   "demo",
	} {
		writeProjectMapToolFixture(t, root, name, content)
	}
	invokable, err := NewProjectMap(root)
	if err != nil {
		t.Fatal(err)
	}
	first, err := invokable.InvokableRun(context.Background(), `{}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# 项目地图", "root: .", "cache: miss", "src/", "main.go", "- .: go"} {
		if !strings.Contains(first, want) {
			t.Fatalf("default map missing %q:\n%s", want, first)
		}
	}
	if strings.Contains(first, root) {
		t.Fatalf("map leaked host path:\n%s", first)
	}
	second, err := invokable.InvokableRun(context.Background(), `{}`)
	if err != nil || !strings.Contains(second, "cache: hit") {
		t.Fatalf("cache hit = %q, %v", second, err)
	}
	budgeted, err := invokable.InvokableRun(context.Background(), `{"max_tokens":256}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := provider.EstimateTextTokens(budgeted); got > 256 {
		t.Fatalf("budgeted map tokens = %d:\n%s", got, budgeted)
	}
	page, err := invokable.InvokableRun(context.Background(), `{"offset":1}`)
	if err != nil || !strings.Contains(page, "offset=1 scanned=4 returned=3 remaining=0") || !strings.Contains(page, "src/main.go") {
		t.Fatalf("offset page = %q, %v", page, err)
	}
	directories, err := invokable.InvokableRun(context.Background(), `{"include_files":false}`)
	if err != nil || !strings.Contains(directories, "src/") || strings.Contains(directories, "main.go") {
		t.Fatalf("directory-only map = %q, %v", directories, err)
	}
}

func TestProjectMapRejectsInvalidAndHostPaths(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	invokable, err := NewProjectMap(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{`{"offset":-1}`, `{"depth":5}`, `{"max_tokens":100}`, `{"path":"../outside"}`} {
		if err := ValidateProjectMapInput(context.Background(), args); err == nil && !strings.Contains(args, "../") {
			t.Fatalf("invalid args accepted: %s", args)
		}
		if _, err := invokable.InvokableRun(context.Background(), args); err == nil {
			t.Fatalf("invalid args executed: %s", args)
		}
	}
	hostArgs, err := json.Marshal(map[string]string{"path": outside})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invokable.InvokableRun(context.Background(), string(hostArgs)); err == nil {
		t.Fatal("host path was accepted")
	} else if strings.Contains(err.Error(), outside) {
		t.Fatalf("host path leaked in error: %v", err)
	}
	if tools.IsFullAccessBuiltinName("project_map") {
		t.Fatal("project_map must not enter full-access whitelist")
	}
}

func TestProjectMapGateSkipsExecution(t *testing.T) {
	invokable, err := NewProjectMapWithGate(t.TempDir(), func(context.Context) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	out, err := invokable.InvokableRun(context.Background(), `{"path":"../outside"}`)
	if err != nil || out != projectMapDisabledNotice {
		t.Fatalf("disabled map = %q, %v", out, err)
	}
}

func TestProjectMapPlanningObservationBypassesCache(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "src")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dependency := filepath.Join(dir, "dependency.txt")
	if err := os.WriteFile(dependency, []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	invokable, err := NewProjectMap(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invokable.InvokableRun(context.Background(), `{"path":"src","depth":2}`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tracker, err := plan.NewGenerationBaseline(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := invokable.InvokableRun(tools.WithWorkspaceObserver(ctx, tracker), `{"path":"src","depth":2}`)
	if err != nil || !strings.Contains(observed, "cache: bypassed") {
		t.Fatalf("observed map = %q, %v", observed, err)
	}
	if err := os.Rename(dependency, filepath.Join(dir, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, before, before); err != nil {
		t.Fatal(err)
	}
	structured := &plan.StructuredPlan{
		Goal: "test", WritePaths: []string{"target.txt"},
		Steps:       []plan.Step{{Title: "step"}},
		Validations: []plan.ValidationItem{{ID: "v1", Name: "test", Action: "test", Expected: "pass"}},
	}
	if _, err := tracker.Capture(ctx, structured); err == nil {
		t.Fatal("cached project map replaced real planning observation")
	}
}

func writeProjectMapToolFixture(t *testing.T, root, relative, content string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
