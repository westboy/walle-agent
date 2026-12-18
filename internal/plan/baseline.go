package plan

import (
	"bufio"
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
	"syscall"
	"time"

	"walle-agent/internal/gitdiff"
)

var (
	// ErrBaselineTemporary marks capture failures that can succeed after the workspace is repaired or retried.
	ErrBaselineTemporary = errors.New("工作区基线暂时无法采集")
	// ErrBaselineUnsafe marks symbolic links and special files that must not enter a task baseline.
	ErrBaselineUnsafe = errors.New("工作区基线包含不安全或特殊文件")
)

// Baseline 是计划相关路径在生成时的只读快照。
type Baseline struct {
	Version       int             `json:"version"`
	WorkspacePath string          `json:"workspacePath"`
	Git           *GitBaseline    `json:"git,omitempty"`
	Files         []FileBaseline  `json:"files"`
	ReadFiles     []ReadFile      `json:"readFiles,omitempty"`
	Directories   []DirectoryRead `json:"directories,omitempty"`
	CapturedAt    time.Time       `json:"capturedAt"`
}

// GitBaseline 记录决定仓库上下文的只读状态。
type GitBaseline struct {
	Root    string        `json:"root"`
	Branch  string        `json:"branch"`
	Head    string        `json:"head"`
	Renames []RenameState `json:"renames,omitempty"`
}

// RenameState 记录相关 Git 重命名的两个端点。
type RenameState struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// FileBaseline 记录一个相关路径的暂存区和工作树状态。
type FileBaseline struct {
	Path      string     `json:"path"`
	Index     *FileState `json:"index,omitempty"`
	Worktree  *FileState `json:"worktree"`
	Untracked bool       `json:"untracked,omitempty"`
}

// FileState 描述确切存在性、类型和内容指纹。
type FileState struct {
	Exists bool   `json:"exists"`
	Type   string `json:"type"`
	SHA256 string `json:"sha256,omitempty"`
	Size   int64  `json:"size,omitempty"`
}

// Change 是基线复核发现的一处变化。
type Change struct {
	Kind   string `json:"kind"`
	Path   string `json:"path,omitempty"`
	Detail string `json:"detail"`
}

// Capture 捕获计划相关路径的基线；特殊文件对象会使捕获失败。
func Capture(ctx context.Context, workspacePath string, structured *StructuredPlan) (*Baseline, error) {
	if structured == nil {
		return nil, fmt.Errorf("structured plan is required")
	}
	if err := structured.Validate(); err != nil {
		return nil, err
	}
	return capturePaths(ctx, workspacePath, structured.RelevantPaths(), false)
}

// CapturePaths records the same read-only worktree and Git checks for persisted task effect paths.
func CapturePaths(ctx context.Context, workspacePath string, paths []string) (*Baseline, error) {
	relevant, err := normalizePaths(paths, "workspace evidence path")
	if err != nil {
		return nil, err
	}
	return capturePaths(ctx, workspacePath, relevant, true)
}

const baselineCaptureTimeout = 15 * time.Second

func capturePaths(ctx context.Context, workspacePath string, relevant []string, taskEvidence bool) (_ *Baseline, err error) {
	ctx, cancel := context.WithTimeout(ctx, baselineCaptureTimeout)
	defer cancel()
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = errors.Join(ErrBaselineTemporary, err)
		}
	}()

	root, err := openBaselineWorkspace(workspacePath)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	baseline := &Baseline{Version: 1, WorkspacePath: root.Name(), CapturedAt: time.Now().UTC()}
	git, gitPrefix, err := captureGitContext(ctx, root.Name())
	if err != nil {
		return nil, err
	}
	baseline.Git = git
	var gitRoot string
	if git != nil {
		gitRoot = git.Root
	}

	var indexes map[string]gitIndexEntry
	var untracked map[string]bool
	var blobHashes map[string]gitBlobState
	if gitRoot != "" && len(relevant) > 0 {
		gitPaths := make([]string, 0, len(relevant))
		for _, relative := range relevant {
			gitPaths = append(gitPaths, path.Join(gitPrefix, relative))
		}
		indexes, err = captureIndexes(ctx, gitRoot, gitPaths)
		if err != nil {
			return nil, err
		}
		untracked, err = captureUntracked(ctx, gitRoot, gitPaths)
		if err != nil {
			return nil, err
		}
		blobHashes, err = hashIndexBlobs(ctx, gitRoot, indexes)
		if err != nil {
			return nil, err
		}
	}

	for _, relative := range relevant {
		gitPath := path.Join(gitPrefix, relative)
		file, err := captureFile(ctx, root, relative, gitPath, taskEvidence, indexes[gitPath], untracked[gitPath], blobHashes)
		if err != nil {
			return nil, fmt.Errorf("capture %s: %w", relative, err)
		}
		baseline.Files = append(baseline.Files, file)
	}
	if baseline.Git != nil && len(relevant) > 0 {
		baseline.Git.Renames, err = captureRenames(ctx, gitRoot, gitPrefix, relevant)
		if err != nil {
			return nil, err
		}
	}
	return baseline, nil
}

