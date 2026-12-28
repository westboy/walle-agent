package services

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"walle-agent/internal/gitdiff"
	"walle-agent/internal/lifecycle"
	"walle-agent/internal/storage"
	"walle-agent/internal/tools"
	workspacepkg "walle-agent/internal/workspace"
)

const (
	maxDirectoryEntries  = 1000
	maxFileSearchResults = 50
	maxFileSearchVisited = 20000
	fileStopResultLimit  = "result_limit"
	fileStopVisitLimit   = "visit_limit"
	defaultFileReadLimit = 500
	maxFileReadLimit     = 2000
	binaryProbeSize      = 8 * 1024
)

var errBinaryFile = errors.New("二进制文件不支持文本预览")

// WorkspaceCodeEditorDTO 描述一个本机可用的代码编辑器。
// Icon 是从已安装应用提取的 data URL；仅推荐项携带 Language，表示推荐依据的语言展示名。
type WorkspaceCodeEditorDTO struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Icon     string `json:"icon,omitempty"`
	Language string `json:"language,omitempty"`
}

// WorkspaceExternalAppsDTO 描述系统当前注册的默认文本编辑器、终端、推荐代码编辑器与可供菜单选择的编辑器列表。
type WorkspaceExternalAppsDTO struct {
	Editor      string                   `json:"editor"`
	Terminal    string                   `json:"terminal"`
	CodeEditor  *WorkspaceCodeEditorDTO  `json:"codeEditor,omitempty"`
	CodeEditors []WorkspaceCodeEditorDTO `json:"codeEditors,omitempty"`
}

// FileEntryDTO 描述工作区内可见的文件或目录条目。
type FileEntryDTO struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	IsDir      bool   `json:"isDir"`
	IsSymlink  bool   `json:"isSymlink"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt"`
}

// FileListResultDTO 返回目录条目以及是否因上限而停止。
type FileListResultDTO struct {
	Entries    []FileEntryDTO `json:"entries"`
	Truncated  bool           `json:"truncated"`
	StopReason string         `json:"stopReason,omitempty"`
}

// FileSearchResultDTO 返回文件搜索结果以及明确的停止原因。
type FileSearchResultDTO struct {
	Entries    []FileEntryDTO `json:"entries"`
	Truncated  bool           `json:"truncated"`
	StopReason string         `json:"stopReason,omitempty"`
}

// FileContentDTO 返回文本文件的一段内容与分页状态。
type FileContentDTO struct {
	Path      string `json:"path"`
	RootID    string `json:"rootId,omitempty"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	TotalSize int64  `json:"totalSize"`
}

// GitChangeDTO 描述当前 Git 工作区中的一处变更。
type GitChangeDTO struct {
	Category string `json:"category"`
	Path     string `json:"path"`
	OldPath  string `json:"oldPath,omitempty"`
	Status   string `json:"status"`
	Added    *int   `json:"added,omitempty"`
	Removed  *int   `json:"removed,omitempty"`
}

// GitChangesDTO 返回会话根内的当前 Git 变更列表。
type GitChangesDTO struct {
	Available bool           `json:"available"`
	Root      string         `json:"root,omitempty"`
	Version   string         `json:"version,omitempty"`
	Changes   []GitChangeDTO `json:"changes"`
	Message   string         `json:"message,omitempty"`
}

// GitContextDTO 返回输入区展示所需的最小 Git 分支信息。
type GitContextDTO struct {
	Available bool   `json:"available"`
	Root      string `json:"root,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Head      string `json:"head,omitempty"`
	Detached  bool   `json:"detached"`
	Message   string `json:"message,omitempty"`
}

// GitDiffDTO 返回当前 Git 逐文件差异的一页。
type GitDiffDTO struct {
	Category   string `json:"category"`
	Path       string `json:"path"`
	OldPath    string `json:"oldPath,omitempty"`
	Content    string `json:"content"`
	Offset     int    `json:"offset"`
	Limit      int    `json:"limit"`
	NextOffset int    `json:"nextOffset"`
	Truncated  bool   `json:"truncated"`
	Version    string `json:"version"`
	Binary     bool   `json:"binary"`
	Message    string `json:"message,omitempty"`
}

