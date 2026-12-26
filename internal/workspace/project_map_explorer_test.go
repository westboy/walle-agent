package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProjectMapExplorerPersistsToAppDataByDefault(t *testing.T) {
	workspace := t.TempDir()
	dataDir := t.TempDir()
	writeProjectMapFixture(t, workspace, "go.mod", "module demo")
	writeProjectMapFixture(t, workspace, "internal/app/main.go", "package main")
	writeProjectMapFixture(t, workspace, ".env.secret", "TOKEN=do-not-leak")
	explorer := NewProjectMapExplorer(dataDir, nil, func(text string) int { return len([]rune(text)) })
	defer explorer.Stop()

	status, err := explorer.Refresh(context.Background(), workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Exists || status.Stale || status.Location != "app_data" {
		t.Fatalf("status = %+v", status)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".walle")); !os.IsNotExist(err) {
		t.Fatalf("default persistence wrote project directory: %v", err)
	}
	jsonPath := filepath.Join(dataDir, projectMapDataDirectory, projectMapDirectoryKey(status.WorkspaceKey), projectMapJSONName)
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var document ProjectMapDocument
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	if document.SchemaVersion != ProjectMapSchemaVersion || document.WorkspaceKey != status.WorkspaceKey {
		t.Fatalf("document = %+v", document)
	}
	for _, forbidden := range []string{workspace, "TOKEN=do-not-leak", ".env.secret", "package main"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("document leaked %q:\n%s", forbidden, data)
		}
	}
	markdownPath := filepath.Join(dataDir, projectMapDataDirectory, projectMapDirectoryKey(status.WorkspaceKey), projectMapMarkdownName)
	markdown, err := os.ReadFile(markdownPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(markdown), "自动生成") || !strings.Contains(string(markdown), "新鲜度：fresh") || !strings.Contains(string(markdown), "internal/app/main.go") {
		t.Fatalf("markdown = %s", markdown)
	}
}

func TestProjectMapExplorerPersistsToWorkspaceOnlyWhenEnabled(t *testing.T) {
	workspace := t.TempDir()
	dataDir := t.TempDir()
	writeProjectMapFixture(t, workspace, "frontend/src/main.ts", "export {}")
	explorer := NewProjectMapExplorer(dataDir, nil, nil)
	defer explorer.Stop()
	if _, err := explorer.Refresh(context.Background(), workspace, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{projectMapJSONName, projectMapMarkdownName} {
		if _, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(projectMapWorkspaceDir), name)); err != nil {
			t.Fatalf("workspace map %s missing: %v", name, err)
		}
	}
	for _, name := range []string{"docs", ".gitignore"} {
		if _, err := os.Stat(filepath.Join(workspace, name)); !os.IsNotExist(err) {
			t.Fatalf("explorer modified %s: %v", name, err)
		}
	}
}

func TestProjectMapExplorerStaleAfterDirectoryChange(t *testing.T) {
	workspace := t.TempDir()
	explorer := NewProjectMapExplorer(t.TempDir(), nil, nil)
	defer explorer.Stop()
	if _, err := explorer.Refresh(context.Background(), workspace, false); err != nil {
		t.Fatal(err)
	}
	stale, err := explorer.Stale(context.Background(), workspace)
	if err != nil || stale {
		t.Fatalf("fresh map stale=%v err=%v", stale, err)
	}
	writeProjectMapFixture(t, workspace, "src/new.go", "package src")
	stale, err = explorer.Stale(context.Background(), workspace)
	if err != nil || !stale {
		t.Fatalf("changed map stale=%v err=%v", stale, err)
	}
}

