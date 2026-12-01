package services

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"walle-agent/internal/tools"
)

const (
	maxDirectoryEntries  = 1000
	maxFileSearchResults = 50
	maxFileSearchVisited = 20000
	defaultFileReadLimit = 500
	maxFileReadLimit     = 2000
	binaryProbeSize      = 8 * 1024
)

var errBinaryFile = errors.New("二进制文件不支持文本预览")

// FileEntryDTO 描述工作区内可见的文件或目录条目。
type FileEntryDTO struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	IsDir      bool   `json:"isDir"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt"`
}

// FileContentDTO 返回文本文件的一段内容与分页状态。
type FileContentDTO struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	TotalSize int64  `json:"totalSize"`
}

// FileService 提供限定在工作区内的目录浏览与文本预览能力。
type FileService struct {
	workspace string
}

// NewFileService 创建文件浏览服务；工作区由应用层统一注入。
func NewFileService(workspace string) *FileService {
	return &FileService{workspace: workspace}
}

// ListDirectory 列出目录内容，空路径表示工作区根目录。
func (s *FileService) ListDirectory(path string) ([]FileEntryDTO, error) {
	absPath, realPath, workspaceAbs, err := s.resolvePath(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(realPath)
	if err != nil {
		return nil, fmt.Errorf("读取目录 %q: %w", path, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("路径 %q 不是目录", path)
	}

	entries, err := os.ReadDir(realPath)
	if err != nil {
		return nil, fmt.Errorf("读取目录 %q: %w", path, err)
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
	if len(entries) > maxDirectoryEntries {
		entries = entries[:maxDirectoryEntries]
	}

	result := make([]FileEntryDTO, 0, len(entries))
	for _, entry := range entries {
		entryInfo, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("读取条目 %q 的元数据: %w", entry.Name(), err)
		}
		entryPath, err := filepath.Rel(workspaceAbs, filepath.Join(absPath, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("计算条目 %q 的相对路径: %w", entry.Name(), err)
		}
		result = append(result, FileEntryDTO{
			Name:       entry.Name(),
			Path:       filepath.ToSlash(entryPath),
			IsDir:      fileEntryIsDir(entry),
			Size:       entryInfo.Size(),
			ModifiedAt: entryInfo.ModTime().UTC().Format(time.RFC3339),
		})
	}
	return result, nil
}

// SearchFiles 在工作区内按文件名和相对路径搜索文件，跳过依赖、构建和版本控制目录。
func (s *FileService) SearchFiles(query string) ([]FileEntryDTO, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return []FileEntryDTO{}, nil
	}

	_, root, workspaceAbs, err := s.resolvePath(".")
	if err != nil {
		return nil, err
	}

	results := make([]FileEntryDTO, 0)
	visited := 0
	err = filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		visited++
		if visited > maxFileSearchVisited {
			return filepath.SkipAll
		}
		if entry.IsDir() {
			if skipFileSearchDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}

		relPath, err := filepath.Rel(workspaceAbs, path)
		if err != nil {
			return nil
		}
		relPath = filepath.ToSlash(relPath)
		if !strings.Contains(strings.ToLower(relPath), query) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		results = append(results, FileEntryDTO{
			Name:       entry.Name(),
			Path:       relPath,
			IsDir:      false,
			Size:       info.Size(),
			ModifiedAt: info.ModTime().UTC().Format(time.RFC3339),
		})
		if len(results) >= maxFileSearchResults {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil && !errors.Is(err, filepath.SkipAll) {
		return nil, fmt.Errorf("搜索工作区文件: %w", err)
	}

	sort.Slice(results, func(i, j int) bool {
		leftScore := fileSearchScore(results[i].Path, query)
		rightScore := fileSearchScore(results[j].Path, query)
		if leftScore != rightScore {
			return leftScore < rightScore
		}
		return results[i].Path < results[j].Path
	})
	return results, nil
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

// ReadFile 按行读取文本文件，offset 从 1 开始且单次最多返回二千行。
func (s *FileService) ReadFile(path string, offset, limit int) (FileContentDTO, error) {
	absPath, realPath, workspaceAbs, err := s.resolvePath(path)
	if err != nil {
		return FileContentDTO{}, err
	}
	relPath, err := filepath.Rel(workspaceAbs, absPath)
	if err != nil {
		return FileContentDTO{}, fmt.Errorf("计算文件 %q 的相对路径: %w", path, err)
	}
	dto := FileContentDTO{Path: filepath.ToSlash(relPath)}

	file, err := os.Open(realPath)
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

func (s *FileService) resolvePath(path string) (string, string, string, error) {
	input := path
	if input == "" {
		input = "."
	}
	absPath, err := tools.ResolvePath(s.workspace, input)
	if err != nil {
		return "", "", "", fmt.Errorf("解析工作区路径 %q: %w", path, err)
	}
	workspaceAbs, err := tools.ResolvePath(s.workspace, ".")
	if err != nil {
		return "", "", "", fmt.Errorf("解析工作区根目录: %w", err)
	}
	realWorkspace, err := filepath.EvalSymlinks(workspaceAbs)
	if err != nil {
		return "", "", "", fmt.Errorf("解析工作区根目录的真实路径: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", "", "", fmt.Errorf("解析路径 %q 的真实路径: %w", path, err)
	}
	if !pathWithinWorkspace(realWorkspace, realPath) {
		return "", "", "", fmt.Errorf("解析后的路径 %q 不在工作区 %q 内", realPath, realWorkspace)
	}
	return absPath, realPath, workspaceAbs, nil
}

func pathWithinWorkspace(workspace, path string) bool {
	rel, err := filepath.Rel(workspace, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func fileEntryIsDir(entry os.DirEntry) bool {
	return entry.IsDir() && entry.Type()&os.ModeSymlink == 0
}
