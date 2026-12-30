package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"walle-agent/internal/provider"
)

func TestScanProjectMapReturnsBoundedPrivateMetadata(t *testing.T) {
	root := t.TempDir()
	fixtures := map[string]string{
		"AGENTS.md":                 "rules",
		"go.mod":                    "module demo",
		"internal/app/main.go":      "package main",
		"frontend/package.json":     `{"name":"web"}`,
		"frontend/pnpm-lock.yaml":   "lockfileVersion: 9",
		"frontend/src/main.ts":      "export {}",
		".env.secret":               "TOKEN=do-not-leak",
		"secret.pem":                "PRIVATE-KEY",
		"node_modules/pkg/index.js": "dependency",
		"assets/image.png":          "binary",
		"probe.db":                  "database",
	}
	for name, content := range fixtures {
		writeProjectMapFixture(t, root, name, content)
	}
	source := openProjectMapTestSource(t, root)
	result, err := ScanProjectMap(context.Background(), source, ProjectMapOptions{
		Path: ".", DisplayRoot: ".", WorkspaceIdentity: "test", Depth: 3, MaxTokens: MaxProjectMapTokens,
		IncludeFiles: true, Estimate: provider.EstimateTextTokens,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"AGENTS.md", "internal/", "frontend/", "main.go", "projects:", "node (pnpm)", "key entrypoints:"} {
		if !strings.Contains(result.Text, want) {
			t.Fatalf("project map missing %q:\n%s", want, result.Text)
		}
	}
	for _, forbidden := range []string{root, ".env.secret", "TOKEN=do-not-leak", "secret.pem", "PRIVATE-KEY", "node_modules", "dependency", "image.png", "probe.db"} {
		if strings.Contains(result.Text, forbidden) {
			t.Fatalf("project map leaked %q:\n%s", forbidden, result.Text)
		}
	}
	if result.Truncated {
		t.Fatalf("unexpected truncation: %+v", result.Degraded)
	}
	if got := provider.EstimateTextTokens(result.Text); got > MaxProjectMapTokens {
		t.Fatalf("project map tokens = %d", got)
	}
}

func TestProjectMapBudgetAndDirectoryOnlyMode(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 80; i++ {
		writeProjectMapFixture(t, root, "src/file-"+string(rune('a'+i%26))+"-"+time.Unix(int64(i), 0).Format("150405")+".go", "package src")
	}
	source := openProjectMapTestSource(t, root)
	budgeted, err := ScanProjectMap(context.Background(), source, ProjectMapOptions{
		Path: ".", DisplayRoot: ".", Depth: 2, MaxTokens: MinProjectMapTokens, IncludeFiles: true, Estimate: provider.EstimateTextTokens,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := provider.EstimateTextTokens(budgeted.Text); got > MinProjectMapTokens {
		t.Fatalf("budgeted tokens = %d:\n%s", got, budgeted.Text)
	}
	if !budgeted.Truncated || !budgeted.BudgetTruncated || !strings.Contains(budgeted.Text, "已按 token 预算裁剪") {
		t.Fatalf("budget truncation not explicit: %+v\n%s", budgeted, budgeted.Text)
	}
	for _, field := range []string{"token_budget", "scanned=81", "returned=", "remaining=", "first=", "next_offset=", "project_map", "depth="} {
		if !strings.Contains(budgeted.Text, field) {
			t.Fatalf("missing %s:\n%s", field, budgeted.Text)
		}
	}
	directories, err := ScanProjectMap(context.Background(), source, ProjectMapOptions{
		Path: ".", DisplayRoot: ".", Depth: 2, MaxTokens: MaxProjectMapTokens, IncludeFiles: false, Estimate: provider.EstimateTextTokens,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(directories.Text, "src/") || strings.Contains(directories.Text, ".go") {
		t.Fatalf("directory-only map = %s", directories.Text)
	}
}

func TestProjectMapCacheTracksDirectoryChangesButNotContentChanges(t *testing.T) {
	root := t.TempDir()
	writeProjectMapFixture(t, root, "src/a.go", "package src\nvar A = 1")
	source := openProjectMapTestSource(t, root)
	cache := NewProjectMapCache()
	options := ProjectMapOptions{Path: ".", DisplayRoot: ".", WorkspaceIdentity: "cache-test", Depth: 2, MaxTokens: MaxProjectMapTokens, IncludeFiles: true}

	first, err := cache.Get(context.Background(), source, options)
	if err != nil || first.CacheState != ProjectMapCacheMiss {
		t.Fatalf("first = %+v, %v", first, err)
	}
	second, err := cache.Get(context.Background(), source, options)
	if err != nil || second.CacheState != ProjectMapCacheHit || !second.GeneratedAt.Equal(first.GeneratedAt) {
		t.Fatalf("second = %+v, %v", second, err)
	}
	writeProjectMapFixture(t, root, "src/a.go", "package src\nvar A = 2")
	third, err := cache.Get(context.Background(), source, options)
	if err != nil || third.CacheState != ProjectMapCacheHit {
		t.Fatalf("content-only change invalidated map: %+v, %v", third, err)
	}
	writeProjectMapFixture(t, root, "src/b.go", "package src")
	fourth, err := cache.Get(context.Background(), source, options)
	if err != nil || fourth.CacheState != ProjectMapCacheMiss || !strings.Contains(fourth.Text, "b.go") {
		t.Fatalf("directory change did not invalidate map: %+v, %v", fourth, err)
	}
}

func TestProjectMapCacheReformatsForDifferentTokenBudgets(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 20; i++ {
		writeProjectMapFixture(t, root, "src/file-"+time.Unix(int64(i), 0).Format("150405")+".go", "package src")
	}
	source := openProjectMapTestSource(t, root)
	cache := NewProjectMapCache()
	options := ProjectMapOptions{Path: ".", DisplayRoot: ".", WorkspaceIdentity: "budget-cache", Depth: 2, MaxTokens: MinProjectMapTokens, IncludeFiles: true, Estimate: provider.EstimateTextTokens}
	first, err := cache.Get(context.Background(), source, options)
	if err != nil || !first.BudgetTruncated {
		t.Fatalf("small budget result = %+v, %v", first, err)
	}
	seen := make(map[string]bool)
	for page := first; ; {
		_, body, ok := strings.Cut(page.Text, "directory map:\n")
		if !ok || options.Estimate(page.Text) > options.MaxTokens {
			t.Fatalf("invalid page:\n%s", page.Text)
		}
		for _, line := range strings.Split(body, "\n") {
			if seen[line] {
				t.Fatalf("duplicate node %s", line)
			}
			seen[line] = true
		}
		_, suffix, more := strings.Cut(page.Text, "next_offset=")
		if !more {
			if !strings.Contains(page.Text, "has_more=false") || len(seen) != len(first.Nodes) {
				t.Fatalf("incomplete traversal: %v\n%s", seen, page.Text)
			}
			break
		}
		var next int
		if _, err := fmt.Sscanf(suffix, "%d", &next); err != nil || next != len(seen) || next <= options.Offset {
			t.Fatalf("bad continuation: %s", page.Text)
		}
		options.Offset = next
		page, err = cache.Get(context.Background(), source, options)
		if err != nil || page.CacheState != ProjectMapCacheHit {
			t.Fatalf("cache page: %v, %s", err, page.CacheState)
		}
	}
	options.Offset = 0
	options.MaxTokens = MaxProjectMapTokens
	second, err := cache.Get(context.Background(), source, options)
	if err != nil {
		t.Fatal(err)
	}
	if second.CacheState != ProjectMapCacheHit || second.BudgetTruncated || second.Truncated || strings.Contains(second.Text, "已按 token 预算裁剪") {
		t.Fatalf("cached result retained old budget truncation: %+v\n%s", second, second.Text)
	}
}

func TestProjectMapCacheSeparatesGitRefAndLinkPolicy(t *testing.T) {
	root := t.TempDir()
	writeProjectMapFixture(t, root, "main.go", "package main")
	source := openProjectMapTestSource(t, root)
	cache := NewProjectMapCache()
	options := ProjectMapOptions{Path: ".", DisplayRoot: ".", WorkspaceIdentity: "git-test", Depth: 2, MaxTokens: MaxProjectMapTokens, IncludeFiles: true, GitBranch: "main", GitHead: "abc123"}
	first, err := cache.Get(context.Background(), source, options)
	if err != nil || first.CacheState != ProjectMapCacheMiss {
		t.Fatalf("first = %+v, %v", first, err)
	}
	options.GitBranch = "feature"
	second, err := cache.Get(context.Background(), source, options)
	if err != nil || second.CacheState != ProjectMapCacheMiss || !strings.Contains(second.Text, "feature@abc123") {
		t.Fatalf("git ref did not invalidate map: %+v, %v", second, err)
	}
	options.FollowLinks = true
	third, err := cache.Get(context.Background(), source, options)
	if err != nil || third.CacheState != ProjectMapCacheMiss {
		t.Fatalf("link policy did not separate cache: %+v, %v", third, err)
	}
}

func TestProjectMapCacheExpiresAndEvicts(t *testing.T) {
	root := t.TempDir()
	writeProjectMapFixture(t, root, "a.txt", "a")
	source := openProjectMapTestSource(t, root)
	now := time.Unix(1_700_000_000, 0)
	cache := NewProjectMapCache()
	cache.ttl = time.Minute
	cache.maxEntries = 1
	cache.now = func() time.Time { return now }
	options := ProjectMapOptions{Path: ".", DisplayRoot: ".", WorkspaceIdentity: "ttl-test", Depth: 1, MaxTokens: MaxProjectMapTokens, IncludeFiles: true}
	if _, err := cache.Get(context.Background(), source, options); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	result, err := cache.Get(context.Background(), source, options)
	if err != nil || result.CacheState != ProjectMapCacheMiss {
		t.Fatalf("expired entry reused: %+v, %v", result, err)
	}
	other := options
	other.WorkspaceIdentity = "other"
	if _, err := cache.Get(context.Background(), source, other); err != nil {
		t.Fatal(err)
	}
	result, err = cache.Get(context.Background(), source, options)
	if err != nil || result.CacheState != ProjectMapCacheMiss {
		t.Fatalf("evicted entry reused: %+v, %v", result, err)
	}
}

func TestProjectMapLinkPolicyDoesNotLeakTargets(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeProjectMapFixture(t, root, "real/inside.txt", "inside")
	writeProjectMapFixture(t, outside, "outside-secret.txt", "outside-secret")
	if err := os.Symlink("real", filepath.Join(root, "internal-link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "external-link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.Symlink("..", filepath.Join(root, "real", "loop")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := os.Symlink("missing", filepath.Join(root, "broken-link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	source := openProjectMapTestSource(t, root)
	options := ProjectMapOptions{Path: ".", DisplayRoot: ".", Depth: 3, MaxTokens: MaxProjectMapTokens, IncludeFiles: true}
	defaultResult, err := ScanProjectMap(context.Background(), source, options)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(defaultResult.Text, "inside.txt") != 1 {
		t.Fatalf("default followed internal link:\n%s", defaultResult.Text)
	}
	for _, want := range []string{"internal-link", "external-link", "external target (not indexed)", "cycle target (not indexed)", "unavailable target (not indexed)"} {
		if !strings.Contains(defaultResult.Text, want) {
			t.Fatalf("link classification missing %q:\n%s", want, defaultResult.Text)
		}
	}
	for _, forbidden := range []string{outside, "outside-secret.txt", "outside-secret"} {
		if strings.Contains(defaultResult.Text, forbidden) {
			t.Fatalf("link target leaked %q:\n%s", forbidden, defaultResult.Text)
		}
	}
	options.FollowLinks = true
	followed, err := ScanProjectMap(context.Background(), source, options)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(followed.Text, "inside.txt") != 2 || !strings.Contains(followed.Text, "internal target (indexed)") {
		t.Fatalf("safe internal link not followed:\n%s", followed.Text)
	}
	if strings.Contains(followed.Text, outside) || strings.Contains(followed.Text, "outside-secret") {
		t.Fatalf("followed map leaked external target:\n%s", followed.Text)
	}
}

func TestProjectMapRejectsInvalidOptions(t *testing.T) {
	source := openProjectMapTestSource(t, t.TempDir())
	for _, options := range []ProjectMapOptions{
		{Path: "../outside", Depth: 2, MaxTokens: 1200},
		{Path: ".", Depth: 5, MaxTokens: 1200},
		{Path: ".", Depth: 2, MaxTokens: 100},
		{Path: ".", Depth: 2, MaxTokens: 4001},
	} {
		if _, err := ScanProjectMap(context.Background(), source, options); !errors.Is(err, ErrProjectMapInvalid) {
			t.Fatalf("options %+v error = %v", options, err)
		}
	}
}

func TestProjectMapSkipsUnreadableDirectories(t *testing.T) {
	root := t.TempDir()
	writeProjectMapFixture(t, root, "visible/a.txt", "a")
	writeProjectMapFixture(t, root, "blocked/secret.txt", "secret")
	base := openProjectMapTestSource(t, root)
	source := ProjectMapSource{Root: base.Root, FS: projectMapDenyFS{FS: base.FS, deny: "blocked"}}
	result, err := ScanProjectMap(context.Background(), source, ProjectMapOptions{
		Path: ".", DisplayRoot: ".", Depth: 3, MaxTokens: MaxProjectMapTokens, IncludeFiles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "visible/") || strings.Contains(result.Text, "secret.txt") || !strings.Contains(strings.Join(result.Degraded, " "), "1 个目录无法读取") {
		t.Fatalf("permission degradation = %+v\n%s", result, result.Text)
	}
	if result.cacheable {
		t.Fatal("degraded map must not enter cache")
	}
}

type projectMapDenyFS struct {
	fs.FS
	deny string
}

func (f projectMapDenyFS) ReadDirLimit(name string, limit int) ([]fs.DirEntry, error) {
	if name == f.deny {
		return nil, fs.ErrPermission
	}
	entries, _, err := readProjectMapDirEntries(f.FS, name, limit)
	return entries, err
}

func openProjectMapTestSource(t *testing.T, root string) ProjectMapSource {
	t.Helper()
	opened, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	return ProjectMapSource{Root: opened, FS: opened.FS()}
}

func writeProjectMapFixture(t *testing.T, root, relative, content string) {
	t.Helper()
	target := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProjectMapScanAndBudgetLimits(t *testing.T) {
	root := t.TempDir()
	for i := 0; i <= projectMapMaxDirEntries; i++ {
		writeProjectMapFixture(t, root, fmt.Sprintf("f%03d.go", i), "")
	}
	source := openProjectMapTestSource(t, root)
	for _, budget := range []int{MinProjectMapTokens, MaxProjectMapTokens} {
		r, err := ScanProjectMap(context.Background(), source, ProjectMapOptions{
			Path: ".", MaxTokens: budget, IncludeFiles: true, Estimate: provider.EstimateTextTokens,
		})
		if err != nil || !r.Truncated || r.BudgetTruncated != (budget == MinProjectMapTokens) || provider.EstimateTextTokens(r.Text) > budget {
			t.Fatalf("budget=%d err=%v\n%s", budget, err, r.Text)
		}
		for _, field := range []string{"dir_limit", "total=unknown", "scanned=200", "dir_list"} {
			if !strings.Contains(r.Text, field) {
				t.Fatalf("missing %s:\n%s", field, r.Text)
			}
		}
	}
}

func TestProjectMapLongPathDoesNotLoop(t *testing.T) {
	name := strings.Repeat("界", 160)
	r := ProjectMapResult{Nodes: []ProjectMapNode{{Path: name, Label: name, Depth: 1, Kind: "file"}}, CacheState: ProjectMapCacheMiss}
	o := ProjectMapOptions{DisplayRoot: ".", Depth: 2, MaxTokens: MinProjectMapTokens, Estimate: provider.EstimateTextTokens}
	text := formatProjectMap(&r, o)
	if o.Estimate(text) > o.MaxTokens || strings.Contains(text, "next_offset=") || !strings.Contains(text, "first=") || !strings.Contains(text, "max_tokens=4000") {
		t.Fatalf("invalid continuation: %s", text)
	}
}