// FileService 提供限定在会话有效工作区内的目录浏览、文本与图片预览及 Git 状态与差异能力。
type FileService struct {
	workspace          string
	resolver           *workspacepkg.Resolver
	lifecycle          *lifecycle.Manager
	openTarget         func(workspace, target string) error
	openCodeEditor     func(workspace, editorID string) error
	externalApps       func() workspaceExternalApps
	projectKinds       func(workspace string) []string
	codeEditorIcon     func(workspaceCodeEditor) string
	openFileDefaultApp func(workspace, absPath string) error
	revealFile         func(workspace, absPath string) error
	holdFileHandle     func(absPath string) (*os.File, error)
}

// NewFileService 创建文件浏览服务。传入 Resolver 时按会话解析根；未传入时仅用于兼容旧测试与固定根调用方。
func NewFileService(workspace string, resolvers ...*workspacepkg.Resolver) *FileService {
	var resolver *workspacepkg.Resolver
	if len(resolvers) > 0 {
		resolver = resolvers[0]
	}
	return NewFileServiceWithLifecycle(workspace, resolver, nil)
}

// NewFileServiceWithLifecycle 创建带停机门控的文件浏览服务。
func NewFileServiceWithLifecycle(workspace string, resolver *workspacepkg.Resolver, manager *lifecycle.Manager) *FileService {
	return &FileService{workspace: workspace, resolver: resolver, lifecycle: manager, openTarget: openWorkspaceTarget, externalApps: detectWorkspaceExternalApps}
}

// ListDirectory 列出主工作区目录内容，空路径表示根目录。
func (s *FileService) ListDirectory(conversationID, path string) (FileListResultDTO, error) {
	return s.ListDirectoryAtRoot(conversationID, string(workspacepkg.RootPrimary), path)
}

// ListDirectoryAtRoot 列出指定主根或只读附加根目录内容。
func (s *FileService) ListDirectoryAtRoot(conversationID, rootID, path string) (FileListResultDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return FileListResultDTO{}, err
	}
	defer op.Done()
	return s.listDirectoryAtRoot(op.Context, conversationID, rootID, path)
}

func (s *FileService) listDirectoryAtRoot(ctx context.Context, conversationID, rootID, path string) (FileListResultDTO, error) {
	root, relPath, _, err := s.openPathAtRoot(ctx, conversationID, rootID, path)
	if err != nil {
		return FileListResultDTO{}, err
	}
	defer root.Close()

	entries, err := fs.ReadDir(root.FS(), relPath)
	if err != nil {
		return FileListResultDTO{}, fmt.Errorf("读取目录 %q: %w", path, err)
	}
	sort.Slice(entries, func(i, j int) bool {
		leftDir, rightDir := fileEntryIsDir(entries[i]), fileEntryIsDir(entries[j])
		if leftDir != rightDir {
			return leftDir
		}
		leftName, rightName := strings.ToLower(entries[i].Name()), strings.ToLower(entries[j].Name())
		if leftName != rightName {
			return leftName < rightName
		}
		return entries[i].Name() < entries[j].Name()
	})
	truncated := len(entries) > maxDirectoryEntries
	if truncated {
		entries = entries[:maxDirectoryEntries]
	}

	result := make([]FileEntryDTO, 0, len(entries))
	for _, entry := range entries {
		entryInfo, err := entry.Info()
		if err != nil {
			return FileListResultDTO{}, fmt.Errorf("读取条目 %q 的元数据: %w", entry.Name(), err)
		}
		entryPath := filepath.ToSlash(filepath.Join(relPath, entry.Name()))
		result = append(result, FileEntryDTO{
			Name:       entry.Name(),
			Path:       entryPath,
			IsDir:      fileEntryIsDir(entry),
			IsSymlink:  entry.Type()&os.ModeSymlink != 0,
			Size:       entryInfo.Size(),
			ModifiedAt: entryInfo.ModTime().UTC().Format(time.RFC3339),
		})
	}
	dto := FileListResultDTO{Entries: result, Truncated: truncated}
	if truncated {
		dto.StopReason = fileStopResultLimit
	}
	return dto, nil
}