// Verify 重新捕获相关路径并比较计划基线。
func Verify(ctx context.Context, workspacePath string, structured *StructuredPlan, baseline *Baseline) ([]Change, error) {
	if baseline == nil {
		return nil, fmt.Errorf("baseline is required")
	}
	current, err := Capture(ctx, workspacePath, structured)
	if err != nil {
		return nil, err
	}
	changes := DiffBaselines(baseline, current)
	observed, err := verifyWorkspaceReads(ctx, workspacePath, baseline.ReadFiles, baseline.Directories)
	if err != nil {
		return nil, err
	}
	return append(changes, observed...), nil
}

// DiffBaselines 比较两个只读基线并返回变化。
func DiffBaselines(baseline, current *Baseline) []Change {
	if baseline == nil || current == nil {
		return []Change{{Kind: "baseline", Detail: "baseline missing"}}
	}
	var changes []Change
	if current.WorkspacePath != baseline.WorkspacePath {
		changes = append(changes, Change{Kind: "workspace", Detail: "effective workspace changed"})
	}
	if !sameGitContext(current.Git, baseline.Git) {
		changes = append(changes, Change{Kind: "git", Detail: "git root, branch or HEAD changed"})
	} else if current.Git != nil && !equalRenames(current.Git.Renames, baseline.Git.Renames) {
		changes = append(changes, Change{Kind: "git", Detail: "related rename state changed"})
	}
	currentFiles := make(map[string]FileBaseline, len(current.Files))
	for _, file := range current.Files {
		currentFiles[file.Path] = file
	}
	baselineFiles := make(map[string]FileBaseline, len(baseline.Files))
	for _, file := range baseline.Files {
		baselineFiles[file.Path] = file
	}
	for _, file := range baseline.Files {
		now, ok := currentFiles[file.Path]
		if !ok {
			changes = append(changes, Change{Kind: "file", Path: file.Path, Detail: "path disappeared from plan"})
			continue
		}
		if !equalFileState(file.Index, now.Index) {
			changes = append(changes, Change{Kind: "index", Path: file.Path, Detail: "staged content changed"})
		}
		if !equalFileState(file.Worktree, now.Worktree) {
			changes = append(changes, Change{Kind: "worktree", Path: file.Path, Detail: "working tree content changed"})
		}
		if file.Untracked != now.Untracked {
			changes = append(changes, Change{Kind: "untracked", Path: file.Path, Detail: "untracked state changed"})
		}
	}
	for _, file := range current.Files {
		if _, ok := baselineFiles[file.Path]; !ok {
			changes = append(changes, Change{Kind: "file", Path: file.Path, Detail: "path added to plan"})
		}
	}
	return changes
}

func openBaselineWorkspace(workspacePath string) (*os.Root, error) {
	canonical, err := filepath.Abs(workspacePath)
	if err != nil {
		return nil, err
	}
	canonical, err = filepath.EvalSymlinks(canonical)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace: %w", err)
	}
	return os.OpenRoot(canonical)
}

