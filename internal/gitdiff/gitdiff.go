// Package gitdiff 读取会话有效根范围内的 Git 状态、工作区变更与差异。
package gitdiff

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	CategoryStaged    = "staged"
	CategoryUnstaged  = "unstaged"
	CategoryUntracked = "untracked"

	maxChanges   = 1000
	maxDiffBytes = 2 * 1024 * 1024
	defaultLimit = 500
	maxLimit     = 2000
)

var (
	ErrNotGit       = errors.New("workspace is not a git repository")
	ErrDiffTooLarge = errors.New("git diff exceeds the readable limit")
)

// Change 描述当前工作区中的一处变更。
type Change struct {
	Category string `json:"category"`
	Path     string `json:"path"`
	OldPath  string `json:"oldPath,omitempty"`
	Status   string `json:"status"`
	Added    *int   `json:"added,omitempty"`
	Removed  *int   `json:"removed,omitempty"`
}

// Snapshot 是当前 Git 变更列表及内容版本。
type Snapshot struct {
	Available bool     `json:"available"`
	Root      string   `json:"root,omitempty"`
	Version   string   `json:"version,omitempty"`
	Changes   []Change `json:"changes"`
	Message   string   `json:"message,omitempty"`
}

// RepositoryContext 是输入区展示所需的最小 Git 元信息，不读取差异或文件内容。
type RepositoryContext struct {
	Available      bool   `json:"available"`
	Root           string `json:"root,omitempty"`
	Branch         string `json:"branch,omitempty"`
	Head           string `json:"head,omitempty"`
	Detached       bool   `json:"detached"`
	DirtyCount     int    `json:"dirtyCount"`
	DirtyKnown     bool   `json:"dirtyKnown"`
	DirtyTruncated bool   `json:"dirtyTruncated"`
	Submodule      bool   `json:"submodule"`
	Message        string `json:"message,omitempty"`
}

