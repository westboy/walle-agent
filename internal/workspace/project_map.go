package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	// DefaultProjectMapDepth 是 project_map 的默认递归深度。
	DefaultProjectMapDepth = 2
	// MaxProjectMapDepth 是 project_map 允许的最大递归深度。
	MaxProjectMapDepth = 4
	// DefaultProjectMapTokens 是 project_map 的默认输出预算。
	DefaultProjectMapTokens = 1200
	// MinProjectMapTokens 是 project_map 允许的最小输出预算。
	MinProjectMapTokens = 256
	// MaxProjectMapTokens 是 project_map 允许的最大输出预算。
	MaxProjectMapTokens = 4000

	projectMapIndexVersion  = 1
	projectMapScanTimeout   = 2 * time.Second
	projectMapMaxEntries    = 4000
	projectMapMaxDirEntries = 200
	projectMapMaxLinkDepth  = 4
)

var (
	// ErrProjectMapInvalid 表示 project_map 参数或目标目录无效。
	ErrProjectMapInvalid = errors.New("项目地图参数无效")
	// ErrProjectMapUnavailable 表示 project_map 根目录暂时无法安全读取。
	ErrProjectMapUnavailable = errors.New("项目地图暂不可用")
)

const (
	// ProjectMapCacheHit 表示结果来自有效进程内缓存。
	ProjectMapCacheHit = "hit"
	// ProjectMapCacheMiss 表示结果来自实时扫描。
	ProjectMapCacheMiss = "miss"
	// ProjectMapCacheBypassed 表示计划观察要求绕过缓存。
	ProjectMapCacheBypassed = "bypassed"
)

// ProjectMapSource 把项目地图限制在已经打开并验证的根内。
type ProjectMapSource struct {
	Root *os.Root
	FS   fs.FS
}

// ProjectMapOptions 描述一次有界的地图查询。
type ProjectMapOptions struct {
	Path              string
	DisplayRoot       string
	WorkspaceIdentity string
	GitBranch         string
	GitHead           string
	GitDetached       bool
	GitDegraded       bool
	GitDirtyCount     int
	GitDirtyKnown     bool
	GitDirtyTruncated bool
	GitSubmodule      bool
	Depth             int
	MaxTokens         int
	IncludeFiles      bool
	FollowLinks       bool
	CacheState        string
	Estimate          func(string) int
}

// ProjectMapResult 是只读地图的结构化结果；Text 是直接返回模型的稳定文本。
type ProjectMapResult struct {
	Text            string
	GeneratedAt     time.Time
	CacheState      string
	Truncated       bool
	BudgetTruncated bool
	Degraded        []string
	Projects        []ProjectMapProject
	Entrypoints     []string
	Nodes           []ProjectMapNode
	Entries         int
	DurationMS      int64

	directorySignatures map[string]string
	scanTruncated       bool
	cacheable           bool
}

// ProjectMapProject 描述地图中发现的项目标记，不读取清单正文。
type ProjectMapProject struct {
	Path           string `json:"path"`
	Kind           string `json:"kind"`
	PackageManager string `json:"package_manager,omitempty"`
}

// ProjectMapNode 描述一个可见目录、文件或链接节点。
type ProjectMapNode struct {
	Path  string
	Label string
	Kind  string
	Depth int
}

type projectMapScanner struct {
	ctx          context.Context
	source       ProjectMapSource
	options      ProjectMapOptions
	result       ProjectMapResult
	examined     int
	degradedDirs int
	limited      bool
	projects     map[string]ProjectMapProject
	entrypoints  map[string]int
}

type projectMapLink struct {
	label     string
	directory bool
	info      os.FileInfo
	indexed   bool
	cycle     bool
}

var (
	errProjectMapTimeout = errors.New("project map scan timeout")
	errProjectMapLimit   = errors.New("project map scan limit")
)