func captureGitContext(ctx context.Context, workspacePath string) (*GitBaseline, string, error) {
	root, prefix, err := detectGit(ctx, workspacePath)
	if err != nil || root == "" {
		return nil, "", err
	}
	branch, err := gitOutput(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		branch, err = gitOutput(ctx, root, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return nil, "", fmt.Errorf("read git branch: %w", err)
		}
	}
	// 未创建首个提交的仓库没有 HEAD，仍然能用分支与索引识别其状态。
	head, _ := gitOutput(ctx, root, "rev-parse", "--verify", "HEAD")
	return &GitBaseline{Root: root, Branch: branch, Head: head}, prefix, nil
}

func sameGitContext(a, b *GitBaseline) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Root == b.Root && a.Branch == b.Branch && a.Head == b.Head
}

func captureFile(ctx context.Context, root *os.Root, relative, gitPath string, taskEvidence bool, index gitIndexEntry, untracked bool, blobHashes map[string]gitBlobState) (FileBaseline, error) {
	worktree, err := captureWorktreeState(ctx, root, relative, taskEvidence)
	if err != nil {
		return FileBaseline{}, err
	}
	file := FileBaseline{Path: relative, Worktree: worktree}
	if index.mode == "" {
		file.Untracked = untracked
		return file, nil
	}
	state, err := index.fileState(blobHashes[index.object])
	if err != nil {
		return FileBaseline{}, err
	}
	file.Index = state
	return file, nil
}

func captureWorktree(root *os.Root, relative string) (*FileState, error) {
	return captureWorktreeState(context.Background(), root, relative, false)
}

// 只有普通任务可将文件变成目录等类型变化记录为内容漂移，计划确认仍严格要求文件。
func captureWorktreeState(ctx context.Context, root *os.Root, relative string, taskEvidence bool) (*FileState, error) {
	info, err := lstatRelative(root, relative)
	if os.IsNotExist(err) || taskEvidence && errors.Is(err, syscall.ENOTDIR) {
		return &FileState{Type: "missing"}, nil
	}
	if err != nil {
		return nil, err
	}
	if taskEvidence && info.IsDir() {
		return &FileState{Exists: true, Type: "directory"}, nil
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: unsupported file type %s; use a regular file path", ErrBaselineUnsafe, info.Mode().Type())
	}
	file, err := root.Open(relative)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := copyWithContext(ctx, hash, file)
	if err != nil {
		return nil, err
	}
	return &FileState{Exists: true, Type: "file", SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size}, nil
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buffer := make([]byte, 64*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		read, readErr := src.Read(buffer)
		if read > 0 {
			n, writeErr := dst.Write(buffer[:read])
			written += int64(n)
			if writeErr != nil {
				return written, writeErr
			}
			if n != read {
				return written, io.ErrShortWrite
			}
		}
		if readErr == io.EOF {
			return written, nil
		}
		if readErr != nil {
			return written, readErr
		}
	}
}

type gitIndexEntry struct {
	mode   string
	object string
}

type gitBlobState struct {
	hash string
	size int64
}

func (entry gitIndexEntry) fileState(blob gitBlobState) (*FileState, error) {
	if blob.hash == "" {
		return nil, fmt.Errorf("%w: indexed git blob is unavailable", ErrBaselineTemporary)
	}
	return &FileState{Exists: true, Type: "file", SHA256: blob.hash, Size: blob.size}, nil
}

func captureIndexes(ctx context.Context, gitRoot string, paths []string) (map[string]gitIndexEntry, error) {
	raw, err := gitRawOutputPathspecs(ctx, gitRoot, []string{"ls-files", "--stage", "-z", "--"}, paths)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]gitIndexEntry, len(paths))
	for _, record := range splitNullRecords(raw) {
		meta, name, ok := strings.Cut(record, "\t")
		if !ok || name == "" {
			return nil, fmt.Errorf("%w: invalid git index entry", ErrBaselineTemporary)
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 || fields[2] != "0" {
			return nil, fmt.Errorf("%w: unmerged or invalid index entry", ErrBaselineTemporary)
		}
		if existing, exists := entries[name]; exists {
			if existing.mode == fields[0] && existing.object == fields[1] {
				continue
			}
			return nil, fmt.Errorf("%w: unmerged or ambiguous index entry", ErrBaselineTemporary)
		}
		switch fields[0] {
		case "100644", "100755":
		case "120000":
			return nil, fmt.Errorf("%w: symbolic links are not supported in plan baselines", ErrBaselineUnsafe)
		case "160000":
			return nil, fmt.Errorf("%w: submodules are not supported in plan baselines", ErrBaselineUnsafe)
		default:
			return nil, fmt.Errorf("%w: unsupported git index mode %s", ErrBaselineTemporary, fields[0])
		}
		entries[name] = gitIndexEntry{mode: fields[0], object: fields[1]}
	}
	return entries, nil
}

