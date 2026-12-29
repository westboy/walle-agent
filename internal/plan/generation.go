package plan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// 每次生成只保存有限的目录元数据。实际内容只对相关路径和工具已读文件取指纹。
const maxGenerationEntries = 100_000

var errGenerationScanLimit = errors.New("planning workspace metadata scan limit")

// ReadFile 记录规划实际读到的文件状态及当时可见的 Git 状态。
type ReadFile struct {
	Path      string    `json:"path"`
	State     FileState `json:"state"`
	GitStatus string    `json:"gitStatus,omitempty"`
	GitIndex  string    `json:"gitIndex,omitempty"`
}

// DirectoryRead 记录工具查询的目录条目，不保存目录文件内容。
type DirectoryRead struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// GenerationBaseline 保存一次规划的初始元数据和实际读到的内容。
type GenerationBaseline struct {
	workspace  string
	canonical  string
	git        *GitBaseline
	gitFiles   generationGitFiles
	initial    map[string]fs.FileInfo
	unscanned  map[string]bool
	covered    map[string]bool
	entryLimit int

	mu          sync.Mutex
	files       map[string]ReadFile
	directories map[string]DirectoryRead
	readErr     error
}

// NewGenerationBaseline 在规划模型开始前记录可复核的工作区与仓库状态。
func NewGenerationBaseline(ctx context.Context, workspacePath string) (*GenerationBaseline, error) {
	return newGenerationBaseline(ctx, workspacePath, maxGenerationEntries)
}

func newGenerationBaseline(ctx context.Context, workspacePath string, entryLimit int) (*GenerationBaseline, error) {
	if entryLimit <= 0 {
		return nil, fmt.Errorf("planning workspace metadata entry limit must be positive")
	}
	root, err := openBaselineWorkspace(workspacePath)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	git, prefix, err := captureGitContext(ctx, root.Name())
	if err != nil {
		return nil, err
	}
	gitFiles, err := captureGenerationGitFiles(ctx, git, prefix)
	if err != nil {
		return nil, err
	}
	g := &GenerationBaseline{
		workspace: workspacePath, canonical: root.Name(), git: git, gitFiles: gitFiles,
		initial: make(map[string]fs.FileInfo), unscanned: make(map[string]bool), covered: make(map[string]bool),
		entryLimit: entryLimit, files: make(map[string]ReadFile), directories: make(map[string]DirectoryRead),
	}
	fsys := root.FS()
	info, err := fs.Stat(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("读取规划工作目录: %w", err)
	}
	g.initial["."] = info
	if err := g.scanInitialDir(ctx, fsys, "."); err != nil && !errors.Is(err, errGenerationScanLimit) {
		return nil, fmt.Errorf("扫描规划初始目录: %w", err)
	}
	return g, nil
}

func (g *GenerationBaseline) scanInitialDir(ctx context.Context, fsys fs.FS, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		if dir == "." {
			return err
		}
		g.unscanned[observationKey(dir)] = true
		return nil
	}
	var subdirs []string
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		p := path.Join(dir, entry.Name())
		key := observationKey(p)
		if entry.IsDir() && skipGenerationDir(entry.Name()) {
			g.unscanned[key] = true
			continue
		}
		if len(g.initial) >= g.entryLimit {
			return errGenerationScanLimit
		}
		info, err := entry.Info()
		if err != nil {
			g.unscanned[key] = true
			continue
		}
		g.initial[key] = info
		if entry.IsDir() {
			subdirs = append(subdirs, p)
		}
	}
	// 先保存本层所有条目，再遍历子目录，保留已完整扫描目录中的不存在信息。
	g.covered[observationKey(dir)] = true
	for _, dir := range subdirs {
		if err := g.scanInitialDir(ctx, fsys, dir); err != nil {
			return err
		}
	}
	return nil
}

// skipGenerationDir 与项目地图、目录列举保持同一忽略边界，避免依赖和构建产物耗尽计划基线预算。
func skipGenerationDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".walle", ".cache", ".idea", ".vscode", "node_modules", "vendor", "dist", "bin", "build", "target", "coverage", "__pycache__", "venv", ".venv", "pods", "deriveddata":
		return true
	}
	lower := strings.ToLower(name)
	return strings.HasPrefix(lower, ".") && lower != ".rule" && lower != ".github"
}

// ObserveFile 按实际交给模型的原始文件内容取指纹。
func (g *GenerationBaseline) ObserveFile(relative string, data []byte) error {
	digest := sha256.Sum256(data)
	state := FileState{Exists: true, Type: "file", SHA256: hex.EncodeToString(digest[:]), Size: int64(len(data))}
	return g.observeFile(relative, state)
}

