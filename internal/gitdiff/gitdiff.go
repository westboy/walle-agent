// Package gitdiff 读取会话有效根范围内的当前 Git 工作区变更。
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
}

// Snapshot 是当前 Git 变更列表及内容版本。
type Snapshot struct {
	Available bool     `json:"available"`
	Root      string   `json:"root,omitempty"`
	Version   string   `json:"version,omitempty"`
	Changes   []Change `json:"changes"`
	Message   string   `json:"message,omitempty"`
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
	canonical, root, _, err := detectRepo(ctx, workspace)
	if err != nil {
		if errors.Is(err, ErrNotGit) {
			return Snapshot{Available: false, Message: "当前目录不是 Git 仓库"}, nil
		}
		return Snapshot{}, err
	}
	staged, err := runGitLimited(ctx, canonical, "diff", "--cached", "--name-status", "-z", "--relative", "--", ".")
	if err != nil {
		return Snapshot{}, err
	}
	unstaged, err := runGitLimited(ctx, canonical, "diff", "--name-status", "-z", "--relative", "--", ".")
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
	return Snapshot{Available: true, Root: root, Version: version, Changes: changes}, nil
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
	snapshot, err := Changes(ctx, canonical)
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
		result.Message = "该文件在当前会话根内没有此类差异"
		return result, nil
	}
	result.OldPath = selected.OldPath
	var raw []byte
	if category == CategoryUntracked {
		raw, err = readUntracked(canonical, filePath)
	} else {
		args := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--unified=3", "--relative"}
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
	if bytes.Contains(raw, []byte("Binary files ")) || bytes.Contains(raw, []byte("GIT binary patch")) {
		result.Binary = true
		result.Message = "该文件是二进制文件，无法显示文本差异"
		return result, nil
	}
	if len(raw) == 0 {
		result.Message = "该文件当前没有此类差异"
		return result, nil
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if offset > len(lines) {
		result.NextOffset = len(lines) + 1
		return result, nil
	}
	end := offset - 1 + limit
	if end > len(lines) {
		end = len(lines)
	}
	result.Content = strings.Join(lines[offset-1:end], "\n")
	result.NextOffset = end + 1
	result.Truncated = end < len(lines)
	return result, nil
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
	content := strings.TrimSuffix(string(data), "\n")
	lines := strings.Split(content, "\n")
	var out strings.Builder
	fmt.Fprintf(&out, "diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", filePath, filePath, filePath, len(lines))
	for _, line := range lines {
		out.WriteString("+")
		out.WriteString(line)
		out.WriteString("\n")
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
	command := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	command.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_PAGER=cat", "GIT_EXTERNAL_DIFF=")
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