func captureUntracked(ctx context.Context, gitRoot string, paths []string) (map[string]bool, error) {
	raw, err := gitRawOutputPathspecs(ctx, gitRoot, []string{"ls-files", "--others", "--exclude-standard", "-z", "--"}, paths)
	if err != nil {
		return nil, err
	}
	outputs := splitNullRecords(raw)
	untracked := make(map[string]bool, len(paths))
	for _, requested := range paths {
		for _, output := range outputs {
			if output == requested || strings.HasPrefix(output, requested+"/") {
				untracked[requested] = true
				break
			}
		}
	}
	return untracked, nil
}

func hashIndexBlobs(ctx context.Context, gitRoot string, entries map[string]gitIndexEntry) (map[string]gitBlobState, error) {
	objects := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if _, ok := seen[entry.object]; ok {
			continue
		}
		seen[entry.object] = struct{}{}
		objects = append(objects, entry.object)
	}
	sort.Strings(objects)
	return hashGitBlobs(ctx, gitRoot, objects)
}

func hashGitBlobs(ctx context.Context, dir string, objects []string) (map[string]gitBlobState, error) {
	result := make(map[string]gitBlobState, len(objects))
	if len(objects) == 0 {
		return result, nil
	}
	ctx, cancel := context.WithTimeout(ctx, baselineCaptureTimeout)
	defer cancel()
	cmd := gitdiff.NewReadCommand(ctx, dir, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(objects, "\n") + "\n")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	abort := func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}
	reader := bufio.NewReader(stdout)
	for _, object := range objects {
		header, err := reader.ReadString('\n')
		if err != nil {
			abort()
			return nil, err
		}
		fields := strings.Fields(header)
		if len(fields) == 2 && fields[1] == "missing" {
			abort()
			return nil, fmt.Errorf("%w: indexed git blob is unavailable", ErrBaselineTemporary)
		}
		if len(fields) != 3 || fields[1] != "blob" {
			abort()
			return nil, fmt.Errorf("%w: invalid git blob response", ErrBaselineTemporary)
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			abort()
			return nil, fmt.Errorf("%w: invalid git blob size", ErrBaselineTemporary)
		}
		hash := sha256.New()
		if _, err := io.CopyN(hash, reader, size); err != nil {
			abort()
			return nil, err
		}
		delimiter, err := reader.ReadByte()
		if err != nil || delimiter != '\n' {
			abort()
			return nil, fmt.Errorf("%w: invalid git blob boundary", ErrBaselineTemporary)
		}
		result[object] = gitBlobState{hash: hex.EncodeToString(hash.Sum(nil)), size: size}
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w", err)
	}
	return result, nil
}

func splitNullRecords(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
}

func captureRenames(ctx context.Context, gitRoot, gitPrefix string, relevant []string) ([]RenameState, error) {
	paths := make([]string, 0, len(relevant))
	for _, relative := range relevant {
		paths = append(paths, path.Join(gitPrefix, relative))
	}
	raw, err := gitRawOutputPathspecs(ctx, gitRoot, []string{"status", "--porcelain=v1", "-z", "--"}, paths)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	records := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	allowed := make(map[string]struct{}, len(relevant))
	for _, relative := range relevant {
		allowed[relative] = struct{}{}
	}
	var renames []RenameState
	for i := 0; i < len(records); i++ {
		record := records[i]
		if len(record) < 4 {
			continue
		}
		status := record[:2]
		if !strings.ContainsAny(status, "RC") {
			continue
		}
		if i+1 >= len(records) {
			return nil, fmt.Errorf("invalid git rename status")
		}
		i++
		to := workspaceGitPath(record[3:], gitPrefix)
		from := workspaceGitPath(records[i], gitPrefix)
		_, fromOK := allowed[from]
		_, toOK := allowed[to]
		if fromOK || toOK {
			renames = append(renames, RenameState{From: from, To: to})
		}
	}
	sort.Slice(renames, func(i, j int) bool {
		if renames[i].From == renames[j].From {
			return renames[i].To < renames[j].To
		}
		return renames[i].From < renames[j].From
	})
	return renames, nil
}

