// Package builtin 实现 walle 的内置工具，并统一处理工作区边界、只读搜索与执行回退。
package builtin

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"walle-agent/internal/tools"
)

const (
	externalSearchTimeout   = 60 * time.Second
	maxExternalDirEntries   = 5000
	maxExternalStderrBytes  = 64 << 10
	maxExternalDirPathBytes = 1 << 20
)

// resolveSearchExecutable 按显式覆盖、应用同目录、安装资源目录、旧版旁路目录、PATH 的顺序发现外部搜索工具。
func resolveSearchExecutable(envName string, names ...string) string {
	if override := strings.TrimSpace(os.Getenv(envName)); override != "" && isExecutableFile(override) {
		return override
	}
	if executable, err := os.Executable(); err == nil {
		if resolved := resolveBundledSearchExecutable(executable, runtime.GOOS, runtime.GOARCH, names...); resolved != "" {
			return resolved
		}
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && isExecutableFile(path) {
			return path
		}
	}
	return ""
}

// resolveBundledSearchExecutable 只解析应用自身携带或安装器放置的工具，避免把 PATH 结果混入布局测试。
func resolveBundledSearchExecutable(executable, goos, goarch string, names ...string) string {
	for _, dir := range searchToolDirs(filepath.Dir(executable), goos, goarch) {
		for _, name := range names {
			candidate := filepath.Join(dir, name)
			if isExecutableFile(candidate) {
				return candidate
			}
		}
	}
	return ""
}

// searchToolDirs 同时描述便携包、安装包与旧版旁路布局，安装器无需依赖当前工作目录。
func searchToolDirs(appDir, goos, goarch string) []string {
	platform := goos + "-" + goarch
	dirs := []string{
		appDir,
		filepath.Join(appDir, "resources", "bin", platform),
		filepath.Join(appDir, "search-tools", platform),
	}
	switch goos {
	case "darwin":
		dirs = append(dirs,
			filepath.Join(appDir, "..", "Resources", "bin", platform),
			filepath.Join(appDir, "..", "Resources", "search-tools", platform),
		)
	case "linux":
		dirs = append(dirs,
			filepath.Join(appDir, "..", "lib", "walle", "resources", "bin", platform),
			filepath.Join(appDir, "..", "share", "walle", "resources", "bin", platform),
			filepath.Join(appDir, "..", "lib", "walle", "search-tools", platform),
			filepath.Join(appDir, "..", "share", "walle", "search-tools", platform),
		)
	}
	return dirs
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0
}

// canUseExternalSearch 只在普通主工作区且没有规划观察者时启用外部进程，保留基线采集与特殊根的安全语义。
func canUseExternalSearch(ctx context.Context, target *tools.FileToolPath) bool {
	return target != nil && target.Root != nil && !tools.HasWorkspaceObserver(ctx) &&
		!target.IsAdditionalRoot() && !target.IsHostPath() && !target.IsFullAccess()
}

// externalSearchRoot 复核已打开目录的身份，并拒绝符号链接路径，避免外部进程绕过 os.Root 的边界。
func externalSearchRoot(target *tools.FileToolPath) (root, searchPath string, ok bool) {
	if target == nil || target.Root == nil {
		return "", "", false
	}
	relative := target.Relative
	if relative == "" {
		relative = "."
	}
	if relative != "." && !filepath.IsLocal(relative) {
		return "", "", false
	}
	root = target.Root.Name()
	openedRoot, err := target.Root.Stat(".")
	if err != nil {
		return "", "", false
	}
	currentRoot, err := os.Stat(root)
	if err != nil || !os.SameFile(openedRoot, currentRoot) {
		return "", "", false
	}
	searchPath = filepath.Join(root, relative)
	resolved, err := filepath.EvalSymlinks(searchPath)
	if err != nil || !sameCleanPath(resolved, searchPath) {
		return "", "", false
	}
	openedTarget, err := target.Root.Stat(relative)
	if err != nil {
		return "", "", false
	}
	currentTarget, err := os.Stat(searchPath)
	if err != nil || !os.SameFile(openedTarget, currentTarget) {
		return "", "", false
	}
	return root, searchPath, true
}

