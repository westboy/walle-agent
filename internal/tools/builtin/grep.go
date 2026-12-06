package builtin

import (
	"context"
	"fmt"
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
	Path    string `json:"path" jsonschema_description:"搜索范围（文件或目录，相对 workspace，默认当前目录）"`
	Glob    string `json:"glob" jsonschema_description:"文件名过滤（如 *.go），可选"`
}

const maxGrepResults = 100

// NewGrep 创建 grep 工具。
// NewGrep 创建 grep 工具（低风险）：正则搜索文件内容，返回 文件:行号:内容。
func NewGrep(workspace string) (tool.InvokableTool, error) {
	return utils.InferTool("grep", "在 workspace 内用正则搜索文件内容，返回 文件:行号:内容。用于定位代码、配置、文本。", func(ctx context.Context, in grepInput) (string, error) {
		re, err := regexp.Compile(in.Pattern)
		if err != nil {
			return "", fmt.Errorf("invalid pattern: %w", err)
		}
		root, rel, err := tools.OpenWorkspacePath(ctx, workspace, orDefault(in.Path, "."))
		if err != nil {
			return "", err
		}

		defer root.Close()
		workspaceFS := tools.ObserveWorkspaceFS(ctx, root.FS())
		searchRoot := filepath.ToSlash(rel)
		var files []string
		info, statErr := root.Stat(rel)
		if statErr == nil && !info.IsDir() {
			files = []string{searchRoot}
		} else {
			if err := fs.WalkDir(workspaceFS, searchRoot, func(p string, entry fs.DirEntry, err error) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err != nil {
					return nil
				}
				if entry.IsDir() {
					if ignoredDirs[entry.Name()] {
						return fs.SkipDir
					}
					return nil
				}
				if in.Glob != "" {
					ok, _ := filepath.Match(in.Glob, entry.Name())
					if !ok {
						return nil
					}
				}
				fi, err := entry.Info()
				if err != nil || fi.Size() > 1<<20 { // 跳过 1MB 以上文件
					return nil
				}
				files = append(files, p)
				return nil
			}); err != nil {
				return "", err
			}
		}

		var matches []string
		for _, f := range files {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			data, err := fs.ReadFile(workspaceFS, f)
			if err != nil || isBinary(data) {
				continue
			}
			for i, line := range strings.Split(string(data), "\n") {
				if re.MatchString(line) {
					matches = append(matches, fmt.Sprintf("%s:%d:%s", f, i+1, strings.TrimSpace(line)))
					if len(matches) >= maxGrepResults {
						return truncate(strings.Join(matches, "\n") + fmt.Sprintf("\n（超过 %d 条已截断，请缩小 pattern）", maxGrepResults)), nil
					}
				}
			}
		}
		if len(matches) == 0 {
			return "（无匹配）", nil
		}
		return truncate(strings.Join(matches, "\n")), nil
	})
}
