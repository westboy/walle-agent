package builtin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"

	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type grepInput struct {
	Pattern string `json:"pattern" jsonschema_description:"正则表达式（Go regexp 语法）"`
	Path    string `json:"path" jsonschema_description:"搜索范围（默认主工作区；已授权只读附加工作区可使用绝对路径，其他项目外路径需要完全访问）"`
	Glob    string `json:"glob" jsonschema_description:"文件名过滤（如 *.go），可选"`
}

const (
	maxGrepResults   = 100
	maxGrepFailures  = 8
	maxGrepFileBytes = 1 << 20
)

// NewGrep 创建 grep 工具（低风险）：正则搜索文件内容，返回 文件:行号:内容。
func NewGrep(workspace string) (tool.InvokableTool, error) {
	return utils.InferTool("grep", "用正则搜索文件内容，返回 文件:行号:内容。用于定位代码、配置、文本；单文件超过 1 MiB 时跳过。", func(ctx context.Context, in grepInput) (string, error) {
		re, err := regexp.Compile(in.Pattern)
		if err != nil {
			return "", fmt.Errorf("invalid pattern: %w", err)
		}
		target, err := tools.OpenFileToolPath(ctx, "grep", workspace, orDefault(in.Path, "."))
		if err != nil {
			return "", err
		}

		defer target.Close()
		if info, err := target.Root.Stat(target.Relative); err == nil && !info.IsDir() && info.Size() > maxGrepFileBytes {
			return "（无匹配）", nil
		}
		if canUseExternalSearch(ctx, target) {
			if executable := resolveSearchExecutable("WALLE_RG_PATH", "rg", "rg.exe"); executable != "" {
				if output, handled, err := runRipgrep(ctx, executable, target, in.Pattern, in.Glob); handled {
					return output, err
				} else if err != nil {
					return "", err
				}
			}
		}
		workspaceFS := tools.ObserveWorkspaceFS(ctx, target.Root.FS())
		readFile := func(path string) ([]byte, error) {
			if target.IsFullAccess() {
				return target.ReadFileLimited(ctx, path, maxGrepFileBytes)
			}
			file, err := workspaceFS.Open(path)
			if err != nil {
				return nil, err
			}
			defer file.Close()
			data, err := io.ReadAll(io.LimitReader(file, maxGrepFileBytes+1))
			if err == nil && len(data) > maxGrepFileBytes {
				err = tools.ErrFileTooLarge
			}
			return data, tools.ObserveWorkspaceFile(ctx, path, data, err)
		}
		return grepInFS(ctx, workspaceFS, filepath.ToSlash(target.Relative), re, in.Glob, readFile, target.DisplayPath)
	})
}

func grepInFS(ctx context.Context, workspaceFS fs.FS, searchRoot string, re *regexp.Regexp, glob string,
	readFile func(string) ([]byte, error), displayPath func(string) string,
) (string, error) {
	if glob != "" {
		if _, err := filepath.Match(glob, ""); err != nil {
			return "", fmt.Errorf("invalid glob: %w", err)
		}
	}
	failures := make([]error, 0, maxGrepFailures)
	failureCount := 0
	addFailure := func(path string, err error) {
		failureCount++
		if len(failures) < maxGrepFailures {
			failures = append(failures, fmt.Errorf("%s: %w", path, err))
		}
	}
	failureError := func() error {
		if failureCount > len(failures) {
			failures = append(failures, fmt.Errorf("另有 %d 处搜索失败", failureCount-len(failures)))
		}
		return fmt.Errorf("搜索未完成（%d 处失败）: %w", failureCount, errors.Join(failures...))
	}

	var files []string
	info, statErr := fs.Stat(workspaceFS, searchRoot)
	if statErr == nil && !info.IsDir() {
		files = []string{searchRoot}
	} else {
		if err := fs.WalkDir(workspaceFS, searchRoot, func(path string, entry fs.DirEntry, walkErr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if walkErr != nil {
				addFailure(path, walkErr)
				return nil
			}
			if entry.IsDir() {
				if ignoredDirs[entry.Name()] {
					return fs.SkipDir
				}
				return nil
			}
			if glob != "" {
				matched, _ := filepath.Match(glob, entry.Name())
				if !matched {
					return nil
				}
			}
			info, err := entry.Info()
			if err != nil {
				addFailure(path, err)
				return nil
			}
			if info.Size() > 1<<20 {
				return nil
			}
			files = append(files, path)
			return nil
		}); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return "", err
			}
			addFailure(searchRoot, err)
		}
	}

	var matches []string
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		info, err := fs.Stat(workspaceFS, file)
		if err != nil {
			addFailure(file, err)
			continue
		}
		if info.Size() > maxGrepFileBytes {
			continue
		}
		data, err := readFile(file)
		if err != nil {
			if errors.Is(err, tools.ErrFileTooLarge) {
				continue
			}
			addFailure(file, err)
			continue
		}
		if isBinary(data) {
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				matches = append(matches, fmt.Sprintf("%s:%d:%s", displayPath(file), i+1, strings.TrimSpace(line)))
				if len(matches) >= maxGrepResults {
					if failureCount > 0 {
						return "", failureError()
					}
					return truncate(strings.Join(matches, "\n") + fmt.Sprintf("\n（超过 %d 条已截断，请缩小 pattern）", maxGrepResults)), nil
				}
			}
		}
	}
	if failureCount > 0 {
		return "", failureError()
	}
	if len(matches) == 0 {
		return "（无匹配）", nil
	}
	return truncate(strings.Join(matches, "\n")), nil
}