func sameCleanPath(left, right string) bool {
	left = filepath.Clean(left)
	right = filepath.Clean(right)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func sortedIgnoredDirs() []string {
	names := make([]string, 0, len(ignoredDirs))
	for name := range ignoredDirs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func hasIgnoredComponent(relative string) bool {
	for _, part := range strings.Split(filepath.ToSlash(relative), "/") {
		if ignoredDirs[part] {
			return true
		}
	}
	return false
}

func ripgrepArgs(searchRoot, pattern, glob string) []string {
	args := []string{
		"--no-config", "--no-ignore", "--hidden", "--color=never", "--null",
		"--with-filename", "--line-number", "--no-heading", "--max-filesize=1M",
	}
	for _, name := range sortedIgnoredDirs() {
		args = append(args, "--glob=!"+name, "--glob=!"+name+"/**")
	}
	if glob != "" {
		args = append(args, "--glob", glob)
	}
	args = append(args, "--regexp", pattern, "--", filepath.ToSlash(searchRoot))
	return args
}

// runRipgrep 返回外部搜索结果；不可用、协议错误或普通执行失败时由调用方回退到内置实现。
func runRipgrep(ctx context.Context, executable string, target *tools.FileToolPath, pattern, glob string) (string, bool, error) {
	root, searchPath, ok := externalSearchRoot(target)
	if !ok {
		return "", false, nil
	}
	runCtx, cancel := context.WithTimeout(ctx, externalSearchTimeout)
	defer cancel()

	cmd := tools.NewManagedCommand(runCtx, executable, ripgrepArgs(searchPath, pattern, glob)...)
	cmd.Dir = root
	stderr := tools.NewBoundedBuffer(maxExternalStderrBytes)
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, nil
	}
	if err := cmd.Start(); err != nil {
		return "", false, nil
	}

	matches, limitReached, scanErr := parseRipgrepMatches(stdout, root, target.DisplayPath)
	if limitReached || scanErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()

	if limitReached {
		result := strings.Join(matches, "\n")
		if result != "" {
			result += "\n"
		}
		result += "（搜索结果已截断，请缩小 pattern 或范围）"
		return truncate(result), true, nil
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if err := runCtx.Err(); err != nil {
		return "", false, fmt.Errorf("外部内容搜索超时: %w", err)
	}
	if scanErr != nil || waitErr != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1 && len(matches) == 0 {
			return "（无匹配）", true, nil
		}
		return "", false, nil
	}
	if len(matches) == 0 {
		return "（无匹配）", true, nil
	}
	return truncate(strings.Join(matches, "\n")), true, nil
}

func parseRipgrepMatches(reader io.Reader, root string, display func(string) string) ([]string, bool, error) {
	matches := make([]string, 0, maxGrepResults)
	outputChars := 0
	limitReached := false
	var scanErr error
	buffered := bufio.NewReader(reader)
	for {
		rawPath, readErr := buffered.ReadBytes(0)
		if readErr != nil && readErr != io.EOF {
			return matches, limitReached, readErr
		}
		if readErr == nil && len(rawPath) > 0 && rawPath[len(rawPath)-1] == 0 {
			rawPath = rawPath[:len(rawPath)-1]
		}
		if len(rawPath) == 0 {
			if readErr == io.EOF {
				return matches, limitReached, scanErr
			}
			continue
		}
		rest, restErr := buffered.ReadString('\n')
		if restErr != nil && restErr != io.EOF {
			return matches, limitReached, restErr
		}
		if rest == "" && restErr == io.EOF {
			return matches, limitReached, scanErr
		}

		path := filepath.Clean(filepath.FromSlash(string(rawPath)))
		if filepath.IsAbs(path) {
			relative, err := filepath.Rel(root, path)
			if err != nil || !filepath.IsLocal(relative) {
				if restErr == io.EOF {
					return matches, limitReached, scanErr
				}
				continue
			}
			path = relative
		}
		if path == "." || !filepath.IsLocal(path) || hasIgnoredComponent(path) {
			if restErr == io.EOF {
				return matches, limitReached, scanErr
			}
			continue
		}
		metadata := rest
		content := ""
		if separator := strings.IndexByte(rest, '\t'); separator >= 0 {
			metadata = rest[:separator]
			content = rest[separator+1:]
		} else {
			colon := strings.IndexByte(rest, ':')
			if colon < 0 {
				if restErr == io.EOF {
					return matches, limitReached, scanErr
				}
				continue
			}
			metadata = rest[:colon]
			content = rest[colon+1:]
		}
		lineNumber, err := strconv.Atoi(strings.TrimSuffix(metadata, ":"))
		if err != nil {
			if restErr == io.EOF {
				return matches, limitReached, scanErr
			}
			continue
		}
		line := strings.TrimSpace(content)
		formatted := fmt.Sprintf("%s:%d:%s", display(path), lineNumber, line)
		if outputChars+len(formatted) > maxOutputChars {
			return matches, true, scanErr
		}
		matches = append(matches, formatted)
		outputChars += len(formatted) + 1
		if len(matches) >= maxGrepResults {
			return matches, true, scanErr
		}
		if restErr == io.EOF {
			return matches, limitReached, scanErr
		}
	}
}

func fdArgs(depth int) []string {
	args := []string{"--hidden", "--no-ignore", "--color=never", "--print0", "--max-depth", strconv.Itoa(depth)}
	for _, name := range sortedIgnoredDirs() {
		args = append(args, "--exclude", name)
	}
	return append(args, ".")
}

type fdNode struct {
	name     string
	dir      bool
	children map[string]*fdNode
}

func newFDNode(name string, dir bool) *fdNode {
	return &fdNode{name: name, dir: dir, children: make(map[string]*fdNode)}
}

func (root *fdNode) insert(relative string, dir bool) {
	parts := strings.Split(filepath.ToSlash(relative), "/")
	current := root
	for index, part := range parts {
		if part == "" || part == "." {
			continue
		}
		child := current.children[part]
		if child == nil {
			child = newFDNode(part, index < len(parts)-1 || dir)
			current.children[part] = child
		}
		if index < len(parts)-1 {
			child.dir = true
		} else {
			child.dir = dir
		}
		current = child
	}
}

func splitNUL(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if index := bytes.IndexByte(data, 0); index >= 0 {
		return index + 1, data[:index], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// runFDList 使用 fd 加速普通主工作区的目录列举，特殊根或执行失败时回退到内置遍历。
func runFDList(ctx context.Context, executable string, target *tools.FileToolPath, depth int) (string, bool, error) {
	_, searchPath, ok := externalSearchRoot(target)
	if !ok {
		return "", false, nil
	}
	info, err := os.Stat(searchPath)
	if err != nil || !info.IsDir() {
		return "", false, nil
	}
	runCtx, cancel := context.WithTimeout(ctx, externalSearchTimeout)
	defer cancel()

	cmd := tools.NewManagedCommand(runCtx, executable, fdArgs(depth)...)
	cmd.Dir = searchPath
	stderr := tools.NewBoundedBuffer(maxExternalStderrBytes)
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, nil
	}
	if err := cmd.Start(); err != nil {
		return "", false, nil
	}

	base := filepath.Base(searchPath)
	if base == "" || base == "." {
		base = "workspace"
	}
	root := newFDNode(base, true)
	entries := 0
	limitReached := false
	var scanErr error
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), maxExternalDirPathBytes)
	scanner.Split(splitNUL)
	for scanner.Scan() {
		relative := strings.TrimRight(string(scanner.Bytes()), `/\`)
		relative = filepath.Clean(filepath.FromSlash(relative))
		if relative == "." || !filepath.IsLocal(relative) || hasIgnoredComponent(relative) {
			continue
		}
		entryInfo, err := os.Lstat(filepath.Join(searchPath, relative))
		if err != nil {
			scanErr = err
			cancel()
			break
		}
		root.insert(relative, entryInfo.IsDir())
		entries++
		if entries >= maxExternalDirEntries {
			limitReached = true
			cancel()
			break
		}
	}
	if err := scanner.Err(); err != nil {
		scanErr = err
		cancel()
	}
	waitErr := cmd.Wait()

	if limitReached {
		var output strings.Builder
		output.WriteString(base + "/\n")
		renderFDTree(&output, root, "")
		if entries >= maxExternalDirEntries {
			output.WriteString("  ...（目录项过多已截断）\n")
		}
		return truncate(output.String()), true, nil
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	if err := runCtx.Err(); err != nil {
		return "", false, fmt.Errorf("外部目录列举超时: %w", err)
	}
	if scanErr != nil || waitErr != nil {
		return "", false, nil
	}

	var output strings.Builder
	output.WriteString(base + "/\n")
	renderFDTree(&output, root, "")
	return truncate(output.String()), true, nil
}

func renderFDTree(output *strings.Builder, node *fdNode, prefix string) {
	names := make([]string, 0, len(node.children))
	for name := range node.children {
		names = append(names, name)
	}
	sort.Strings(names)
	truncated := len(names) > 200
	if truncated {
		names = names[:200]
	}
	for _, name := range names {
		child := node.children[name]
		output.WriteString(prefix + "  " + name)
		if child.dir {
			output.WriteString("/")
		}
		output.WriteString("\n")
		if child.dir {
			renderFDTree(output, child, prefix+"  ")
		}
	}
	if truncated {
		output.WriteString(prefix + "  ...（超过 200 项已截断）\n")
	}
}
