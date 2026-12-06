package builtin

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"

	"walle-agent/internal/tools"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type dirListInput struct {
	Path  string `json:"path" jsonschema_description:"目录路径（相对 workspace 或绝对路径，默认当前目录）"`
	Depth int    `json:"depth" jsonschema_description:"递归深度（默认 2，最大 5）"`
}

// ignoredDirs 目录列举时跳过的目录。
var ignoredDirs = map[string]bool{
	".git": true, "node_modules": true, ".walle": true,
	"dist": true, "bin": true, ".idea": true, ".vscode": true,
}

// NewDirList 创建 dir_list 工具。
// NewDirList 创建 dir_list 工具（低风险）：树形列举目录，跳过 .git/node_modules 等。
func NewDirList(workspace string) (tool.InvokableTool, error) {
	return utils.InferTool("dir_list", "列出目录结构（树形），自动跳过 .git/node_modules 等。用于快速了解项目布局。", func(ctx context.Context, in dirListInput) (string, error) {
		root, rel, err := tools.OpenWorkspacePath(ctx, workspace, orDefault(in.Path, "."))
		if err != nil {
			return "", err
		}
		defer root.Close()
		info, err := root.Stat(rel)
		if err != nil {
			err = tools.ObserveWorkspaceFile(ctx, rel, nil, err)
			return "", fmt.Errorf("not a directory: %s: %w", in.Path, err)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("not a directory: %s", in.Path)
		}

		depth := in.Depth
		if depth <= 0 {
			depth = 2
		}
		if depth > 5 {
			depth = 5
		}

		var sb strings.Builder
		base := filepath.Base(filepath.Join(root.Name(), rel))
		if base == "" || base == "." {
			base = "workspace"
		}
		sb.WriteString(base + "/\n")
		walkDir(&sb, tools.ObserveWorkspaceFS(ctx, root.FS()), filepath.ToSlash(rel), "", depth)

		return truncate(sb.String()), nil
	})
}

// walkDir 递归列举目录，深度受限，单层超过 200 项截断。
func walkDir(sb *strings.Builder, workspace fs.FS, dir, prefix string, depth int) {
	if depth <= 0 {
		return
	}
	entries, err := fs.ReadDir(workspace, dir)
	if err != nil {
		return
	}
	count := 0
	for _, e := range entries {
		if e.IsDir() && ignoredDirs[e.Name()] {
			continue
		}
		if count >= 200 {
			sb.WriteString(prefix + "  ...（超过 200 项已截断）\n")
			return
		}
		count++
		if e.IsDir() {
			sb.WriteString(prefix + "  " + e.Name() + "/\n")
			walkDir(sb, workspace, path.Join(dir, e.Name()), prefix+"  ", depth-1)
		} else {
			sb.WriteString(prefix + "  " + e.Name() + "\n")
		}
	}
}

// orDefault 参数缺省值填充。
func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