// ObserveMissingFile 记录读取时不存在的路径。
func (g *GenerationBaseline) ObserveMissingFile(relative string) error {
	return g.observeFile(relative, FileState{Type: "missing"})
}

func (g *GenerationBaseline) observeFile(relative string, state FileState) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	p, err := normalizePath(filepath.ToSlash(relative))
	if err != nil {
		return g.recordReadError(err)
	}
	key := observationKey(p)
	if previous, exists := g.files[key]; exists && previous.State != state {
		return g.recordReadError(fmt.Errorf("规划过程中重新读取的文件 %s 已变化", p))
	}
	g.files[key] = ReadFile{Path: p, State: state, GitStatus: g.gitFiles.status[key], GitIndex: g.gitFiles.index[key]}
	return nil
}

// ObserveDirectory 记录工具实际使用的目录条目。
func (g *GenerationBaseline) ObserveDirectory(relative string, entries []fs.DirEntry) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := filepath.ToSlash(relative)
	if p != "." {
		var err error
		p, err = normalizePath(p)
		if err != nil {
			return g.recordReadError(err)
		}
	}
	key := observationKey(p)
	entry := DirectoryRead{Path: p, SHA256: directoryFingerprint(entries)}
	if previous, exists := g.directories[key]; exists && previous.SHA256 != entry.SHA256 {
		return g.recordReadError(fmt.Errorf("规划过程中重新读取的目录 %s 已变化", p))
	}
	g.directories[key] = entry
	return nil
}

func (g *GenerationBaseline) recordReadError(err error) error {
	if g.readErr == nil {
		g.readErr = err
	}
	return err
}

// Capture 拒绝规划过程中已变化的相关路径，同时保存后续确认需复核的证据。
func (g *GenerationBaseline) Capture(ctx context.Context, structured *StructuredPlan) (*Baseline, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.readErr != nil {
		return nil, g.readErr
	}
	baseline, err := Capture(ctx, g.workspace, structured)
	if err != nil {
		return nil, err
	}
	root, err := openBaselineWorkspace(g.workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	git, prefix, err := captureGitContext(ctx, root.Name())
	if err != nil {
		return nil, err
	}
	if !sameGitContext(git, g.git) || !sameGitContext(git, baseline.Git) {
		return nil, fmt.Errorf("规划期间 Git 仓库、分支或 HEAD 已变化")
	}
	if !sameFilePath(root.Name(), g.canonical) || !sameFilePath(root.Name(), baseline.WorkspacePath) {
		return nil, fmt.Errorf("规划期间有效工作目录已变化")
	}
	rootInfo, err := fs.Stat(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("复核规划工作目录: %w", err)
	}
	if !os.SameFile(g.initial["."], rootInfo) {
		return nil, fmt.Errorf("规划期间有效工作目录已变化")
	}
	gitFiles, err := captureGenerationGitFiles(ctx, git, prefix)
	if err != nil {
		return nil, err
	}

	relevant := make(map[string]string)
	for _, p := range structured.RelevantPaths() {
		relevant[observationKey(p)] = p
	}
	for key, file := range g.files {
		relevant[key] = file.Path
		baseline.ReadFiles = append(baseline.ReadFiles, file)
	}
	for key, dir := range g.directories {
		relevant[key] = dir.Path
		baseline.Directories = append(baseline.Directories, dir)
	}
	for key, p := range relevant {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := g.verifyInitialEntry(root, key, p); err != nil {
			return nil, err
		}
		if g.gitFiles.status[key] != gitFiles.status[key] || g.gitFiles.index[key] != gitFiles.index[key] {
			return nil, fmt.Errorf("规划期间相关路径 %s 的 Git 状态已变化", p)
		}
	}
	sort.Slice(baseline.ReadFiles, func(i, j int) bool { return baseline.ReadFiles[i].Path < baseline.ReadFiles[j].Path })
	sort.Slice(baseline.Directories, func(i, j int) bool { return baseline.Directories[i].Path < baseline.Directories[j].Path })
	changes, err := verifyReads(ctx, root, gitFiles, baseline.ReadFiles, baseline.Directories)
	if err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		return nil, fmt.Errorf("规划期间已读取的路径 %s 发生变化", changes[0].Path)
	}
	baseline.Version = 2
	return baseline, nil
}