// ScanProjectMap 在已授权根内实时扫描目录元数据，不读取文件正文。
func ScanProjectMap(ctx context.Context, source ProjectMapSource, options ProjectMapOptions) (ProjectMapResult, error) {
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
	if err := ctx.Err(); err != nil {
		return ProjectMapResult{}, err
	}
	parentCtx := ctx
	scanCtx, cancel := context.WithTimeout(ctx, projectMapScanTimeout)
	defer cancel()

	started := time.Now()
	result := ProjectMapResult{
		GeneratedAt:         time.Now(),
		CacheState:          options.CacheState,
		directorySignatures: make(map[string]string),
		cacheable:           true,
	}
	rootInfo, err := fs.Stat(source.FS, options.Path)
	if err != nil {
		if parentCtx.Err() != nil {
			return ProjectMapResult{}, parentCtx.Err()
		}
		return ProjectMapResult{}, fmt.Errorf("%w: 根目录不可读", ErrProjectMapUnavailable)
	}
	if !rootInfo.IsDir() {
		return ProjectMapResult{}, fmt.Errorf("%w: path 必须是目录", ErrProjectMapInvalid)
	}

	scanner := projectMapScanner{
		ctx: scanCtx, source: source, options: options, result: result,
		projects: make(map[string]ProjectMapProject), entrypoints: make(map[string]int),
	}
	if err := scanner.walk(options.Path, "", 0, 0, []os.FileInfo{rootInfo}); err != nil &&
		!errors.Is(err, errProjectMapTimeout) && !errors.Is(err, errProjectMapLimit) {
		if parentCtx.Err() != nil {
			return ProjectMapResult{}, parentCtx.Err()
		}
		return ProjectMapResult{}, fmt.Errorf("%w: 目录扫描失败", ErrProjectMapUnavailable)
	}
	if parentCtx.Err() != nil {
		return ProjectMapResult{}, parentCtx.Err()
	}
	scanner.finish()
	scanner.result.Entries = scanner.examined
	scanner.result.DurationMS = time.Since(started).Milliseconds()
	scanner.result.scanTruncated = scanner.result.Truncated
	scanner.result.Text = formatProjectMap(&scanner.result, scanner.options)
	return scanner.result, nil
}