func detectGit(ctx context.Context, workspace string) (root, prefix string, err error) {
	root, err = gitOutput(ctx, workspace, "rev-parse", "--show-toplevel")
	if err != nil {
		var exitErr *gitExitError
		if !errors.As(err, &exitErr) {
			return "", "", err
		}
		if errors.Is(exitErr.err, exec.ErrNotFound) {
			if hasGitMarker(workspace) {
				return "", "", fmt.Errorf("git executable is required for repository %s", workspace)
			}
			return "", "", nil
		}
		var processErr *exec.ExitError
		if errors.As(exitErr.err, &processErr) && processErr.ExitCode() == 128 && strings.Contains(strings.ToLower(exitErr.stderr), "not a git repository") {
			return "", "", nil
		}
		return "", "", err
	}
	prefix, err = gitOutput(ctx, workspace, "rev-parse", "--show-prefix")
	if err != nil {
		return "", "", err
	}
	return root, strings.TrimSuffix(prefix, "/"), nil
}

func hasGitMarker(workspace string) bool {
	current, err := filepath.Abs(workspace)
	if err != nil {
		return false
	}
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

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	raw, err := gitRawOutput(ctx, dir, args...)
	return strings.TrimSpace(string(raw)), err
}

func gitRawOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := gitdiff.NewReadCommand(ctx, dir, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, &gitExitError{args: args, stderr: strings.TrimSpace(stderr.String()), err: err}
	}
	return stdout.Bytes(), nil
}

const maxGitPathspecBytes = 24 * 1024

// 分批只为规避 Windows 命令行长度限制；常规计划仍只启动一次 Git 查询。
func gitRawOutputPathspecs(ctx context.Context, dir string, baseArgs, paths []string) ([]byte, error) {
	if len(paths) == 0 {
		return gitRawOutput(ctx, dir, baseArgs...)
	}
	var combined []byte
	start := 0
	baseSize := len(strings.Join(baseArgs, " "))
	for start < len(paths) {
		end := start
		size := baseSize
		for end < len(paths) {
			cost := len(paths[end]) + 1
			if end > start && size+cost > maxGitPathspecBytes {
				break
			}
			size += cost
			end++
		}
		args := append([]string{}, baseArgs...)
		args = append(args, paths[start:end]...)
		raw, err := gitRawOutput(ctx, dir, args...)
		if err != nil {
			return nil, err
		}
		combined = append(combined, raw...)
		start = end
	}
	return combined, nil
}

type gitExitError struct {
	args   []string
	stderr string
	err    error
}

func (e *gitExitError) Error() string {
	if e.stderr != "" {
		return fmt.Sprintf("git %s: %s", strings.Join(e.args, " "), e.stderr)
	}
	return fmt.Sprintf("git %s: %v", strings.Join(e.args, " "), e.err)
}

func (e *gitExitError) Unwrap() error { return e.err }

func lstatRelative(root *os.Root, relative string) (os.FileInfo, error) {
	current := ""
	for _, part := range strings.Split(path.Clean(relative), "/") {
		current = path.Join(current, part)
		info, err := root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symbolic links are not supported in plan baselines", ErrBaselineUnsafe)
		}
	}
	return root.Lstat(path.Clean(relative))
}

func workspaceGitPath(value, prefix string) string {
	value = strings.TrimPrefix(value, "./")
	if prefix != "" {
		value = strings.TrimPrefix(value, prefix+"/")
	}
	return path.Clean(value)
}

func equalFileState(a, b *FileState) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func equalRenames(a, b []RenameState) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