// SearchFiles 在主工作区内按文件名和相对路径搜索文件，跳过依赖、构建和版本控制目录。
func (s *FileService) SearchFiles(conversationID, query string) (FileSearchResultDTO, error) {
	return s.SearchFilesAtRoot(conversationID, string(workspacepkg.RootPrimary), query)
}

// SearchFilesAtRoot 在指定主根或只读附加根内按文件名和相对路径搜索。
func (s *FileService) SearchFilesAtRoot(conversationID, rootID, query string) (FileSearchResultDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return FileSearchResultDTO{}, err
	}
	defer op.Done()
	return s.searchFilesAtRoot(op.Context, conversationID, rootID, query)
}

func (s *FileService) searchFilesAtRoot(ctx context.Context, conversationID, rootID, query string) (FileSearchResultDTO, error) {
	root, _, _, err := s.openPathAtRoot(ctx, conversationID, rootID, ".")
	if err != nil {
		return FileSearchResultDTO{}, err
	}
	defer root.Close()

	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return FileSearchResultDTO{Entries: []FileEntryDTO{}}, nil
	}

	results := make([]FileEntryDTO, 0)
	visited := 0
	truncated := false
	stopReason := ""
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if path == "." {
			return nil
		}
		visited++
		if visited > maxFileSearchVisited {
			truncated = true
			stopReason = fileStopVisitLimit
			return fs.SkipAll
		}
		if entry.IsDir() {
			if skipFileSearchDir(entry.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}

		relPath := filepath.ToSlash(path)
		if !strings.Contains(strings.ToLower(relPath), query) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		if len(results) >= maxFileSearchResults {
			truncated = true
			stopReason = fileStopResultLimit
			return fs.SkipAll
		}
		results = append(results, FileEntryDTO{
			Name:       entry.Name(),
			Path:       relPath,
			IsDir:      false,
			Size:       info.Size(),
			ModifiedAt: info.ModTime().UTC().Format(time.RFC3339),
		})
		return nil
	})
	if err != nil && !errors.Is(err, fs.SkipAll) {
		return FileSearchResultDTO{}, fmt.Errorf("搜索工作区文件: %w", err)
	}

	sort.Slice(results, func(i, j int) bool {
		leftScore := fileSearchScore(results[i].Path, query)
		rightScore := fileSearchScore(results[j].Path, query)
		if leftScore != rightScore {
			return leftScore < rightScore
		}
		return results[i].Path < results[j].Path
	})
	return FileSearchResultDTO{Entries: results, Truncated: truncated, StopReason: stopReason}, nil
}

func skipFileSearchDir(name string) bool {
	switch strings.ToLower(name) {
	case ".git", ".hg", ".svn", "node_modules", "dist", "build", "vendor", ".idea", ".vscode", ".tmp":
		return true
	}
	return strings.HasPrefix(name, ".")
}

func fileSearchScore(path, query string) int {
	name := strings.ToLower(filepath.Base(path))
	switch {
	case name == query:
		return 0
	case strings.HasPrefix(name, query):
		return 1
	case strings.Contains(name, query):
		return 2
	default:
		return 3
	}
}

// ReadFile 按行读取主工作区文本文件，offset 从 1 开始且单次最多返回二千行。
func (s *FileService) ReadFile(conversationID, path string, offset, limit int) (FileContentDTO, error) {
	return s.ReadFileAtRoot(conversationID, string(workspacepkg.RootPrimary), path, offset, limit)
}

// ReadFileAtRoot 按行读取指定主根或只读附加根文本文件。
func (s *FileService) ReadFileAtRoot(conversationID, rootID, path string, offset, limit int) (FileContentDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return FileContentDTO{}, err
	}
	defer op.Done()
	return s.readFileAtRoot(op.Context, conversationID, rootID, path, offset, limit)
}

