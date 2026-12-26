package workspace

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	projectMapCacheTTL        = 60 * time.Second
	projectMapCacheMaxEntries = 32
)

type projectMapCacheKey struct {
	workspaceIdentity string
	path              string
	displayRoot       string
	depth             int
	includeFiles      bool
	followLinks       bool
	indexVersion      int
	gitHead           string
	gitRef            string
}

type projectMapCacheEntry struct {
	result    ProjectMapResult
	expiresAt time.Time
}

// ProjectMapCache 保存有界的进程内项目地图，并通过目录项指纹复核新鲜度。
type ProjectMapCache struct {
	mu         sync.Mutex
	entries    map[projectMapCacheKey]projectMapCacheEntry
	ttl        time.Duration
	maxEntries int
	now        func() time.Time
}

// NewProjectMapCache 创建默认 60 秒、32 条的项目地图缓存。
func NewProjectMapCache() *ProjectMapCache {
	return &ProjectMapCache{
		entries: make(map[projectMapCacheKey]projectMapCacheEntry),
		ttl:     projectMapCacheTTL, maxEntries: projectMapCacheMaxEntries, now: time.Now,
	}
}

// Get 返回有效缓存结果；缓存缺失、过期或目录指纹变化时实时扫描。
func (c *ProjectMapCache) Get(ctx context.Context, source ProjectMapSource, options ProjectMapOptions) (ProjectMapResult, error) {
	options, err := normalizeProjectMapOptions(options)
	if err != nil {
		return ProjectMapResult{}, err
	}
	if source.FS == nil {
		if source.Root == nil {
			return ProjectMapResult{}, fmt.Errorf("%w: 缺少工作区根", ErrProjectMapUnavailable)
		}
		source.FS = source.Root.FS()
	}
	if c == nil {
		return ScanProjectMap(ctx, source, options)
	}
	key := newProjectMapCacheKey(options)
	if result, ok := c.lookup(ctx, key); ok {
		valid, validationErr := projectMapCacheSignaturesValid(ctx, source, result.directorySignatures)
		if validationErr != nil {
			return ProjectMapResult{}, validationErr
		}
		if valid {
			result = cloneProjectMapResult(result)
			result.CacheState = ProjectMapCacheHit
			result.Truncated = result.scanTruncated
			result.BudgetTruncated = false
			result.Text = formatProjectMap(&result, options)
			return result, nil
		}
		c.delete(key)
	}
	result, err := ScanProjectMap(ctx, source, options)
	if err != nil {
		return ProjectMapResult{}, err
	}
	if result.cacheable {
		c.store(key, result)
	}
	return result, nil
}

// Refresh 绕过有效缓存实时扫描，并用新结果替换同一缓存键。
func (c *ProjectMapCache) Refresh(ctx context.Context, source ProjectMapSource, options ProjectMapOptions) (ProjectMapResult, error) {
	options, err := normalizeProjectMapOptions(options)
	if err != nil {
		return ProjectMapResult{}, err
	}
	if source.FS == nil {
		if source.Root == nil {
			return ProjectMapResult{}, fmt.Errorf("%w: 缺少工作区根", ErrProjectMapUnavailable)
		}
		source.FS = source.Root.FS()
	}
	if c == nil {
		return ScanProjectMap(ctx, source, options)
	}
	result, err := ScanProjectMap(ctx, source, options)
	if err != nil {
		return ProjectMapResult{}, err
	}
	if result.cacheable {
		c.store(newProjectMapCacheKey(options), result)
	}
	return result, nil
}

func newProjectMapCacheKey(options ProjectMapOptions) projectMapCacheKey {
	return projectMapCacheKey{
		workspaceIdentity: options.WorkspaceIdentity, path: options.Path, displayRoot: options.DisplayRoot,
		depth: options.Depth, includeFiles: options.IncludeFiles, followLinks: options.FollowLinks,
		indexVersion: projectMapIndexVersion, gitHead: options.GitHead, gitRef: projectMapGitRef(options),
	}
}

func (c *ProjectMapCache) lookup(ctx context.Context, key projectMapCacheKey) (ProjectMapResult, bool) {
	if err := ctx.Err(); err != nil {
		return ProjectMapResult{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return ProjectMapResult{}, false
	}
	if !c.now().Before(entry.expiresAt) {
		delete(c.entries, key)
		return ProjectMapResult{}, false
	}
	return cloneProjectMapResult(entry.result), true
}

func (c *ProjectMapCache) delete(key projectMapCacheKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, key)
}

func (c *ProjectMapCache) store(key projectMapCacheKey, result ProjectMapResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for existingKey, entry := range c.entries {
		if !now.Before(entry.expiresAt) {
			delete(c.entries, existingKey)
		}
	}
	if c.maxEntries <= 0 {
		return
	}
	if len(c.entries) >= c.maxEntries {
		var oldestKey projectMapCacheKey
		var oldest time.Time
		first := true
		for existingKey, entry := range c.entries {
			if first || entry.result.GeneratedAt.Before(oldest) {
				oldestKey = existingKey
				oldest = entry.result.GeneratedAt
				first = false
			}
		}
		delete(c.entries, oldestKey)
	}
	c.entries[key] = projectMapCacheEntry{result: cloneProjectMapResult(result), expiresAt: now.Add(c.ttl)}
}

func projectMapCacheSignaturesValid(ctx context.Context, source ProjectMapSource, signatures map[string]string) (bool, error) {
	if len(signatures) == 0 {
		return true, nil
	}
	validationCtx, cancel := context.WithTimeout(ctx, projectMapScanTimeout)
	defer cancel()
	dirs := make([]string, 0, len(signatures))
	for dir := range signatures {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	for _, dir := range dirs {
		if err := validationCtx.Err(); err != nil {
			return false, nil
		}
		entries, _, err := readProjectMapDirEntries(source.FS, dir, projectMapMaxDirEntries+1)
		if err != nil {
			return false, nil
		}
		if projectMapDirectoryFingerprint(source.Root, dir, entries) != signatures[dir] {
			return false, nil
		}
	}
	return true, nil
}

func projectMapGitRef(options ProjectMapOptions) string {
	if options.GitHead == "" && strings.TrimSpace(options.GitBranch) == "" && !options.GitDetached {
		return ""
	}
	if options.GitDetached || strings.TrimSpace(options.GitBranch) == "" {
		return "detached@" + options.GitHead
	}
	return strings.TrimSpace(options.GitBranch) + "@" + options.GitHead
}

func cloneProjectMapResult(result ProjectMapResult) ProjectMapResult {
	result.Degraded = append([]string(nil), result.Degraded...)
	result.Projects = append([]ProjectMapProject(nil), result.Projects...)
	result.Entrypoints = append([]string(nil), result.Entrypoints...)
	result.Nodes = append([]ProjectMapNode(nil), result.Nodes...)
	signatures := make(map[string]string, len(result.directorySignatures))
	for dir, signature := range result.directorySignatures {
		signatures[dir] = signature
	}
	result.directorySignatures = signatures
	return result
}