func TestWriteProjectMapPairFailurePreservesPreviousFiles(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeProjectMapPair(root, []byte(`{"schema_version":1}`), []byte("old markdown")); err != nil {
		t.Fatal(err)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writeProjectMapPair(root, []byte(`{"schema_version":2}`), []byte("new markdown")); err == nil {
		t.Fatal("closed root accepted write")
	}
	jsonData, err := os.ReadFile(filepath.Join(dir, projectMapJSONName))
	if err != nil || string(jsonData) != `{"schema_version":1}` {
		t.Fatalf("previous json changed: %q, %v", jsonData, err)
	}
	markdown, err := os.ReadFile(filepath.Join(dir, projectMapMarkdownName))
	if err != nil || string(markdown) != "old markdown" {
		t.Fatalf("previous markdown changed: %q, %v", markdown, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") || strings.Contains(entry.Name(), ".backup-") {
			t.Fatalf("unfinished file left behind: %s", entry.Name())
		}
	}
}

func TestProjectMapExplorerRefreshBypassesCache(t *testing.T) {
	workspace := t.TempDir()
	writeProjectMapFixture(t, workspace, "go.mod", "module demo")
	cache := NewProjectMapCache()
	explorer := NewProjectMapExplorer(t.TempDir(), cache, nil)
	defer explorer.Stop()
	first, err := explorer.Refresh(context.Background(), workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	second, err := explorer.Refresh(context.Background(), workspace, false)
	if err != nil {
		t.Fatal(err)
	}
	if !second.GeneratedAt.After(first.GeneratedAt) {
		t.Fatalf("manual refresh reused cached generation time: %v -> %v", first.GeneratedAt, second.GeneratedAt)
	}
	cache.mu.Lock()
	var cachedAt time.Time
	for _, entry := range cache.entries {
		cachedAt = entry.result.GeneratedAt
	}
	cache.mu.Unlock()
	if !cachedAt.Equal(second.GeneratedAt) {
		t.Fatalf("manual refresh did not update cache: %v -> %v", cachedAt, second.GeneratedAt)
	}
}

func TestProjectMapExplorerRejectsReplacedWorkspaceIdentity(t *testing.T) {
	workspace := t.TempDir()
	writeProjectMapFixture(t, workspace, "go.mod", "module demo")
	canonical, _, identity, err := CanonicalizeDirectoryWithIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	explorer := NewProjectMapExplorer(t.TempDir(), nil, nil)
	defer explorer.Stop()
	oldPath := workspace + "-old"
	if err := os.Rename(workspace, oldPath); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(oldPath)
	if err := os.Mkdir(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	err = explorer.scan(context.Background(), canonical, identity, false, true)
	if !errors.Is(err, ErrWorkspaceIdentityInvalid) {
		t.Fatalf("replaced workspace error = %v", err)
	}
}

func TestProjectMapExplorerRejectsWorkspaceSymlinkEscape(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(workspace, ".walle")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	explorer := NewProjectMapExplorer(t.TempDir(), nil, nil)
	defer explorer.Stop()
	if _, err := explorer.Refresh(context.Background(), workspace, true); err == nil {
		t.Fatal("workspace persistence followed .walle symlink")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("workspace persistence escaped through symlink: %v", entries)
	}
}

func TestProjectMapExplorerStaleAfterGitHeadChange(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	workspace := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", workspace}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	runGit("init", "--quiet")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "test")
	writeProjectMapFixture(t, workspace, "README.md", "first")
	runGit("add", "README.md")
	runGit("commit", "--quiet", "-m", "first")
	explorer := NewProjectMapExplorer(t.TempDir(), nil, nil)
	defer explorer.Stop()
	if _, err := explorer.Refresh(context.Background(), workspace, false); err != nil {
		t.Fatal(err)
	}
	if stale, err := explorer.Stale(context.Background(), workspace); err != nil || stale {
		t.Fatalf("fresh git map stale=%v err=%v", stale, err)
	}
	writeProjectMapFixture(t, workspace, "README.md", "second")
	runGit("add", "README.md")
	runGit("commit", "--quiet", "-m", "second")
	if stale, err := explorer.Stale(context.Background(), workspace); err != nil || !stale {
		t.Fatalf("changed git map stale=%v err=%v", stale, err)
	}
}

func TestProjectMapExplorerCancelIdentityReusesSerializedJob(t *testing.T) {
	workspace := t.TempDir()
	_, _, identity, err := CanonicalizeDirectoryWithIdentity(workspace)
	if err != nil {
		t.Fatal(err)
	}
	explorer := NewProjectMapExplorer(t.TempDir(), nil, nil)
	defer explorer.Stop()
	if err := explorer.Schedule(context.Background(), workspace, false, false); err != nil {
		t.Fatal(err)
	}
	key := ProjectMapWorkspaceKey(identity)
	explorer.mu.Lock()
	job := explorer.jobs[key]
	explorer.mu.Unlock()
	if job == nil {
		t.Fatal("scheduled job missing")
	}
	explorer.CancelIdentity(identity)
	if !job.cancelled {
		t.Fatal("identity cancel did not mark job cancelled")
	}
	if err := explorer.Schedule(context.Background(), workspace, false, false); err != nil {
		t.Fatal(err)
	}
	explorer.mu.Lock()
	reused := explorer.jobs[key]
	explorer.mu.Unlock()
	if reused != job || reused.cancelled {
		t.Fatal("reschedule did not reuse the serialized job")
	}
}

func TestProjectMapPersistEnabledRequiresExplicitOne(t *testing.T) {
	for _, value := range []string{"", "0", "true", "yes", "on", "2"} {
		if ProjectMapPersistEnabled(value) {
			t.Fatalf("project persistence enabled for %q", value)
		}
	}
	if !ProjectMapPersistEnabled(" 1 ") {
		t.Fatal("explicit project persistence setting was rejected")
	}
}

func TestResolveProjectContextVariantIsStable(t *testing.T) {
	if got := ResolveProjectContextVariant("workspace", ""); got != ProjectMapVariantDefault {
		t.Fatalf("default variant = %q", got)
	}
	if got := ResolveProjectContextVariant("workspace", "control"); got != ProjectMapVariantControl {
		t.Fatalf("control variant = %q", got)
	}
	if got := ResolveProjectContextVariant("workspace", "treatment"); got != ProjectMapVariantTreatment {
		t.Fatalf("treatment variant = %q", got)
	}
	first := ResolveProjectContextVariant("workspace", "auto")
	second := ResolveProjectContextVariant("workspace", "auto")
	if first != second || (first != ProjectMapVariantTreatment && first != ProjectMapVariantControl) {
		t.Fatalf("auto variant unstable: %q, %q", first, second)
	}
}

func TestProjectMapStatusExpires(t *testing.T) {
	document := ProjectMapDocument{GeneratedAt: time.Now().Add(-ProjectMapStaleAfter - time.Minute)}
	if status := projectMapStatusFromDocument(document, "app_data"); !status.Stale {
		t.Fatalf("expired status = %+v", status)
	}
}