func (s *FileService) readFileAtRoot(ctx context.Context, conversationID, rootID, path string, offset, limit int) (FileContentDTO, error) {
	root, relPath, resolvedRootID, err := s.openPathAtRoot(ctx, conversationID, rootID, path)
	if err != nil {
		return FileContentDTO{}, err
	}
	defer root.Close()
	dto := FileContentDTO{Path: relPath, RootID: resolvedRootID}

	file, err := root.Open(relPath)
	if err != nil {
		return FileContentDTO{}, fmt.Errorf("打开文件 %q: %w", path, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return FileContentDTO{}, fmt.Errorf("读取文件 %q 的属性: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return FileContentDTO{}, fmt.Errorf("路径 %q 不是可预览的普通文件", path)
	}
	dto.TotalSize = info.Size()

	reader := bufio.NewReaderSize(file, 32*1024)
	prefix, err := reader.Peek(binaryProbeSize)
	if err != nil && !errors.Is(err, io.EOF) {
		return FileContentDTO{}, fmt.Errorf("探测文件 %q 的内容: %w", path, err)
	}
	if bytes.IndexByte(prefix, 0) >= 0 {
		return FileContentDTO{}, fmt.Errorf("读取文件 %q: %w", path, errBinaryFile)
	}

	if offset <= 0 {
		offset = 1
	}
	if limit <= 0 {
		limit = defaultFileReadLimit
	}
	if limit > maxFileReadLimit {
		limit = maxFileReadLimit
	}

	for lineNumber := 1; lineNumber < offset; lineNumber++ {
		_, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return FileContentDTO{}, fmt.Errorf("读取文件 %q 的第 %d 行: %w", path, lineNumber, readErr)
		}
		if errors.Is(readErr, io.EOF) {
			return dto, nil
		}
	}

	var content strings.Builder
	for i := 0; i < limit; i++ {
		line, readErr := reader.ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return FileContentDTO{}, fmt.Errorf("读取文件 %q 的第 %d 行: %w", path, offset+i, readErr)
		}
		if len(line) == 0 && errors.Is(readErr, io.EOF) {
			dto.Content = content.String()
			return dto, nil
		}
		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r")
		if i > 0 {
			content.WriteByte('\n')
		}
		content.WriteString(line)
		if errors.Is(readErr, io.EOF) {
			dto.Content = content.String()
			return dto, nil
		}
	}

	nextLine, readErr := reader.ReadString('\n')
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return FileContentDTO{}, fmt.Errorf("探测文件 %q 的后续内容: %w", path, readErr)
	}
	dto.Content = content.String()
	dto.Truncated = len(nextLine) > 0 || readErr == nil
	return dto, nil
}

// GitChanges 返回会话有效根范围内的当前 Git 变更。
func (s *FileService) GitChanges(conversationID string) (GitChangesDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return GitChangesDTO{}, err
	}
	defer op.Done()
	workspace, err := s.resolveWorkspace(op.Context, conversationID)
	if err != nil {
		return GitChangesDTO{}, err
	}
	snapshot, err := gitdiff.Changes(op.Context, workspace)
	if err != nil {
		return GitChangesDTO{}, err
	}
	result := GitChangesDTO{
		Available: snapshot.Available, Root: snapshot.Root, Version: snapshot.Version,
		Changes: make([]GitChangeDTO, 0, len(snapshot.Changes)), Message: snapshot.Message,
	}
	for _, change := range snapshot.Changes {
		result.Changes = append(result.Changes, GitChangeDTO{Category: change.Category, Path: change.Path, OldPath: change.OldPath, Status: change.Status, Added: change.Added, Removed: change.Removed})
	}
	return result, nil
}

// GitContext 返回会话有效根所在仓库的当前分支与 HEAD，不加载变更列表或差异。
func (s *FileService) GitContext(conversationID string) (GitContextDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return GitContextDTO{}, err
	}
	defer op.Done()
	workspace, err := s.resolveWorkspace(op.Context, conversationID)
	if err != nil {
		return GitContextDTO{}, err
	}
	repositoryContext, err := gitdiff.ReadContext(op.Context, workspace)
	if err != nil {
		return GitContextDTO{}, err
	}
	return GitContextDTO{
		Available: repositoryContext.Available, Root: repositoryContext.Root, Branch: repositoryContext.Branch,
		Head: repositoryContext.Head, Detached: repositoryContext.Detached, Message: repositoryContext.Message,
	}, nil
}