// Diff 是单个文件当前差异的一页。
type Diff struct {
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

// Changes 返回会话根范围内的暂存、未暂存和未跟踪变更。
func Changes(ctx context.Context, workspace string) (Snapshot, error) {
	return changes(ctx, workspace, true)
}

func changes(ctx context.Context, workspace string, stats bool) (Snapshot, error) {
	canonical, root, _, err := detectRepo(ctx, workspace)
	if err != nil {
		if errors.Is(err, ErrNotGit) {
			return Snapshot{Available: false, Message: "当前目录不是 Git 仓库"}, nil
		}
		return Snapshot{}, err
	}
	staged, err := runGitLimited(ctx, canonical, "diff", "--no-ext-diff", "--no-textconv", "--cached", "--name-status", "-z", "--relative", "--", ".")
	if err != nil {
		return Snapshot{}, err
	}
	unstaged, err := runGitLimited(ctx, canonical, "diff", "--no-ext-diff", "--no-textconv", "--name-status", "-z", "--relative", "--", ".")
	if err != nil {
		return Snapshot{}, err
	}
	untracked, err := runGitLimited(ctx, canonical, "ls-files", "--others", "--exclude-standard", "-z", "--", ".")
	if err != nil {
		return Snapshot{}, err
	}
	head, _ := runGitLimited(ctx, canonical, "rev-parse", "--verify", "HEAD")
	changes := make([]Change, 0)
	changes = append(changes, parseNameStatus(CategoryStaged, staged)...)
	changes = append(changes, parseNameStatus(CategoryUnstaged, unstaged)...)
	for _, file := range splitNUL(untracked) {
		if file != "" {
			changes = append(changes, Change{Category: CategoryUntracked, Path: file, Status: "A"})
		}
	}
	if len(changes) > maxChanges {
		changes = changes[:maxChanges]
	}
	sort.SliceStable(changes, func(i, j int) bool {
		if changes[i].Category != changes[j].Category {
			return categoryRank(changes[i].Category) < categoryRank(changes[j].Category)
		}
		if changes[i].Path != changes[j].Path {
			return changes[i].Path < changes[j].Path
		}
		return changes[i].OldPath < changes[j].OldPath
	})
	version := hashParts([]byte(root), head, staged, unstaged, untracked)
	if stats {
		if len(untracked) > 0 {
			countUntracked(canonical, changes)
		}
		for _, category := range []string{CategoryStaged, CategoryUnstaged} {
			if (category == CategoryStaged && len(staged) == 0) || (category == CategoryUnstaged && len(unstaged) == 0) {
				continue
			}
			args := []string{"diff", "--no-ext-diff", "--no-textconv", "--numstat", "-z", "--relative"}
			if category == CategoryStaged {
				args = append(args, "--cached")
			}
			// 汇总不可用时仍允许审阅各文件，不把缺失的行数伪装成零。
			if raw, err := runGitLimited(ctx, canonical, append(args, "--", ".")...); err == nil {
				applyNumstat(changes, category, raw)
			}
		}
	}
	return Snapshot{Available: true, Root: root, Version: version, Changes: changes}, nil
}

// ReadContext 返回会话有效根所在仓库的当前分支与 HEAD，供轻量状态展示使用。
func ReadContext(ctx context.Context, workspace string) (RepositoryContext, error) {
	return readContext(ctx, workspace, false)
}

// ReadProjectContext 在分支与 HEAD 之外补充 dirty 数量和 submodule 事实，供项目简报使用。
func ReadProjectContext(ctx context.Context, workspace string) (RepositoryContext, error) {
	return readContext(ctx, workspace, true)
}

func readContext(ctx context.Context, workspace string, includeStatus bool) (RepositoryContext, error) {
	canonical, root, _, err := detectRepo(ctx, workspace)
	if err != nil {
		if errors.Is(err, ErrNotGit) {
			return RepositoryContext{Available: false, Message: "当前目录不是 Git 仓库"}, nil
		}
		return RepositoryContext{}, err
	}
	result := RepositoryContext{Available: true, Root: root}
	branch, branchErr := runGitLimited(ctx, canonical, "symbolic-ref", "--quiet", "--short", "HEAD")
	head, headErr := runGitLimited(ctx, canonical, "rev-parse", "--verify", "HEAD")
	switch {
	case branchErr == nil:
		result.Branch = strings.TrimSpace(string(branch))
	case headErr == nil:
		result.Detached = true
	default:
		return RepositoryContext{}, fmt.Errorf("read git branch: %w", branchErr)
	}
	if headErr == nil {
		result.Head = strings.TrimSpace(string(head))
	}
	if includeStatus {
		if count, truncated, statusErr := readDirtyCount(ctx, canonical); statusErr == nil {
			result.DirtyCount = count
			result.DirtyKnown = true
			result.DirtyTruncated = truncated
		}
		if raw, superErr := runGitLimited(ctx, canonical, "rev-parse", "--show-superproject-working-tree"); superErr == nil {
			result.Submodule = strings.TrimSpace(string(raw)) != ""
		}
	}
	return result, nil
}

func readDirtyCount(ctx context.Context, dir string) (int, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	command := NewReadCommand(ctx, dir, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none", "--", ".")
	stdout := &statusCountingBuffer{limit: maxDiffBytes}
	stderr := &cappedBuffer{limit: 64 * 1024}
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Run(); err != nil && !stdout.exceeded {
		message := strings.TrimSpace(stderr.String())
		if message != "" {
			return 0, false, fmt.Errorf("git status: %s", message)
		}
		return 0, false, fmt.Errorf("git status: %w", err)
	}
	const maxDirtyCount = 1000
	count := stdout.lines
	truncated := stdout.exceeded
	if count > maxDirtyCount {
		count = maxDirtyCount
		truncated = true
	}
	return count, truncated, nil
}

type statusCountingBuffer struct {
	bytes.Buffer
	limit    int
	lines    int
	exceeded bool
}

func (b *statusCountingBuffer) Write(data []byte) (int, error) {
	accepted := len(data)
	if b.Len()+accepted > b.limit {
		accepted = b.limit - b.Len()
		b.exceeded = true
	}
	if accepted > 0 {
		_, _ = b.Buffer.Write(data[:accepted])
		b.lines += bytes.Count(data[:accepted], []byte{'\n'})
	}
	if accepted != len(data) {
		return accepted, ErrDiffTooLarge
	}
	return len(data), nil
}

func (b *statusCountingBuffer) ReadFrom(reader io.Reader) (int64, error) {
	var total int64
	buffer := make([]byte, 32*1024)
	for {
		read, readErr := reader.Read(buffer)
		if read > 0 {
			written, writeErr := b.Write(buffer[:read])
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
		}
		if readErr == io.EOF {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
}

// Git 的 numstat 不包含未跟踪文件。只统计小批量、有限大小的根内普通文本，
// 避免打开变更列表时扫描整个依赖目录。
func countUntracked(workspace string, changes []Change) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return
	}
	defer root.Close()
	remaining, files := int64(maxDiffBytes), 64
	for i := range changes {
		change := &changes[i]
		if change.Category != CategoryUntracked {
			continue
		}
		if files == 0 {
			return
		}
		files--
		info, err := root.Lstat(change.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > remaining {
			continue
		}
		remaining -= info.Size()
		text, missing, reason, _ := readBefore(root, change.Path)
		if missing || reason != "" {
			continue
		}
		added := strings.Count(text, "\n")
		if text != "" && !strings.HasSuffix(text, "\n") {
			added++
		}
		change.Added, change.Removed = &added, new(int)
	}
}

func applyNumstat(changes []Change, category string, raw []byte) {
	byPath := map[string]*Change{}
	for i := range changes {
		if changes[i].Category == category {
			byPath[changes[i].Path] = &changes[i]
		}
	}
	records := splitNUL(raw)
	for i := 0; i < len(records); i++ {
		fields := strings.SplitN(records[i], "\t", 3)
		if len(fields) != 3 {
			break
		}
		name := fields[2]
		if name == "" && i+2 < len(records) { // -z 的重命名记录单独存放旧、新路径。
			i += 2
			name = records[i]
		}
		add, errA := strconv.Atoi(fields[0])
		del, errD := strconv.Atoi(fields[1])
		if change := byPath[name]; change != nil && errA == nil && errD == nil {
			change.Added, change.Removed = &add, &del
		}
	}
}

// ReadDiff 按变更类别和根内相对路径读取当前差异的一页。
func ReadDiff(ctx context.Context, workspace, category, filePath string, offset, limit int) (Diff, error) {
	filePath, err := normalizePath(filePath)
	if err != nil {
		return Diff{}, err
	}
	if category != CategoryStaged && category != CategoryUnstaged && category != CategoryUntracked {
		return Diff{}, fmt.Errorf("unsupported diff category %q", category)
	}
	canonical, root, _, err := detectRepo(ctx, workspace)
	if err != nil {
		if errors.Is(err, ErrNotGit) {
			return Diff{Category: category, Path: filePath, Message: "当前目录不是 Git 仓库"}, nil
		}
		return Diff{}, err
	}
	if offset <= 0 {
		offset = 1
	}
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	result := Diff{Category: category, Path: filePath, Offset: offset, Limit: limit}
	snapshot, err := changes(ctx, canonical, false)
	if err != nil {
		return Diff{}, err
	}
	var selected *Change
	for i := range snapshot.Changes {
		change := &snapshot.Changes[i]
		if change.Category == category && (change.Path == filePath || change.OldPath == filePath) {
			selected = change
			break
		}
	}
	if selected == nil {
		result.Message = "该文件在当前对话根内没有此类差异"
		return result, nil
	}
	result.OldPath = selected.OldPath
	var raw []byte
	if category == CategoryUntracked {
		raw, err = readUntracked(canonical, filePath)
	} else {
		args := []string{"--literal-pathspecs", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--unified=3", "--relative"}
		if category == CategoryStaged {
			args = append(args, "--cached")
		}
		args = append(args, "--")
		if selected.OldPath != "" {
			args = append(args, selected.OldPath)
		}
		args = append(args, selected.Path)
		raw, err = runGitLimited(ctx, canonical, args...)
	}
	if err != nil {
		return Diff{}, err
	}
	result.Version = hashParts([]byte(root), []byte(category), []byte(filePath), raw)
	if bytes.HasPrefix(raw, []byte("Binary files ")) || bytes.Contains(raw, []byte("\nBinary files ")) || bytes.Contains(raw, []byte("\nGIT binary patch")) {
		result.Binary = true
		result.Message = "该文件是二进制文件，无法显示文本差异"
		return result, nil
	}
	if len(raw) == 0 {
		result.Message = "该文件当前没有此类差异"
		return result, nil
	}
	return result.page(string(raw)), nil
}

// SnapshotPage 复用 Git 差异的分页格式，读取已保存的补丁时不访问当前文件。
func SnapshotPage(path, patch string, offset, limit int) Diff {
	if limit <= 0 {
		limit = defaultLimit
	}
	result := Diff{Path: path, Category: "snapshot", Version: hashParts([]byte(path), []byte(patch)), Offset: max(1, offset), Limit: min(limit, maxLimit)}
	if patch == "" {
		result.Message = "本轮创建了空文件"
		return result
	}
	return result.page(patch)
}

func (result Diff) page(raw string) Diff {
	offset, limit := result.Offset, result.Limit
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if offset > len(lines) {
		result.NextOffset = len(lines) + 1
		return result
	}
	end := offset - 1 + limit
	if end > len(lines) {
		end = len(lines)
	}
	result.Content = strings.Join(lines[offset-1:end], "\n")
	result.NextOffset = end + 1
	result.Truncated = end < len(lines)
	return result
}

func parseNameStatus(category string, raw []byte) []Change {
	records := splitNUL(raw)
	changes := make([]Change, 0)
	for i := 0; i < len(records); {
		status := records[i]
		i++
		if status == "" {
			continue
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			if i+1 >= len(records) {
				break
			}
			changes = append(changes, Change{Category: category, OldPath: records[i], Path: records[i+1], Status: status})
			i += 2
			continue
		}
		if i >= len(records) {
			break
		}
		changes = append(changes, Change{Category: category, Path: records[i], Status: status})
		i++
	}
	return changes
}

func readUntracked(workspace, filePath string) ([]byte, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("path %q is not a regular file", filePath)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxDiffBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDiffBytes {
		return nil, ErrDiffTooLarge
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return []byte("Binary files /dev/null and b/" + filePath + " differ\n"), nil
	}
	lines := patchLines(string(data))
	var out strings.Builder
	fmt.Fprintf(&out, "diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", filePath, filePath, filePath, len(lines))
	for _, line := range lines {
		out.WriteString("+")
		out.WriteString(line)
	}
	return []byte(out.String()), nil
}

func detectRepo(ctx context.Context, workspace string) (canonical, root, prefix string, err error) {
	canonical, err = filepath.Abs(workspace)
	if err != nil {
		return "", "", "", err
	}
	canonical, err = filepath.EvalSymlinks(canonical)
	if err != nil {
		return "", "", "", err
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return "", "", "", fmt.Errorf("workspace is not an accessible directory")
	}
	rootRaw, err := runGitLimited(ctx, canonical, "rev-parse", "--show-toplevel")
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not a git repository") {
			return "", "", "", ErrNotGit
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 128 {
			return "", "", "", ErrNotGit
		}
		if errors.Is(err, exec.ErrNotFound) {
			if hasGitMarker(canonical) {
				return "", "", "", fmt.Errorf("git executable is required for repository %s", canonical)
			}
			return "", "", "", ErrNotGit
		}
		return "", "", "", err
	}
	root = strings.TrimSpace(string(rootRaw))
	prefixRaw, err := runGitLimited(ctx, canonical, "rev-parse", "--show-prefix")
	if err != nil {
		return "", "", "", err
	}
	prefix = strings.TrimSuffix(strings.TrimSpace(string(prefixRaw)), "/")
	return canonical, root, prefix, nil
}

func runGitLimited(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	command := NewReadCommand(ctx, dir, args...)
	stdout := &cappedBuffer{limit: maxDiffBytes}
	stderr := &cappedBuffer{limit: 64 * 1024}
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message != "" {
			return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), message)
		}
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	if stdout.exceeded {
		return nil, ErrDiffTooLarge
	}
	return stdout.Bytes(), nil
}

type cappedBuffer struct {
	bytes.Buffer
	limit    int
	exceeded bool
}

func (b *cappedBuffer) Write(data []byte) (int, error) {
	if b.Len()+len(data) > b.limit {
		b.exceeded = true
		return 0, ErrDiffTooLarge
	}
	return b.Buffer.Write(data)
}

func (b *cappedBuffer) String() string { return b.Buffer.String() }

func splitNUL(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
}

func normalizePath(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("path is required")
	}
	if strings.ContainsRune(value, '\x00') {
		return "", fmt.Errorf("path contains NUL")
	}
	value = strings.ReplaceAll(value, "\\", "/")
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || len(value) >= 3 && value[1] == ':' {
		return "", fmt.Errorf("path %q must be workspace-relative", value)
	}
	cleaned := path.Clean(value)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path %q escapes the workspace", value)
	}
	return cleaned, nil
}

func categoryRank(category string) int {
	switch category {
	case CategoryStaged:
		return 0
	case CategoryUnstaged:
		return 1
	default:
		return 2
	}
}

func hashParts(parts ...[]byte) string {
	hash := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(hash, "%d:", len(part))
		hash.Write(part)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func hasGitMarker(workspace string) bool {
	current := workspace
	for {
		if _, err := os.Stat(filepath.Join(current, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		current = parent
	}
}