func (g *GenerationBaseline) verifyInitialEntry(root *os.Root, key, relative string) error {
	initial := g.initial[key]
	for parent := key; ; parent = path.Dir(parent) {
		if g.unscanned[parent] {
			return fmt.Errorf("无法复核规划前路径 %s 的状态", relative)
		}
		if parent == "." {
			break
		}
	}
	if initial == nil {
		for parent := path.Dir(key); ; parent = path.Dir(parent) {
			if g.initial[parent] != nil {
				if !g.covered[parent] {
					return fmt.Errorf("规划初始目录未完整扫描，无法复核路径 %s", relative)
				}
				break
			}
			if parent == "." {
				return fmt.Errorf("无法复核规划前路径 %s 的状态", relative)
			}
		}
	}
	current, err := lstatRelative(root, relative)
	if os.IsNotExist(err) && initial == nil {
		return nil
	}
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("复核规划相关路径 %s: %w", relative, err)
	}
	if current == nil || initial == nil || !os.SameFile(initial, current) ||
		!initial.ModTime().Equal(current.ModTime()) || initial.Mode() != current.Mode() ||
		(!initial.IsDir() && initial.Size() != current.Size()) {
		return fmt.Errorf("规划期间相关路径 %s 已变化", relative)
	}
	return nil
}

func verifyWorkspaceReads(ctx context.Context, workspacePath string, files []ReadFile, directories []DirectoryRead) ([]Change, error) {
	if len(files) == 0 && len(directories) == 0 {
		return nil, nil
	}
	root, err := openBaselineWorkspace(workspacePath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	git, prefix, err := captureGitContext(ctx, root.Name())
	if err != nil {
		return nil, err
	}
	gitFiles, err := captureGenerationGitFiles(ctx, git, prefix)
	if err != nil {
		return nil, err
	}
	return verifyReads(ctx, root, gitFiles, files, directories)
}

func verifyReads(ctx context.Context, root *os.Root, gitFiles generationGitFiles, files []ReadFile, directories []DirectoryRead) ([]Change, error) {
	var changes []Change
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		state, err := captureWorktree(root, file.Path)
		if err != nil {
			return nil, fmt.Errorf("复核已读取文件 %s: %w", file.Path, err)
		}
		key := observationKey(file.Path)
		if *state != file.State || gitFiles.status[key] != file.GitStatus || gitFiles.index[key] != file.GitIndex {
			changes = append(changes, Change{Kind: "observed_file", Path: file.Path, Detail: "规划已读取的文件状态改变"})
		}
	}
	for _, dir := range directories {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := lstatRelative(root, dir.Path); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("复核已读取目录 %s: %w", dir.Path, err)
		}
		entries, err := fs.ReadDir(root.FS(), dir.Path)
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("复核已读取目录 %s: %w", dir.Path, err)
		}
		if err != nil || directoryFingerprint(entries) != dir.SHA256 {
			changes = append(changes, Change{Kind: "observed_directory", Path: dir.Path, Detail: "规划已读取的目录清单改变"})
		}
	}
	return changes, nil
}

func directoryFingerprint(entries []fs.DirEntry) string {
	records := make([]string, 0, len(entries))
	for _, entry := range entries {
		records = append(records, entry.Name()+"\x00"+entry.Type().String())
	}
	sort.Strings(records)
	digest := sha256.Sum256([]byte(strings.Join(records, "\x00")))
	return hex.EncodeToString(digest[:])
}

type generationGitFiles struct {
	status map[string]string
	index  map[string]string
}

func captureGenerationGitFiles(ctx context.Context, git *GitBaseline, prefix string) (generationGitFiles, error) {
	if git == nil {
		return generationGitFiles{}, nil
	}
	scope := prefix
	if scope == "" {
		scope = "."
	}
	status, err := gitRawOutput(ctx, git.Root, "--literal-pathspecs", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--", scope)
	if err != nil {
		return generationGitFiles{}, err
	}
	stages, err := gitRawOutput(ctx, git.Root, "--literal-pathspecs", "ls-files", "--stage", "-z", "--", scope)
	if err != nil {
		return generationGitFiles{}, err
	}
	result := generationGitFiles{status: make(map[string]string), index: make(map[string]string)}
	for _, record := range strings.Split(string(status), "\x00") {
		if len(record) >= 4 {
			key := observationKey(workspaceGitPath(record[3:], prefix))
			result.status[key] = record[:2]
		}
	}
	for _, record := range strings.Split(string(stages), "\x00") {
		stage, name, ok := strings.Cut(record, "\t")
		if ok {
			key := observationKey(workspaceGitPath(name, prefix))
			result.index[key] += stage + "\x00"
		}
	}
	return result, nil
}

func observationKey(value string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(value)
	}
	return value
}

func sameFilePath(a, b string) bool {
	return observationKey(filepath.Clean(a)) == observationKey(filepath.Clean(b))
}