// ReadDiff 按变更类别和根内相对路径读取当前 Git 差异。
func (s *FileService) ReadDiff(conversationID, category, path string, offset, limit int) (GitDiffDTO, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return GitDiffDTO{}, err
	}
	defer op.Done()
	workspace, err := s.resolveWorkspace(op.Context, conversationID)
	if err != nil {
		return GitDiffDTO{}, err
	}
	diff, err := gitdiff.ReadDiff(op.Context, workspace, category, path, offset, limit)
	if err != nil {
		return GitDiffDTO{}, err
	}
	return diffDTO(diff), nil
}

func diffDTO(diff gitdiff.Diff) GitDiffDTO {
	return GitDiffDTO{
		Category: diff.Category, Path: diff.Path, OldPath: diff.OldPath, Content: diff.Content,
		Offset: diff.Offset, Limit: diff.Limit, NextOffset: diff.NextOffset, Truncated: diff.Truncated,
		Version: diff.Version, Binary: diff.Binary, Message: diff.Message,
	}
}

func (s *FileService) resolveWorkspace(ctx context.Context, conversationID string) (string, error) {
	if strings.TrimSpace(conversationID) == "" {
		return "", fmt.Errorf("conversation ID is required")
	}
	if s.resolver != nil {
		effective, err := s.resolver.Resolve(ctx, conversationID)
		if err != nil {
			return "", err
		}
		if effective.Mode == storage.WorkspaceUnbound || effective.Path == "" {
			return "", workspacepkg.ErrWorkspaceUnbound
		}
		return effective.Path, nil
	}
	if s.workspace == "" {
		return "", workspacepkg.ErrWorkspaceUnbound
	}
	canonical, _, err := workspacepkg.CanonicalizeDirectory(s.workspace)
	if err != nil {
		return "", err
	}
	return canonical, nil
}

func (s *FileService) openPath(ctx context.Context, conversationID, path string) (*os.Root, string, string, error) {
	return s.openPathAtRoot(ctx, conversationID, string(workspacepkg.RootPrimary), path)
}

func (s *FileService) openPathAtRoot(ctx context.Context, conversationID, rootID, path string) (*os.Root, string, string, error) {
	var root *os.Root
	var resolved workspacepkg.ResolvedRoot
	var err error
	if s.resolver != nil {
		root, resolved, err = s.resolver.OpenRoot(ctx, conversationID, rootID)
	} else {
		if rootID != "" && rootID != string(workspacepkg.RootPrimary) {
			return nil, "", "", workspacepkg.ErrWorkspaceRootNotFound
		}
		workspacePath, resolveErr := s.resolveWorkspace(ctx, conversationID)
		if resolveErr != nil {
			return nil, "", "", resolveErr
		}
		resolved = workspacepkg.ResolvedRoot{ID: string(workspacepkg.RootPrimary), ConversationID: conversationID,
			Path: workspacePath, DisplayName: "主工作区", Source: "primary", Kind: workspacepkg.RootPrimary}
		root, err = os.OpenRoot(workspacePath)
	}
	if err != nil {
		return nil, "", "", err
	}
	input := path
	if input == "" {
		input = "."
	}
	absolute, err := tools.ResolvePath(resolved.Path, input)
	if err != nil {
		_ = root.Close()
		return nil, "", "", fmt.Errorf("解析工作区路径 %q: %w", path, err)
	}
	relative, err := filepath.Rel(resolved.Path, absolute)
	if err != nil {
		_ = root.Close()
		return nil, "", "", err
	}
	return root, filepath.ToSlash(relative), resolved.ID, nil
}

func fileEntryIsDir(entry os.DirEntry) bool {
	return entry.IsDir() && entry.Type()&os.ModeSymlink == 0
}