func normalizeProjectMapOptions(options ProjectMapOptions) (ProjectMapOptions, error) {
	value := strings.TrimSpace(options.Path)
	if value == "" {
		value = "."
	}
	if strings.ContainsRune(value, '\x00') {
		return ProjectMapOptions{}, fmt.Errorf("%w: path 包含空字符", ErrProjectMapInvalid)
	}
	value = strings.ReplaceAll(value, `\`, "/")
	if strings.HasPrefix(value, "/") || filepath.IsAbs(value) || filepath.VolumeName(value) != "" {
		return ProjectMapOptions{}, fmt.Errorf("%w: path 必须是授权根内相对路径", ErrProjectMapInvalid)
	}
	cleaned := path.Clean(value)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return ProjectMapOptions{}, fmt.Errorf("%w: path 超出授权根", ErrProjectMapInvalid)
	}
	options.Path = cleaned
	options.DisplayRoot = safeProjectMapDisplayRoot(options.DisplayRoot, cleaned)
	if options.Depth == 0 {
		options.Depth = DefaultProjectMapDepth
	}
	if options.Depth < 1 || options.Depth > MaxProjectMapDepth {
		return ProjectMapOptions{}, fmt.Errorf("%w: depth 必须为 1..4", ErrProjectMapInvalid)
	}
	if options.MaxTokens == 0 {
		options.MaxTokens = DefaultProjectMapTokens
	}
	if options.MaxTokens < MinProjectMapTokens || options.MaxTokens > MaxProjectMapTokens {
		return ProjectMapOptions{}, fmt.Errorf("%w: max_tokens 必须为 256..4000", ErrProjectMapInvalid)
	}
	if options.Estimate == nil {
		options.Estimate = func(text string) int { return len([]rune(text)) }
	}
	if options.CacheState == "" {
		options.CacheState = ProjectMapCacheMiss
	}
	return options, nil
}

func safeProjectMapDisplayRoot(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		value = fallback
	}
	value = strings.ReplaceAll(value, `\`, "/")
	if strings.HasPrefix(value, "additional://") {
		value = strings.TrimSuffix(value, "/")
		if value == "additional://" || strings.ContainsRune(value, '\x00') {
			return "."
		}
		return sanitizeProjectMapLabel(value)
	}
	if strings.HasPrefix(value, "/") || filepath.IsAbs(value) || filepath.VolumeName(value) != "" {
		return "."
	}
	value = path.Clean(value)
	if value == ".." || strings.HasPrefix(value, "../") {
		return "."
	}
	return sanitizeProjectMapLabel(value)
}

func (s *projectMapScanner) walk(dir, relative string, depth, linkDepth int, ancestors []os.FileInfo) error {
	if err := s.ctx.Err(); err != nil {
		return errProjectMapTimeout
	}
	entries, dirTruncated, err := readProjectMapDirEntries(s.source.FS, dir, projectMapMaxDirEntries+1)
	if err != nil {
		if dir == s.options.Path {
			return err
		}
		s.degradedDirs++
		return nil
	}
	signature := projectMapDirectoryFingerprint(s.source.Root, dir, entries)
	s.result.directorySignatures[dir] = signature
	if dirTruncated {
		s.result.Truncated = true
	}
	if len(entries) > projectMapMaxDirEntries {
		entries = entries[:projectMapMaxDirEntries]
	}
	sort.SliceStable(entries, func(i, j int) bool {
		iDir := entries[i].IsDir()
		jDir := entries[j].IsDir()
		if iDir != jDir {
			return iDir
		}
		return entries[i].Name() < entries[j].Name()
	})
	s.collectProjects(relative, entries)

	for _, entry := range entries {
		if err := s.ctx.Err(); err != nil {
			return errProjectMapTimeout
		}
		s.examined++
		if s.examined > projectMapMaxEntries {
			s.result.Truncated = true
			s.limited = true
			return errProjectMapLimit
		}
		name := entry.Name()
		full := path.Join(dir, name)
		relativeChild := path.Join(relative, name)
		if relative == "" {
			relativeChild = name
		}
		if entry.IsDir() && isIgnoredProjectMapDir(name) {
			continue
		}
		if !entry.IsDir() && isIgnoredProjectMapFile(name) {
			continue
		}

		if link, ok := s.classifyLink(full, entry, ancestors, linkDepth); ok {
			label := sanitizeProjectMapLabel(name) + " -> " + link.label
			kind := "link"
			if link.directory && link.indexed {
				kind = "dir"
				label += "/"
			}
			s.result.Nodes = append(s.result.Nodes, ProjectMapNode{
				Path: joinProjectMapDisplayPath(s.options.DisplayRoot, relativeChild), Label: label, Kind: kind, Depth: depth + 1,
			})
			if link.cycle {
				s.result.Truncated = true
			}
			if link.directory && link.indexed && depth < s.options.Depth {
				nextAncestors := append(append([]os.FileInfo(nil), ancestors...), link.info)
				if err := s.walk(full, relativeChild, depth+1, linkDepth+1, nextAncestors); err != nil {
					return err
				}
			}
			continue
		}

		if entry.IsDir() {
			s.result.Nodes = append(s.result.Nodes, ProjectMapNode{
				Path: joinProjectMapDisplayPath(s.options.DisplayRoot, relativeChild), Label: sanitizeProjectMapLabel(name) + "/", Kind: "dir", Depth: depth + 1,
			})
			if depth < 2 && isProjectMapKeyDir(name) {
				s.addEntrypoint(joinProjectMapDisplayPath(s.options.DisplayRoot, relativeChild), projectMapEntrypointRank(name, true))
			}
			if depth >= s.options.Depth {
				continue
			}
			info, infoErr := entry.Info()
			if infoErr != nil {
				s.degradedDirs++
				continue
			}
			nextAncestors := ancestors
			if info != nil {
				nextAncestors = append(append([]os.FileInfo(nil), ancestors...), info)
			}
			if err := s.walk(full, relativeChild, depth+1, linkDepth, nextAncestors); err != nil {
				return err
			}
			continue
		}

		info, infoErr := entry.Info()
		if infoErr != nil {
			s.degradedDirs++
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if s.options.IncludeFiles {
			s.result.Nodes = append(s.result.Nodes, ProjectMapNode{
				Path: joinProjectMapDisplayPath(s.options.DisplayRoot, relativeChild), Label: sanitizeProjectMapLabel(name), Kind: "file", Depth: depth + 1,
			})
			if isProjectMapKeyFile(name) {
				s.addEntrypoint(joinProjectMapDisplayPath(s.options.DisplayRoot, relativeChild), projectMapEntrypointRank(name, false))
			}
		}
	}
	return nil
}

func (s *projectMapScanner) classifyLink(full string, entry fs.DirEntry, ancestors []os.FileInfo, linkDepth int) (projectMapLink, bool) {
	if entry.Type()&os.ModeSymlink == 0 && entry.Type()&os.ModeIrregular == 0 {
		return projectMapLink{}, false
	}
	if s.source.Root == nil {
		return projectMapLink{label: "unavailable target (not indexed)"}, true
	}
	target, err := s.source.Root.Readlink(full)
	if err != nil {
		return projectMapLink{label: "unavailable target (not indexed)"}, true
	}
	if filepath.IsAbs(target) || filepath.VolumeName(target) != "" {
		return projectMapLink{label: "external target (not indexed)"}, true
	}
	resolved := path.Clean(path.Join(path.Dir(full), filepath.ToSlash(target)))
	if resolved == ".." || strings.HasPrefix(resolved, "../") {
		return projectMapLink{label: "external target (not indexed)"}, true
	}
	if projectMapPathIgnored(resolved) {
		return projectMapLink{label: "ignored target (not indexed)"}, true
	}
	child, err := s.source.Root.OpenRoot(full)
	if err != nil {
		if _, statErr := s.source.Root.Stat(full); statErr != nil {
			return projectMapLink{label: "unavailable target (not indexed)"}, true
		}
		return projectMapLink{label: "unavailable target (not indexed)"}, true
	}
	defer child.Close()
	info, err := child.Stat(".")
	if err != nil {
		return projectMapLink{label: "unavailable target (not indexed)"}, true
	}
	if !info.IsDir() {
		return projectMapLink{label: "file target (not indexed)"}, true
	}
	for _, ancestor := range ancestors {
		if ancestor != nil && os.SameFile(ancestor, info) {
			return projectMapLink{label: "cycle target (not indexed)", directory: true, info: info, cycle: true}, true
		}
	}
	if linkDepth >= projectMapMaxLinkDepth {
		s.result.Truncated = true
		return projectMapLink{label: "link depth limit (not indexed)", directory: true, info: info}, true
	}
	if !s.options.FollowLinks {
		return projectMapLink{label: "internal target (not indexed)", directory: true, info: info}, true
	}
	return projectMapLink{label: "internal target (indexed)", directory: true, info: info, indexed: true}, true
}

func (s *projectMapScanner) collectProjects(relative string, entries []fs.DirEntry) {
	kinds := make(map[string]string)
	packageManager := ""
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if isIgnoredProjectMapFile(name) {
			continue
		}
		if kind, ok := projectMapMarkerKinds[strings.ToLower(name)]; ok {
			kinds[kind] = name
		}
		if pm := packageManagerForLockfile(name); pm != "" && packageManager == "" {
			packageManager = pm
		}
	}
	display := joinProjectMapDisplayPath(s.options.DisplayRoot, relative)
	for kind := range kinds {
		key := display + "\x00" + kind
		s.projects[key] = ProjectMapProject{Path: display, Kind: kind, PackageManager: packageManager}
	}
}

func (s *projectMapScanner) addEntrypoint(value string, rank int) {
	if previous, exists := s.entrypoints[value]; !exists || rank < previous {
		s.entrypoints[value] = rank
	}
}

func (s *projectMapScanner) finish() {
	for _, project := range s.projects {
		s.result.Projects = append(s.result.Projects, project)
	}
	sort.Slice(s.result.Projects, func(i, j int) bool {
		if s.result.Projects[i].Path == s.result.Projects[j].Path {
			return s.result.Projects[i].Kind < s.result.Projects[j].Kind
		}
		return s.result.Projects[i].Path < s.result.Projects[j].Path
	})
	for value := range s.entrypoints {
		s.result.Entrypoints = append(s.result.Entrypoints, value)
	}
	sort.SliceStable(s.result.Entrypoints, func(i, j int) bool {
		iRank := s.entrypoints[s.result.Entrypoints[i]]
		jRank := s.entrypoints[s.result.Entrypoints[j]]
		if iRank != jRank {
			return iRank < jRank
		}
		return s.result.Entrypoints[i] < s.result.Entrypoints[j]
	})
	if len(s.result.Entrypoints) > 24 {
		s.result.Entrypoints = s.result.Entrypoints[:24]
	}
	if s.degradedDirs > 0 {
		s.result.Degraded = append(s.result.Degraded, fmt.Sprintf("%d 个目录无法读取，已跳过", s.degradedDirs))
		s.result.cacheable = false
	}
	if s.limited {
		s.result.Degraded = append(s.result.Degraded, "扫描达到条目上限，已返回部分地图")
		s.result.cacheable = false
	}
	if s.options.GitDegraded {
		s.result.Degraded = append(s.result.Degraded, "Git 信息暂不可用，已省略 Git 段")
	}
	if errors.Is(s.ctx.Err(), context.DeadlineExceeded) {
		s.result.Truncated = true
		s.result.Degraded = append(s.result.Degraded, "扫描超时，已返回部分地图")
		s.result.cacheable = false
	}
}

func readProjectMapDirEntries(fsys fs.FS, dir string, limit int) ([]fs.DirEntry, bool, error) {
	if reader, ok := fsys.(interface {
		ReadDirLimit(string, int) ([]fs.DirEntry, error)
	}); ok {
		entries, err := reader.ReadDirLimit(dir, limit)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		return entries, len(entries) >= limit, nil
	}
	file, err := fsys.Open(dir)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	if reader, ok := file.(fs.ReadDirFile); ok {
		entries, readErr := reader.ReadDir(limit)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, false, readErr
		}
		return entries, len(entries) >= limit, nil
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, false, err
	}
	if len(entries) > limit {
		entries = entries[:limit]
	}
	return entries, len(entries) >= limit, nil
}

func projectMapDirectoryFingerprint(root *os.Root, dir string, entries []fs.DirEntry) string {
	hash := sha256.New()
	for _, entry := range entries {
		_, _ = fmt.Fprintf(hash, "%s\x00%d\x00", entry.Name(), entry.Type())
		if root != nil && entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			target, err := root.Readlink(path.Join(dir, entry.Name()))
			if err == nil {
				_, _ = fmt.Fprintf(hash, "%s\x00", target)
			} else {
				_, _ = hash.Write([]byte("unavailable\x00"))
			}
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func formatProjectMap(result *ProjectMapResult, options ProjectMapOptions) string {
	estimate := options.Estimate
	truncated := result.scanTruncated
	metadata := []string{
		"# 项目地图",
		"root: " + options.DisplayRoot,
		"freshness: " + result.GeneratedAt.Format(time.RFC3339),
		"cache: " + result.CacheState,
		fmt.Sprintf("truncated: %t", truncated),
	}
	if options.GitHead != "" {
		ref := strings.TrimSpace(options.GitBranch)
		if options.GitDetached || ref == "" {
			ref = "detached"
		}
		metadata = append(metadata, "git: "+ref+"@"+shortGitHead(options.GitHead))
	}
	for _, degraded := range result.Degraded {
		metadata = append(metadata, "degraded: "+degraded)
	}
	metadata = append(metadata, "ignored: .git/.walle、依赖、构建产物、秘密与二进制文件")

	var lines []string
	lines = append(lines, metadata...)
	if len(result.Projects) > 0 {
		lines = append(lines, "projects:")
		for _, project := range result.Projects {
			line := "- " + project.Path + ": " + project.Kind
			if project.PackageManager != "" {
				line += " (" + project.PackageManager + ")"
			}
			lines = append(lines, line)
		}
	}
	if len(result.Entrypoints) > 0 {
		lines = append(lines, "key entrypoints:")
		for _, entrypoint := range result.Entrypoints {
			lines = append(lines, "- "+entrypoint)
		}
	}
	lines = append(lines, "directory map:")
	for _, node := range result.Nodes {
		lines = append(lines, strings.Repeat("  ", node.Depth)+node.Label)
	}
	full := strings.Join(lines, "\n")
	if estimate(full) <= options.MaxTokens {
		return full
	}

	result.Truncated = true
	result.BudgetTruncated = true
	mandatory := []string{
		"# 项目地图",
		"root: " + options.DisplayRoot,
		"freshness: " + result.GeneratedAt.Format(time.RFC3339),
		"cache: " + result.CacheState,
		"truncated: true",
		"...（已按 token 预算裁剪）",
	}
	current := strings.Join(mandatory, "\n")
	add := func(line string) bool {
		candidate := current + "\n" + line
		if estimate(candidate) > options.MaxTokens {
			return false
		}
		current = candidate
		return true
	}
	if options.GitHead != "" {
		ref := strings.TrimSpace(options.GitBranch)
		if options.GitDetached || ref == "" {
			ref = "detached"
		}
		_ = add("git: " + ref + "@" + shortGitHead(options.GitHead))
	}
	for _, degraded := range result.Degraded {
		_ = add("degraded: " + degraded)
	}
	_ = add("ignored: .git/.walle、依赖、构建产物、秘密与二进制文件")
	for _, project := range result.Projects {
		line := "project: " + project.Path + ": " + project.Kind
		if project.PackageManager != "" {
			line += " (" + project.PackageManager + ")"
		}
		if !add(line) {
			continue
		}
	}
	for _, entrypoint := range result.Entrypoints {
		if !add("entrypoint: " + entrypoint) {
			continue
		}
	}
	for _, node := range result.Nodes {
		if !add(strings.Repeat("  ", node.Depth) + node.Label) {
			break
		}
	}
	return current
}

func joinProjectMapDisplayPath(root, relative string) string {
	relative = path.Clean(relative)
	if relative == "." {
		return root
	}
	if strings.HasPrefix(root, "additional://") {
		return strings.TrimSuffix(root, "/") + "/" + relative
	}
	return path.Join(root, relative)
}

func sanitizeProjectMapLabel(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, value)
	runes := []rune(value)
	if len(runes) > 160 {
		value = string(runes[:157]) + "..."
	}
	return value
}

func projectMapPathIgnored(value string) bool {
	for _, part := range strings.Split(path.Clean(value), "/") {
		if part == "." || part == "" {
			continue
		}
		if isIgnoredProjectMapDir(part) {
			return true
		}
	}
	return false
}

func isIgnoredProjectMapDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".walle", ".cache", ".idea", ".vscode", "node_modules", "vendor", "dist", "bin", "build", "target", "coverage", "__pycache__", "venv", ".venv", "pods", "deriveddata":
		return true
	}
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, ".") && lower != ".rule" && lower != ".github"
}

func isIgnoredProjectMapFile(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, ".env") {
		return true
	}
	switch lower {
	case ".npmrc", ".pypirc", ".netrc", ".git-credentials", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "credentials", "credentials.json":
		return true
	}
	for _, suffix := range []string{
		".pem", ".key", ".p12", ".pfx", ".jks", ".keystore",
		".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico", ".pdf",
		".zip", ".gz", ".tgz", ".7z", ".rar", ".jar", ".war", ".class",
		".exe", ".dll", ".so", ".dylib", ".a", ".o", ".wasm",
		".db", ".sqlite", ".sqlite3", ".pptx", ".docx", ".xlsx",
		".ttf", ".otf", ".woff", ".woff2", ".mp3", ".mp4", ".mov",
	} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

func isProjectMapKeyDir(name string) bool {
	switch strings.ToLower(name) {
	case ".rule", "docs", "frontend", "src", "app", "pages", "internal", "server", "api", "tests", "test", "scripts", "assets", "cmd":
		return true
	default:
		return false
	}
}

func isProjectMapKeyFile(name string) bool {
	switch strings.ToLower(name) {
	case "agents.md", "claude.md", "contributing.md", "readme.md", "readme.rst", "readme.txt",
		"go.mod", "go.work", "package.json", "cargo.toml", "pyproject.toml", "requirements.txt",
		"pom.xml", "build.gradle", "build.gradle.kts", "makefile", "taskfile.yml",
		"main.go", "main.ts", "main.js", "main.py", "manage.py", "app.vue", "index.ts", "index.js", "index.html":
		return true
	default:
		return false
	}
}

func projectMapEntrypointRank(name string, directory bool) int {
	lower := strings.ToLower(name)
	if !directory {
		switch lower {
		case "agents.md", "readme.md", "go.mod", "package.json", "cargo.toml", "pyproject.toml":
			return 0
		case "main.go", "main.ts", "main.js", "main.py", "manage.py", "app.vue":
			return 1
		default:
			return 2
		}
	}
	switch lower {
	case ".rule", "docs", "internal", "frontend", "src":
		return 0
	default:
		return 1
	}
}

var projectMapMarkerKinds = map[string]string{
	"go.mod": "go", "go.work": "go",
	"package.json":   "node",
	"cargo.toml":     "rust",
	"pyproject.toml": "python", "requirements.txt": "python", "pipfile": "python",
	"pom.xml": "maven", "build.gradle": "gradle", "build.gradle.kts": "gradle",
	"makefile": "make", "taskfile.yml": "task",
	"dockerfile": "docker", "compose.yaml": "docker-compose", "compose.yml": "docker-compose", "docker-compose.yml": "docker-compose",
	"gemfile": "ruby", "composer.json": "php",
}
