package workspace

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/hostprobe"
)

func TestDetectProjectBriefIncludesKeyPathsAndSkipsIgnoredDirectories(t *testing.T) {
	root := t.TempDir()
	writeProjectFixture(t, root, "AGENTS.md", "rules\n")
	writeProjectFixture(t, root, ".rule/engineering-contract.md", "contract\n")
	writeProjectFixture(t, root, "go.mod", "module demo\n\ngo 1.26\n")
	writeProjectFixture(t, root, "docs/design.md", "design\n")
	writeProjectFixture(t, root, "frontend/package.json", `{"name":"web"}`)
	writeProjectFixture(t, root, "internal/app/app.go", "package app\n")
	writeProjectFixture(t, root, "node_modules/ignored/package.json", `{"name":"ignored"}`)

	detection, err := DetectProjectBrief(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if detection.GeneratedAt.IsZero() {
		t.Fatal("generatedAt is zero")
	}
	for _, want := range []string{"AGENTS.md", ".rule/", "docs/", "frontend/", "internal/"} {
		if !containsProjectPath(detection.KeyPaths, want) {
			t.Fatalf("key paths missing %q: %v", want, detection.KeyPaths)
		}
	}
	if !containsProjectPath(detection.TopLevel, "docs/") || !containsProjectPath(detection.TopLevel, "frontend/") {
		t.Fatalf("top-level = %v", detection.TopLevel)
	}
	if containsProjectPath(detection.TopLevel, "node_modules/") {
		t.Fatalf("dependency directory leaked: %v", detection.TopLevel)
	}
	formatted := FormatProjectContext(detection)
	if strings.Contains(formatted, root) || strings.Contains(formatted, "node_modules") {
		t.Fatalf("project brief leaked host path or ignored directory:\n%s", formatted)
	}
}

func TestFormatProjectContextWithBudgetTruncatesCompleteLines(t *testing.T) {
	detection := ProjectDetection{
		GeneratedAt: time.Date(2026, time.December, 26, 8, 0, 0, 0, time.UTC),
		Git: &ProjectGitSummary{
			Available: true, Branch: "main", Head: "1234567890abcdef", DirtyKnown: true, DirtyCount: 3,
		},
		TopLevel: []string{"frontend/", "internal/"},
		KeyPaths: []string{"AGENTS.md", "go.mod"},
	}
	for i := 0; i < 30; i++ {
		detection.Profiles = append(detection.Profiles, ProjectProfile{
			Path:    fmt.Sprintf("project-%02d", i),
			Kind:    "node",
			Scripts: []string{strings.Repeat("s", 80)},
		})
	}
	estimate := func(text string) int { return len([]rune(text)) }
	formatted := FormatProjectContextWithBudget(detection, 260, estimate)
	if estimate(formatted) > 260 {
		t.Fatalf("project brief exceeded budget: %d\n%s", estimate(formatted), formatted)
	}
	if !strings.Contains(formatted, projectBudgetMarker) {
		t.Fatalf("truncation marker missing:\n%s", formatted)
	}
	if !strings.Contains(formatted, "dirty: 3") || strings.Contains(formatted, "1234567890abcdef") {
		t.Fatalf("git summary is not compact:\n%s", formatted)
	}
}

func TestFormatProjectContextMarksTruncatedDirtyCountWithoutNames(t *testing.T) {
	detection := ProjectDetection{Git: &ProjectGitSummary{
		Available: true, Branch: "main", Head: "1234567890abcdef", DirtyKnown: true, DirtyCount: 1000, DirtyTruncated: true,
	}}
	formatted := FormatProjectContext(detection)
	if !strings.Contains(formatted, "dirty: 1000+") {
		t.Fatalf("truncated dirty count missing:\n%s", formatted)
	}
	if strings.Contains(formatted, "secret.txt") || strings.Contains(formatted, "/home/") {
		t.Fatalf("git summary leaked file or host path:\n%s", formatted)
	}
}

func TestFormatProjectContextEmptyWorkspaceStaysMinimal(t *testing.T) {
	formatted := FormatProjectContext(ProjectDetection{GeneratedAt: time.Now()})
	if !strings.Contains(formatted, "未识别到已知项目标记") {
		t.Fatalf("empty workspace guidance missing:\n%s", formatted)
	}
	if strings.Contains(formatted, "freshness:") || strings.Contains(formatted, "shell_exec") {
		t.Fatalf("empty workspace brief is not minimal:\n%s", formatted)
	}
}

func containsProjectPath(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestRequiredHostToolsUsesProjectMarkersAndDeclaredPackageManager(t *testing.T) {
	detection := ProjectDetection{Profiles: []ProjectProfile{
		{Kind: "node", PackageManager: "pnpm"},
		{Kind: "go"},
		{Kind: "python"},
		{Kind: "node", PackageManager: "pnpm"},
	}}
	got := RequiredHostTools(detection)
	want := []string{"node", "pnpm", "go", "python"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("RequiredHostTools = %v, want %v", got, want)
	}
}

func TestFormatProjectContextMarksUnavailableAndDegradedHostTools(t *testing.T) {
	snapshot := hostprobe.Snapshot{Entries: []hostprobe.Entry{
		{Name: "node", Status: hostprobe.StatusAvailable},
		{Name: "pnpm", Status: hostprobe.StatusUnavailable},
		{Name: "go", Status: hostprobe.StatusDegraded},
	}}
	formatted := FormatProjectContext(ProjectDetection{
		GeneratedAt: time.Now(),
		Profiles: []ProjectProfile{
			{Path: "frontend", Kind: "node", PackageManager: "pnpm"},
			{Path: ".", Kind: "go"},
		},
		Host: &snapshot,
	})
	for _, want := range []string{"未找到 pnpm 可执行文件", "go 已定位但版本探测失败"} {
		if !strings.Contains(formatted, want) {
			t.Fatalf("project brief missing %q:\n%s", want, formatted)
		}
	}
	if strings.Contains(formatted, "C:\\") || strings.Contains(formatted, "/usr/") {
		t.Fatalf("host warning leaked a path:\n%s", formatted)
	}
}

func TestFormatProjectContextDoesNotWarnOnUnknownHostCapabilities(t *testing.T) {
	formatted := FormatProjectContext(ProjectDetection{
		GeneratedAt: time.Now(),
		Profiles:    []ProjectProfile{{Path: ".", Kind: "go"}},
		Host:        &hostprobe.Snapshot{},
	})
	if strings.Contains(formatted, "可执行文件") || strings.Contains(formatted, "版本探测失败") {
		t.Fatalf("unknown capabilities produced a false warning:\n%s", formatted)
	}
}
