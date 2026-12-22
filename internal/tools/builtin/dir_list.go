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
	Path  string `json:"path" jsonschema_description:"目录路径（默认主工作区；已授权只读附加工作区可使用绝对路径，其他项目外路径需要完全访问）"`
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
		target, err := tools.OpenFileToolPath(ctx, "dir_list", workspace, orDefault(in.Path, "."))
		if err != nil {
			return "", err
		}
		defer target.Close()
		info, err := target.Root.Stat(target.Relative)
		if err != nil {
			err = tools.ObserveWorkspaceFile(ctx, target.Relative, nil, err)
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
		if canUseExternalSearch(ctx, target) {
			if executable := resolveSearchExecutable("WALLE_FD_PATH", "fd", "fd.exe", "fdfind", "fdfind.exe"); executable != "" {
				if output, handled, err := runFDList(ctx, executable, target, depth); handled {
					return output, err
				} else if err != nil {
					return "", err
				}
			}
		}

		var sb strings.Builder
		base := filepath.Base(filepath.Join(target.Root.Name(), target.Relative))
		if base == "" || base == "." {
			base = "workspace"
		}
		sb.WriteString(base + "/\n")
		if err := walkDir(ctx, &sb, tools.ObserveWorkspaceFS(ctx, target.Root.FS()), filepath.ToSlash(target.Relative), "", depth); err != nil {
			return "", fmt.Errorf("读取目录失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}

		return truncate(sb.String()), nil
	})
}

// walkDir 递归列举目录，深度受限，单层超过 200 项截断。
func walkDir(ctx context.Context, sb *strings.Builder, workspace fs.FS, dir, prefix string, depth int) error {
	if depth <= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := fs.ReadDir(workspace, dir)
	if err != nil {
		return err
	}
	count := 0
	for _, e := range entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e.IsDir() && ignoredDirs[e.Name()] {
			continue
		}
		if count >= 200 {
			sb.WriteString(prefix + "  ...（超过 200 项已截断）\n")
			return nil
		}
		count++
		if e.IsDir() {
			sb.WriteString(prefix + "  " + e.Name() + "/\n")
			if err := walkDir(ctx, sb, workspace, path.Join(dir, e.Name()), prefix+"  ", depth-1); err != nil {
				return err
			}
		} else {
			sb.WriteString(prefix + "  " + e.Name() + "\n")
		}
	}
	return nil
}

// orDefault 参数缺省值填充。
func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
